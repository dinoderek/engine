package control

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// RefusedAskAfter is how long a host × harness may keep an item from
// starting, by refusing its launch, before the coordinator asks the
// operator about it: the stall notice's wait.
const RefusedAskAfter = 10 * time.Minute

// refusedGap is how far before its first read a new wait may be dated by
// the refusal the read names: a pass or so, the lag between a refusal and
// the next pass's read, but not a stop, an outage or anything else no pass
// saw.
const refusedGap = 2 * time.Minute

// refusedMisses is how many passes in a row that do not read an item end
// its wait, before a question: one, as when it dispatches the item again
// only for its host to refuse it again, ends nothing.
const refusedMisses = 2

// The first choice of a refused-launch question, and what the coordinator
// resolves one as once none of the items it asked about waits to start any
// more. An answer is matched to the stop the question itself stored, so one
// asked with an older text still stops.
const (
	ChoiceWaitFix     = "Wait for the fix"
	ResolutionStarted = "no longer waiting to start"
)

// RefusedRead is what one coordinator pass read of an item a host × harness
// keeps from starting by refusing its launch (reconcile.RefusedWaits).
type RefusedRead struct {
	Item          string
	Host, Harness string
	// Reason is the host's latest refusal, or why its status says the
	// harness cannot launch.
	Reason string
	// Since is when the refusal the read names was first made, as the
	// refused attempt shows; zero when no attempt shows it.
	Since time.Time
	// Recovered is set while recovery handles the item's wait: it is
	// recorded, but no question asks about it.
	Recovered bool
}

// RefusedAsk is what the coordinator keeps of the items one host × harness
// keeps from starting, on the host's record by harness.
type RefusedAsk struct {
	// Question is the latest question asked about the pair.
	Question int `json:"question,omitempty"`
	// Items are the items waiting on the pair, by ID, until each starts.
	Items map[string]RefusedWait `json:"items,omitempty"`
}

// RefusedWait is one item a host × harness keeps from starting.
type RefusedWait struct {
	// Since is when the item began to wait, and Missed how many passes in a
	// row have not read it since.
	Since  time.Time `json:"since"`
	Missed int       `json:"missed,omitempty"`
	// Question is the question that asked about the item, once one has, and
	// Acted is set once the coordinator has run the operator's answer to it.
	Question int  `json:"question,omitempty"`
	Acted    bool `json:"acted,omitempty"`
}

// refusals is every host's RefusedAsk, by host and harness, as one
// SawRefusals changes them.
type refusals map[string]map[string]RefusedAsk

// SawRefusals records one coordinator pass's reads of the items a host ×
// harness keeps from starting by refusing their launch, with what hosts
// (every host in hosts.toml) and the reads' hosts have recorded, in one
// transaction:
//
//   - An item waits from its first read, or from the read's refusal when
//     that is earlier, though no more than refusedGap earlier, until it
//     starts, ends, is held or its plan stops coordinating. Until it is
//     asked about, a wait also ends after refusedMisses passes in a row that
//     do not read it: one, such as one that dispatches it again, ends
//     nothing.
//   - Once an item read this pass has waited RefusedAskAfter, with no
//     question about it yet and no recovery handling it
//     (RefusedRead.Recovered), the operator gets one, holding nothing: wait
//     for the host to be fixed, the recommended answer and what no answer
//     does, or stop. Items on one host × harness share a question as limit
//     questions do: one joins a question covering several; one asked while a
//     question about one other is open replaces it, resolved as superseded.
//     No item is asked about twice while it waits.
//   - An answer is run once: a stop holds each task, as `engine task stop`
//     does, and stops a planner's plan, as `engine plan stop` does. Waiting
//     runs nothing.
//   - A question none of whose items waits any more resolves as
//     ResolutionStarted.
func (s Service) SawRefusals(hosts []string, reads []RefusedRead) error {
	return s.write(func(tx *Tx) error {
		for _, r := range reads {
			hosts = append(hosts, r.Host)
		}
		all := loadRefusals(tx, hosts)
		had := slices.Collect(maps.Keys(all))
		var err error
		all.each(func(host, harness string) {
			if err == nil {
				err = s.settleRefused(tx, all, host, harness)
			}
		})
		if err != nil {
			return err
		}
		read := all.read(tx, reads, s.now())
		all.missed(reads)
		all.each(func(host, harness string) { s.askRefused(tx, all, host, harness, read) })
		for _, host := range slices.Sorted(maps.Keys(all)) {
			rec := tx.Host(host)
			rec.Refusals = all[host]
			if len(rec.Refusals) == 0 {
				rec.Refusals = nil
			}
			if slices.Contains(had, host) || rec.Refusals != nil {
				tx.PutHost(host, rec)
			}
		}
		return nil
	})
}

