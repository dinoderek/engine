package control

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The kinds of event the server derives from its records. Every kind of
// update in queueEnds, queueKinds and pointKinds keeps its own name.
const (
	EventDispatch     = "dispatch"
	EventRetry        = "retry"
	EventMove         = "move"
	EventSessionStart = "session-start"
	EventSessionEnd   = "session-end"
	EventIdle         = "idle"
	EventLimited      = "limited"
	EventResume       = "resume"
	EventQuestion     = "question"
	EventAnswer       = "answer"
	EventWithdrawn    = "withdrawn"
	EventReply        = "reply"
	EventReview       = "review"
	EventDisposition  = "disposition"
	// EventGate is a gate lane's run, a span another source appends.
	EventGate = "gate"
)

// queueEnds are, for each request that waits in a queue, the replies that
// end its wait: a turn, the outcome, or the request leaving the queue.
var queueEnds = map[string][]string{
	"merge-request":      {MergeTurn, MergeMerged, MergeRefused, MergeWithdrawn},
	KindIntegrateRequest: {KindIntegrateTurn, KindIntegrated, KindIntegrateRefused, KindIntegrateWithdrawn},
	KindFinalAsk:         {KindFinalTurn, KindFinalReleased},
}

// pointKinds are the other updates a timeline shows, each at its time.
var pointKinds = []string{"created", KindStep, "state", "held", "resumed", "complete-external", Cleaned,
	MergeTurn, "merge-extended", MergeMerged, MergeRefused, MergeWithdrawn,
	KindIntegrateTurn, KindIntegrated, KindIntegrateRefused, KindIntegrateWithdrawn,
	KindFinalTurn, KindFinalExtended, KindFinalReleased}

// timelineKinds are every kind of update updateEvents reads: of the others,
// the bulk of a task's thread, it reads only questions.
var timelineKinds = func() string {
	kinds := append([]string{"execution", "reply", "decision", "resolved", KindPaneAnswer}, pointKinds...)
	for request, ends := range queueEnds {
		kinds = append(append(kinds, request), ends...)
	}
	slices.Sort(kinds)
	return idList(slices.Compact(kinds))
}()

// maxDetail is the most bytes of an update's body an event's detail keeps.
const maxDetail = 300

// DeriveTimeline stores every event the server's records give the task that
// is not stored yet, and returns how many it stored. A span still open is
// left to a later derivation, once it has ended. It is a no-op for an item
// that is not a task.
func DeriveTimeline(tx *Tx, task string) int {
	item, ok := tx.Item(task)
	if !ok || item.Kind != "task" {
		return 0
	}
	n := 0
	for _, e := range recordEvents(tx, item) {
		if !e.Open && tx.AppendTimeline(e) {
			n++
		}
	}
	return n
}

// timelineRecords are the stored events of a task and the records that give
// it more.
type timelineRecords struct {
	events   []TimelineEvent
	attempts []Attempt
	updates  []Update
	reviews  []ReviewRound
}

// recordEvents are the events the server's records give the task now, open
// spans included.
func recordEvents(tx *Tx, task Item) []TimelineEvent {
	return eventsOf(tx, task.ID, *tx.timelineRecords([]string{task.ID})[task.ID])
}

func eventsOf(tx *Tx, task string, r timelineRecords) []TimelineEvent {
	out := attemptEvents(task, r.attempts)
	out = append(out, updateEvents(tx, task, r.updates)...)
	out = append(out, reviewEvents(r.reviews)...)
	// A record without a time says nothing of when.
	return slices.DeleteFunc(out, func(e TimelineEvent) bool { return e.At.IsZero() })
}

// timelineRecords reads each of tasks' records, by ID, in one query a kind.
func (t *Tx) timelineRecords(tasks []string) map[string]*timelineRecords {
	out := map[string]*timelineRecords{}
	for _, id := range tasks {
		out[id] = &timelineRecords{}
	}
	ids := idList(tasks)
	for _, e := range fetchAll[TimelineEvent](t, "SELECT e.data FROM json_each(?) j CROSS JOIN timeline e ON e.task=j.value", ids) {
		out[e.Task].events = append(out[e.Task].events, e)
	}
	for _, at := range fetchAll[Attempt](t, "SELECT a.data FROM json_each(?) j CROSS JOIN attempts a ON a.item=j.value"+byNumberOf("a.id"), ids) {
		out[at.Item].attempts = append(out[at.Item].attempts, at)
	}
	// A question a task asked on its plan is about both.
	for _, u := range fetchAll[Update](t, "SELECT data FROM updates WHERE id IN ("+
		"SELECT u.id FROM json_each(?1) j CROSS JOIN updates u ON u.item=j.value UNION SELECT u.id FROM json_each(?1) j CROSS JOIN updates u ON u.task=j.value)"+
		" AND (requires_reply OR kind IN (SELECT value FROM json_each(?2))) ORDER BY id", ids, timelineKinds) {
		for _, id := range slices.Compact([]string{u.Item, u.Task}) {
			if r := out[id]; r != nil {
				r.updates = append(r.updates, u)
			}
		}
	}
	for _, r := range fetchAll[ReviewRound](t, "SELECT json_remove(r.data, '$.report') FROM json_each(?) j CROSS JOIN reviews r ON r.task=j.value"+byNumberOf("r.id"), ids) {
		out[r.Task].reviews = append(out[r.Task].reviews, r)
	}
	return out
}

// attemptEvents are each attempt's session, as a span from its dispatch to
// its end, its end, its idle and limit spells and its latest limit resume.
func attemptEvents(task string, attempts []Attempt) []TimelineEvent {
	var out []TimelineEvent
	for i, at := range attempts {
		if at.Started.IsZero() {
			continue
		}
		ended := at.State == "ended"
		kind, detail := EventDispatch, fmt.Sprintf("%s on %s, %s", at.ID, at.Host, at.Harness)
		if i > 0 {
			prev := attempts[i-1]
			kind, detail = EventRetry, detail+", after "+prev.ID+" ended "+endReason(prev)
			if prev.Reason == EndMoved {
				kind, detail = EventMove, detail+" (from "+prev.Host+")"
			}
		}
		session := TimelineEvent{Task: task, Source: SourceAttempt, SourceID: at.ID + "/session", At: at.Started, End: at.Ended,
			Open: !ended, Kind: kind, Detail: detail, Attempt: at.ID}
		out = append(out, session)
		if ended && !at.Ended.IsZero() {
			out = append(out, TimelineEvent{Task: task, Source: SourceAttempt, SourceID: at.ID + "/end", At: at.Ended,
				Kind: EventSessionEnd, Detail: endReason(at), Attempt: at.ID})
		}
		out = append(out, spells(task, at)...)
	}
	return out
}

// endReason is why at ended, as a timeline says it.
func endReason(at Attempt) string {
	if at.Reason == "" {
		return "released"
	}
	return at.Reason
}

// spells are at's idle and limit spells as its record holds them, closed at
// its end once it ended, and its latest limit resume.
func spells(task string, at Attempt) []TimelineEvent {
	var out []TimelineEvent
	for _, s := range []struct {
		kind  string
		since time.Time
	}{{EventIdle, at.IdleSince}, {EventLimited, at.LimitedSince}} {
		if s.since.IsZero() {
			continue
		}
		e := spell(task, at.ID, s.kind, s.since, at.Ended)
		if e.Open = at.State != "ended"; e.Open || at.Ended.Before(s.since) {
			e.End = time.Time{}
		}
		out = append(out, e)
	}
	if !at.ResumeAt.IsZero() {
		out = append(out, TimelineEvent{Task: task, Source: SourceAttempt, SourceID: at.ID + "/resume/" + nanos(at.ResumeAt),
			At: at.ResumeAt, Kind: EventResume, Detail: "told to continue after a usage limit", Attempt: at.ID})
	}
	return out
}

// spell is attempt's spell of kind from since to end, keyed by its start.
func spell(task, attempt, kind string, since, end time.Time) TimelineEvent {
	return TimelineEvent{Task: task, Source: SourceAttempt, SourceID: attempt + "/" + kind + "/" + nanos(since),
		At: since, End: end, Kind: kind, Attempt: attempt}
}

func nanos(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }

// RecordEndedSpells stores, on a task's timeline, the idle and limit spells
// that ended between two records of its attempt, before and after, as of
// now: the attempt keeps only the start of its current spell, so a spell's
// end is recorded as it ends.
func RecordEndedSpells(tx *Tx, before, after Attempt, now time.Time) {
	if item, ok := tx.Item(before.Item); !ok || item.Kind != "task" {
		return
	}
	for _, e := range endedSpells(before.Item, before, after, now) {
		tx.AppendTimeline(e)
	}
}

// endedSpells are the spells that ended between before and after, as of now.
func endedSpells(task string, before, after Attempt, now time.Time) []TimelineEvent {
	var out []TimelineEvent
	for _, s := range []struct {
		kind          string
		before, after time.Time
	}{{EventIdle, before.IdleSince, after.IdleSince}, {EventLimited, before.LimitedSince, after.LimitedSince}} {
		// A spell that ended as it began says nothing, and would keep the
		// key of a spell that starts at the same time.
		if !s.before.IsZero() && !s.before.Equal(s.after) && now.After(s.before) {
			out = append(out, spell(task, before.ID, s.kind, s.before, now))
		}
	}
	return out
}

// updateEvents are, of all, the task's updates a timeline shows: its sessions'
// starts, state changes, questions and their answers, and its queue and
// delivery updates, each request a span until the reply that ends its wait.
func updateEvents(tx *Tx, task string, all []Update) []TimelineEvent {
	ends, questions := waitEnds(all)
	var out []TimelineEvent
	seen := map[int]bool{}
	for i, u := range all {
		e, ok := updateEvent(task, u, questions)
		if !ok {
			continue
		}
		seen[u.ID] = true
		if end, ended, waits := waitEnd(tx, all[i+1:], u, e.Kind, ends); waits {
			e.End, e.Open = end.At, !ended
			if ended && end.Item != task && !seen[end.ID] {
				// A plan question's answer is about the plan.
				out = append(out, updateAt(task, end, settledAs(end)))
				seen[end.ID] = true
			}
		}
		out = append(out, e)
	}
	return out
}