// loadRefusals is what hosts' records keep of the items they keep from
// starting.
func loadRefusals(tx *Tx, hosts []string) refusals {
	all := refusals{}
	for _, host := range hosts {
		if rec := tx.Host(host); len(rec.Refusals) > 0 {
			all[host] = rec.Refusals
		}
	}
	return all
}

// each calls do for every host × harness of all, in host then harness
// order, as they are when it starts.
func (all refusals) each(do func(host, harness string)) {
	for _, host := range slices.Sorted(maps.Keys(all)) {
		for _, harness := range slices.Sorted(maps.Keys(all[host])) {
			do(host, harness)
		}
	}
}

// set puts ask as host × harness's, dropping it once no item waits there.
func (all refusals) set(host, harness string, ask RefusedAsk) {
	if all[host] == nil {
		all[host] = map[string]RefusedAsk{}
	}
	all[host][harness] = ask
	if len(ask.Items) == 0 {
		delete(all[host], harness)
	}
}

// find is where item waits, if anywhere.
func (all refusals) find(item string) (host, harness string, w RefusedWait, ok bool) {
	for h, byHarness := range all {
		for hn, ask := range byHarness {
			if w, ok := ask.Items[item]; ok {
				return h, hn, w, true
			}
		}
	}
	return "", "", RefusedWait{}, false
}

// read records reads as of now, and returns them by host × harness. An item
// not yet asked about waits where it was read last; one asked about stays
// with its question. An item that no longer waits to start is not read.
func (all refusals) read(tx *Tx, reads []RefusedRead, now time.Time) map[pair][]RefusedRead {
	out := map[pair][]RefusedRead{}
	for _, r := range reads {
		if !waitsToStart(tx, r.Item) {
			continue
		}
		at := pair{r.Host, r.Harness}
		out[at] = append(out[at], r)
		// A new wait goes back to the read's refusal, but never past
		// refusedGap: an older one was not refused continuously since.
		since := now
		if !r.Since.IsZero() && r.Since.Before(since) {
			since = later(r.Since, now.Add(-refusedGap))
		}
		w := RefusedWait{}
		if host, harness, old, ok := all.find(r.Item); ok {
			w = old
			if old.Question > 0 || at == (pair{host, harness}) {
				at = pair{host, harness}
			} else {
				ask := all[host][harness]
				delete(ask.Items, r.Item)
				all.set(host, harness, ask)
			}
		}
		if w.Since.IsZero() || since.Before(w.Since) {
			w.Since = since
		}
		w.Missed = 0
		ask := all[at.host][at.harness]
		if ask.Items == nil {
			ask.Items = map[string]RefusedWait{}
		}
		ask.Items[r.Item] = w
		all.set(at.host, at.harness, ask)
	}
	return out
}

// missed counts a pass that did not read them against the waits not yet
// asked about, ending each once refusedMisses passes in a row have not.
func (all refusals) missed(reads []RefusedRead) {
	all.each(func(host, harness string) {
		ask := all[host][harness]
		for id, w := range ask.Items {
			if w.Question > 0 || slices.ContainsFunc(reads, func(r RefusedRead) bool { return r.Item == id }) {
				continue
			}
			w.Missed++
			ask.Items[id] = w
			if w.Missed >= refusedMisses {
				delete(ask.Items, id)
			}
		}
		all.set(host, harness, ask)
	})
}

// pair is a host × harness.
type pair struct{ host, harness string }

// settleRefused runs the operator's answers to host × harness's questions,
// then drops the items that no longer wait, resolving the pair's open
// question once none it asked about waits.
func (s Service) settleRefused(tx *Tx, all refusals, host, harness string) error {
	if err := s.actOnRefused(tx, all, host, harness); err != nil {
		return err
	}
	ask := all[host][harness]
	for id := range ask.Items {
		if !waitsToStart(tx, id) {
			delete(ask.Items, id)
		}
	}
	if ask.Question > 0 && tx.Resolution(ask.Question) == 0 && len(asked(ask, ask.Question)) == 0 {
		tx.AppendUpdate(coordinatorActor, Request{ReplyTo: ask.Question}, "resolved", ResolutionStarted, s.now())
	}
	all.set(host, harness, ask)
	return nil
}