// waitEnds are, among all, the first reply that ends each request's or
// question's wait, by its ID, and which of them are questions.
func waitEnds(all []Update) (map[int]Update, map[int]bool) {
	ends, questions, byID := map[int]Update{}, map[int]bool{}, map[int]Update{}
	for _, u := range all {
		questions[u.ID] = u.RequiresReply
		byID[u.ID] = u
	}
	for _, u := range all {
		if req, ok := byID[u.ReplyTo]; ok && endsWait(req, u) {
			if _, seen := ends[req.ID]; !seen {
				ends[req.ID] = u
			}
		}
	}
	return ends, questions
}

// waitEnd is what ended the wait of u, an update the timeline shows as an
// event of kind, and whether something did, when u waits: a question until
// its resolution, wherever it is, and a request until a reply ends it or,
// failing one, the next request of its kind among later.
func waitEnd(tx *Tx, later []Update, u Update, kind string, ends map[int]Update) (Update, bool, bool) {
	_, request := queueEnds[u.Kind]
	if !request && kind != EventQuestion {
		return Update{}, false, false
	}
	if end, ok := ends[u.ID]; ok {
		return end, true, true
	}
	if kind == EventQuestion {
		end, ok := resolution(tx, u.ID)
		return end, ok, true
	}
	end, ok := nextRequest(later, u.Kind)
	return end, ok, true
}

// updateEvent is the event u gives the task's timeline, if any. questions
// are the IDs of the questions among its updates.
func updateEvent(task string, u Update, questions map[int]bool) (TimelineEvent, bool) {
	_, waits := queueEnds[u.Kind]
	switch {
	case u.Kind == "execution" && strings.HasSuffix(u.Body, ": running"):
		e := updateAt(task, u, EventSessionStart)
		e.Attempt = strings.TrimSuffix(u.Body, ": running")
		return e, true
	case u.RequiresReply:
		return updateAt(task, u, EventQuestion), true
	case questions[u.ReplyTo] && (u.Kind == "decision" || u.Kind == "resolved" || u.Kind == KindPaneAnswer):
		return updateAt(task, u, settledAs(u)), true
	case questions[u.ReplyTo] && u.Kind == "reply":
		return updateAt(task, u, EventReply), true
	case waits || slices.Contains(pointKinds, u.Kind):
		return updateAt(task, u, u.Kind), true
	}
	return TimelineEvent{}, false
}

// updateAt is u as an event of kind on the task's timeline.
func updateAt(task string, u Update, kind string) TimelineEvent {
	detail := strings.TrimSpace(u.Body)
	if len(detail) > maxDetail {
		detail = strings.ToValidUTF8(detail[:maxDetail], "") + "…"
	}
	return TimelineEvent{Task: task, Source: SourceUpdate, SourceID: strconv.Itoa(u.ID), At: u.At, Kind: kind, Detail: detail}
}

// settledAs is the event kind of end, which settled a question: an answer,
// or its withdrawal.
func settledAs(end Update) string {
	if _, ok := end.Withdrawn(); ok {
		return EventWithdrawn
	}
	return EventAnswer
}

// endsWait reports whether reply ends the wait of req: a request's in its
// queue, or a question's once resolved.
func endsWait(req, reply Update) bool {
	if req.RequiresReply {
		return reply.Kind == "decision" || reply.Kind == "resolved" || reply.Kind == KindPaneAnswer
	}
	return slices.Contains(queueEnds[req.Kind], reply.Kind)
}

// resolution is what resolved question id, when something did.
func resolution(tx *Tx, id int) (Update, bool) {
	if r := tx.Resolution(id); r > 0 {
		return tx.Update(r)
	}
	return Update{}, false
}

// nextRequest is the next request of kind among later, which takes the
// place of one no reply ended.
func nextRequest(later []Update, kind string) (Update, bool) {
	for _, u := range later {
		if u.Kind == kind {
			return u, true
		}
	}
	return Update{}, false
}

// reviewEvents are the task's review rounds, each a span from its start to
// its submission, and each disposition of one.
func reviewEvents(rounds []ReviewRound) []TimelineEvent {
	var out []TimelineEvent
	for _, r := range rounds {
		start := r.Started
		if start.After(r.Finished) {
			start = r.Finished // the reviewer's clock ran ahead
		}
		out = append(out, TimelineEvent{Task: r.Task, Source: SourceReview, SourceID: r.ID, At: start, End: r.Finished,
			Kind: EventReview, Attempt: r.Attempt,
			Detail: fmt.Sprintf("round %d (%s) by %s: %s", r.Round, r.Reason, r.Model, r.Verdict)})
		if d := r.Disposition; d != nil && !d.At.IsZero() {
			out = append(out, TimelineEvent{Task: r.Task, Source: SourceReview, SourceID: r.ID + "/disposition", At: d.At,
				Kind: EventDisposition, Attempt: d.Attempt, Detail: fmt.Sprintf("round %d: %d findings disposed", r.Round, len(d.Findings))})
		}
	}
	return out
}