// waitsToStart reports whether item still waits to start: it is open, not
// held, and its plan coordinates; a planner's attempt is dispatching, and a
// task's current attempt, if any, has not launched, or gave up a task that is
// to do again.
func waitsToStart(tx *Tx, id string) bool {
	item, ok := tx.Item(id)
	if !ok || Closed(item.State) || item.State == "failed" || item.Dropped != nil || item.Held || !Root(tx, item).Coordinating {
		return false
	}
	at, ok := tx.Attempt(item.Attempt)
	if item.Kind == "plan" {
		return at.State == "dispatching"
	}
	return !ok || at.State == "dispatching" || at.State == "ended" || item.State == "todo"
}

// asked are the items of ask that question q asked about, by number.
func asked(ask RefusedAsk, q int) []string {
	var out []string
	for id, w := range ask.Items {
		if w.Question == q {
			out = append(out, id)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return Number(a) - Number(b) })
	return out
}

// askRefused asks the operator about host × harness's items read this pass
// that have waited RefusedAskAfter with no question yet.
func (s Service) askRefused(tx *Tx, all refusals, host, harness string, read map[pair][]RefusedRead) {
	reads := read[pair{host, harness}]
	ask := all[host][harness]
	var due []string
	reason := ""
	for _, r := range reads {
		if w, ok := ask.Items[r.Item]; ok && !r.Recovered && w.Question == 0 && s.now().Sub(w.Since) >= RefusedAskAfter && !slices.Contains(due, r.Item) {
			due = append(due, r.Item)
			reason = cmp.Or(reason, r.Reason)
		}
	}
	if len(due) == 0 {
		return
	}
	open := ask.Question > 0 && tx.Resolution(ask.Question) == 0
	covered := asked(ask, ask.Question)
	q := ask.Question
	if !open || len(covered) < 2 {
		if !open {
			covered = nil
		}
		items := append(covered, due...)
		slices.SortFunc(items, func(a, b string) int { return Number(a) - Number(b) })
		q = s.askAboutRefused(tx, host, harness, reason, items)
		if open {
			tx.AppendUpdate(coordinatorActor, Request{ReplyTo: ask.Question}, "resolved",
				fmt.Sprintf("%s\nby question %d, which covers %s", ResolutionSuperseded, q, strings.Join(items, ", ")), s.now())
		}
		due = items
		ask.Question = q
	}
	for _, id := range due {
		w := ask.Items[id]
		w.Question, w.Acted = q, false
		ask.Items[id] = w
	}
	all.set(host, harness, ask)
}

// askAboutRefused asks the operator about items, which host keeps from
// starting by refusing to launch harness for reason, and returns the
// question.
func (s Service) askAboutRefused(tx *Tx, host, harness, reason string, items []string) int {
	names := strings.Join(items, ", ")
	stop, lead := "Stop them", fmt.Sprintf("%d items cannot start: %s refuses to launch %s.", len(items), host, harness)
	detail := fmt.Sprintf("Items: %s.\n\n%s refused: %s\n\n"+
		"Wait: fix the host; each starts on its own once %s accepts it, as with no answer. "+
		"Stop: holds each task until `engine task resume`, ending a refused dispatch as `engine task stop` does, and stops a planner's plan until `engine run`, as `engine plan stop` does.",
		names, host, reason, host)
	if len(items) == 1 {
		id := items[0]
		stop = "Stop " + id
		item := tx.item(id)
		what := fmt.Sprintf("holds %s, so it is not dispatched, until `engine task resume %s`", id, id)
		switch {
		case item.Kind == "plan":
			what = fmt.Sprintf("stops %s's coordination, as `engine plan stop %s` does, until `engine run %s`", id, id, id)
		case tx.attempt(item.Attempt).State == "dispatching":
			what = fmt.Sprintf("holds %s until `engine task resume %s`, ending its dispatch as `engine task stop %s` does", id, id, id)
		}
		lead = fmt.Sprintf("%s cannot start: %s refuses to launch %s.", id, host, harness)
		detail = fmt.Sprintf("%s refused: %s\n\n"+
			"Wait: fix the host; %s starts on its own once %s accepts it, as with no answer. Stop: %s.",
			host, reason, id, host, what)
	}
	recommended := 0
	u := tx.AppendMessage(coordinatorActor, Request{Recipient: "operator", RequiresReply: true,
		Choices: []string{ChoiceWaitFix, stop}, Recommended: &recommended, Class: "environment"}, "ask",
		NoticeOf(NoticeFleetQuestion, lead, detail, ""), s.now())
	u.Host = host
	tx.PutUpdate(u)
	return u.ID
}

// actOnRefused runs, once, the operator's answer to each of host ×
// harness's questions: a stop is the question's second choice, and the
// answer the first line of its resolution.
func (s Service) actOnRefused(tx *Tx, all refusals, host, harness string) error {
	ask := all[host][harness]
	var questions []int
	for _, w := range ask.Items {
		if w.Question > 0 && !w.Acted && !slices.Contains(questions, w.Question) {
			questions = append(questions, w.Question)
		}
	}
	slices.Sort(questions)
	for _, q := range questions {
		by := tx.Resolution(q)
		if by == 0 {
			continue
		}
		items := asked(ask, q)
		for _, id := range items {
			w := ask.Items[id]
			w.Acted = true
			ask.Items[id] = w
		}
		answer, _, _ := strings.Cut(tx.update(by).Body, "\n")
		if choices := tx.update(q).Choices; len(choices) < 2 || answer != choices[1] {
			continue
		}
		if err := s.stopRefused(tx, host, by, items); err != nil {
			return err
		}
	}
	all.set(host, harness, ask)
	return nil
}

// stopRefused stops items, as the operator answered in update by, and tells
// the operator what it did.
func (s Service) stopRefused(tx *Tx, host string, by int, items []string) error {
	// The operator's answer is their go-ahead.
	as := Actor{Name: coordinatorActor.Name, Role: "operator"}
	var stopped, left []string
	for _, id := range items {
		if !waitsToStart(tx, id) {
			continue
		}
		err := s.stopWaiting(tx, as, id)
		var p *Problem
		switch {
		case err == nil:
			stopped = append(stopped, id)
		case errors.As(err, &p) && p.Status == 409:
			left = append(left, fmt.Sprintf("%s (%s)", id, p.Message))
		default:
			return err
		}
	}
	text := fmt.Sprintf("As answered in update %d, the coordinator stopped nothing: none of its items waits to start any more.", by)
	if len(left) > 0 {
		text = fmt.Sprintf("As answered in update %d, the coordinator stopped nothing.", by)
	}
	const held = "A task is held until `engine task resume`, a plan until `engine run`."
	switch {
	case len(stopped) == 1:
		text = fmt.Sprintf("As answered in update %d, the coordinator stopped %s.\n\n%s", by, stopped[0], held)
	case len(stopped) > 1:
		text = fmt.Sprintf("As answered in update %d, the coordinator stopped %d items.\n\nStopped: %s. %s", by, len(stopped), strings.Join(stopped, ", "), held)
	}
	if len(left) > 0 {
		text += "\n\nThe server refused to stop " + strings.Join(left, "; ") + "."
	}
	s.hostNote(tx, host, text)
	return nil
}

// stopWaiting stops one item that waits to start: a plan's coordination, as
// `engine plan stop` does; a task's dispatch, as `engine task stop` does;
// or, for a task with none, its next dispatch, holding it in todo, out of
// the merge queue, until `engine task resume`.
func (s Service) stopWaiting(tx *Tx, as Actor, id string) error {
	item := tx.item(id)
	if item.Kind == "plan" {
		_, err := s.transition(tx, as, Request{Op: "stop", ID: id})
		return err
	}
	if at, ok := tx.Attempt(item.Attempt); ok && at.State != "ended" {
		_, err := s.stopTask(tx, as, Request{Op: "task-stop", ID: id})
		return err
	}
	withdraw(tx, as, item, "the operator stopped the task", s.now())
	item.State, item.Held, item.HeldBy = "todo", true, ""
	item.Version++
	tx.PutItem(item)
	tx.AppendUpdate(as, Request{ID: id}, "held", "the operator stopped the task before it started; it is held until resumed", s.now())
	s.withdrawQuestions(tx, item, "the operator stopped the task")
	return nil
}
