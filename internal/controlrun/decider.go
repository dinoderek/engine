package controlrun

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

const (
	// deciderLimit is how long the agent decider has to answer a question.
	deciderLimit = 10 * time.Minute
	// maxDeciders is how many decider calls run at once.
	maxDeciders = 4
)

// deciderLoop holds the decider runs this process started, by the ID of the
// update that records each, until a pass collects them. out counts their
// calls still running, and wg tracks those for SettleDeciders.
type deciderLoop struct {
	mu      sync.Mutex
	running map[int]*deciderCall
	out     int
	wg      sync.WaitGroup
	// unhosted is when a pass first found no host to run a decider on a
	// question, by its ID; only passes use it.
	unhosted map[int]time.Time
}

func (c *Coordinator) deciderState() *deciderLoop {
	if c.deciders == nil {
		c.deciders = &deciderLoop{}
	}
	return c.deciders
}

// SettleDeciders waits until the decider calls now running have replied.
func (c *Coordinator) SettleDeciders() { c.deciderState().wg.Wait() }

// deciderCall is one run: the evidence it was given, when it is given up on,
// and its reply once done.
type deciderCall struct {
	question recovery.Question
	due      time.Time
	done     bool
	reply    hostops.Diagnosis
	err      error
}

// asked is a question with what its decider's evidence is built from: the
// item it was asked for, its plan, their newest updates and the attempt that
// asked.
type asked struct {
	update     control.Update
	item, plan control.Item
	updates    []control.Update
	attempt    control.Attempt
}

// decideQuestions collects the agent decider's runs and starts one on each
// question newly due, whether or not a plan is coordinated.
func (c *Coordinator) decideQuestions(ctx context.Context) {
	// A server shutting down has cancelled its calls: the next one's first
	// pass drops their runs and starts them again.
	if ctx.Err() != nil {
		return
	}
	turns, err := c.Service.DeciderTurns()
	if err != nil {
		c.log("decider: %v", err)
		return
	}
	var due []control.DeciderTurn
	open := map[int]bool{}
	for _, t := range turns {
		if t.Run == 0 {
			due = append(due, t)
			continue
		}
		open[t.Run] = true
		c.collectDecider(t)
	}
	l := c.deciderState()
	l.mu.Lock()
	for run := range l.running {
		if !open[run] { // answered meanwhile
			delete(l.running, run)
		}
	}
	l.mu.Unlock()
	maps.DeleteFunc(l.unhosted, func(id int, _ time.Time) bool {
		return !slices.ContainsFunc(due, func(t control.DeciderTurn) bool { return t.Question.ID == id })
	})
	if len(due) == 0 {
		return
	}
	cfg, fleet := c.deciderFleet()
	for _, t := range due {
		c.startDecider(t, cfg, fleet)
	}
}

// deciderFleet is the hosts as they are now, with their pauses and usage
// limits, and empty when hosts.toml cannot be read.
func (c *Coordinator) deciderFleet() (*hosts.Config, reconcile.Fleet) {
	cfg, local, err := c.configuration()
	if err != nil {
		c.log("decider: %v", err)
		return nil, reconcile.Fleet{}
	}
	fleet := c.readFleet(cfg, local)
	err = read(c.Service.Store, func(tx *control.Tx) error {
		fleet.Now, fleet.Limits, fleet.Hosts = c.now(), control.HarnessLimits(tx), pausedHosts(tx, fleet.Hosts, c.now())
		return nil
	})
	if err != nil {
		c.log("decider: %v", err)
		return nil, reconcile.Fleet{}
	}
	return cfg, fleet
}

// deciderPlace is the host and harness a decider runs on, and its model.
type deciderPlace struct {
	reconcile.Seat
	hosts.TierModel
	cfg *hosts.Config
}

// deciderSeat is where a decider runs: on the asking host if it can, which
// needs no worker slot there, else on any host that can.
func deciderSeat(fleet reconcile.Fleet, host string) (reconcile.Seat, bool) {
	seats := fleet.DiagnosisSeats()
	if len(seats) == 0 {
		return reconcile.Seat{}, false
	}
	return seats[max(0, slices.IndexFunc(seats, func(s reconcile.Seat) bool { return s.Host == host }))], true
}

// startDecider runs a decider on t's question, which waits while maxDeciders
// already run, and while no host can run one (noHost).
func (c *Coordinator) startDecider(t control.DeciderTurn, cfg *hosts.Config, fleet reconcile.Fleet) {
	q, err := c.asked(t.Question)
	if err != nil {
		c.log("decider: question %d: %v", t.Question.ID, err)
		return
	}
	l := c.deciderState()
	l.mu.Lock()
	free := l.out < maxDeciders
	l.mu.Unlock()
	seat, ok := deciderSeat(fleet, q.attempt.Host)
	at := deciderPlace{Seat: seat, cfg: cfg}
	if ok {
		if at.TierModel, err = cfg.Model(seat.Harness, hosts.Decider); err != nil {
			c.log("decider: %v", err)
			ok = false
		}
	}
	if !ok {
		c.noHost(t)
		return
	}
	delete(l.unhosted, t.Question.ID)
	if !free {
		return
	}
	run := c.recordDecider(t, fmt.Sprintf("%s on %s: %s %s %s", recovery.DeciderPrompt, at.Host, at.Harness, at.Model, at.Effort))
	if run == 0 {
		return
	}
	call := &deciderCall{question: c.deciderEvidence(q), due: c.now().Add(deciderLimit + diagnosisGrace)}
	c.dispatchDecider(run, call, q, at)
}

// noHost leaves t's question waiting for a host, but its recommendation, if
// it has one, for no longer than a run may take: counted from the first pass
// that found none, not from when the question fell due, which may be long
// past when the server or the setting comes on.
func (c *Coordinator) noHost(t control.DeciderTurn) {
	l := c.deciderState()
	since, ok := l.unhosted[t.Question.ID]
	if !ok {
		if l.unhosted == nil {
			l.unhosted = map[int]time.Time{}
		}
		l.unhosted[t.Question.ID] = c.now()
		return
	}
	if t.Question.Recommended == nil || c.now().Before(since.Add(deciderLimit)) {
		return
	}
	if run := c.recordDecider(t, "no host"); run != 0 {
		c.endDecider(run, control.DeciderOutcome{Failed: fmt.Sprintf("no host could run it within %.0f minutes", deciderLimit.Minutes())})
	}
}

// recordDecider records that a decider starts on t's question, and is its
// run, 0 when none may start now.
func (c *Coordinator) recordDecider(t control.DeciderTurn, where string) int {
	run, err := c.Service.StartDecider(t.Question.ID, where)
	if err != nil {
		c.log("decider: question %d: %v", t.Question.ID, err)
	}
	return run
}

func (c *Coordinator) endDecider(run int, o control.DeciderOutcome) {
	if err := c.Service.EndDecider(run, o); err != nil {
		c.log("decider: run %d: %v", run, err)
	}
}

// asked reads the records a decider's evidence is built from.
func (c *Coordinator) asked(u control.Update) (asked, error) {
	q := asked{update: u}
	err := read(c.Service.Store, func(tx *control.Tx) error {
		id := u.Task
		if id == "" {
			id = u.Item
		}
		q.item, _ = tx.Item(id)
		if q.item.Plan != "" {
			q.plan, _ = tx.Item(q.item.Plan)
		}
		attempt := u.Author
		if _, ok := tx.Attempt(attempt); !ok {
			attempt = q.item.Attempt
		}
		q.attempt, _ = tx.Attempt(attempt)
		seen := map[int]bool{}
		for _, about := range []string{q.item.ID, q.plan.ID} {
			n := 0
			for v := range tx.UpdatesAboutNewestFirst(about) {
				if n++; n > maxEvidenceUpdates/2 || about == "" {
					break
				}
				if !seen[v.ID] {
					seen[v.ID] = true
					q.updates = append(q.updates, v)
				}
			}
		}
		return tx.Err()
	})
	return q, err
}

// deciderEvidence is q's evidence without the diff, which the run reads.
func (c *Coordinator) deciderEvidence(q asked) recovery.Question {
	u := q.update
	out := recovery.Question{Prompt: recovery.DeciderPrompt, Now: c.now(), Ref: fmt.Sprintf("question:%d", u.ID), ID: u.ID,
		Asked: u.At, Class: u.Class, Choices: recovery.ChoicesOf(u.Choices), Untrusted: recovery.AskText{Question: u.Body, Undo: u.Undo},
		Updates: reconcile.UpdatesEv(q.updates), Diff: recovery.DiffEv{Ref: "diff"}}
	if u.Recommended != nil {
		out.Recommended = strconv.Itoa(*u.Recommended + 1)
	}
	card := func(it control.Item) recovery.CardEv {
		return recovery.CardEv{Ref: it.Kind + ":" + it.ID, ID: it.ID, Untrusted: it.Title + "\n\n" + it.Body}
	}
	if q.item.Kind == "plan" {
		out.Plan = card(q.item)
		return out
	}
	out.Card = card(q.item)
	if q.plan.ID != "" {
		out.Plan = card(q.plan)
	}
	return out
}

// dispatchDecider reads the asking session's diff and runs the decider, on
// its own goroutine; a later pass collects the reply. The diff counts
// against the run's time, and one that cannot be read is said to be missing.
func (c *Coordinator) dispatchDecider(run int, call *deciderCall, q asked, at deciderPlace) {
	clients := c.DiagnosisClient
	if clients == nil {
		clients = c.Client
	}
	var asking remote.Client
	if h, ok := at.cfg.Hosts[q.attempt.Host]; ok && q.attempt.RunID != "" && q.attempt.Branch != "" {
		asking = c.Client(h)
	}
	diff := hostops.WorkDiffRequest{RunID: q.attempt.RunID, Branch: q.attempt.Branch}
	if q.plan.Integration != nil {
		diff.Base = q.plan.Integration.Branch
	}
	client, question := clients(at.cfg.Hosts[at.Host]), call.question
	l := c.deciderState()
	l.mu.Lock()
	if l.running == nil {
		l.running = map[int]*deciderCall{}
	}
	l.running[run] = call
	l.out++
	l.mu.Unlock()
	l.wg.Go(func() {
		started := time.Now()
		question.Diff = readDiff(asking, diff)
		question = question.Bounded()
		// The evidence is plain data, which always encodes.
		evidence, _ := json.Marshal(question)
		left := max(time.Minute, deciderLimit-time.Since(started))
		reply, err := client.Diagnose(hostops.DiagnoseRequest{Harness: at.Harness, Prompt: question.Instruction(),
			Schema: json.RawMessage(question.Schema()), Evidence: evidence, TimeoutSeconds: int(left.Seconds()), Model: at.Model, Effort: at.Effort})
		l.mu.Lock()
		defer l.mu.Unlock()
		call.question, call.reply, call.err, call.done = question, reply, err, true
		l.out--
	})
}

// readDiff is what the asking session changed, or why it is not known.
func readDiff(asking remote.Client, r hostops.WorkDiffRequest) recovery.DiffEv {
	out := recovery.DiffEv{Ref: "diff"}
	if asking == nil {
		out.Missing = "the question names no session with a worktree"
		return out
	}
	got, err := remote.WorkDiff(asking, r)
	switch {
	case err != nil:
		out.Missing, out.Untrusted = "its host could not read it, and said what follows", err.Error()
	case got.Diff == "":
		out.Missing = "the session changed nothing yet"
	default:
		out.Untrusted = got.Diff
		if got.Cut {
			out.Missing = "the rest of a diff cut for length"
		}
	}
	return out
}

// collectDecider ends t's run once it replied, or once it cannot: one this
// process did not start is dropped, to start again, and one past its due
// time failed.
func (c *Coordinator) collectDecider(t control.DeciderTurn) {
	l := c.deciderState()
	l.mu.Lock()
	call, ok := l.running[t.Run]
	if ok && !call.done && c.now().Before(call.due) {
		l.mu.Unlock()
		return
	}
	delete(l.running, t.Run)
	var got deciderCall
	if ok {
		got = *call
	}
	l.mu.Unlock()
	switch {
	case !ok:
		c.endDecider(t.Run, control.DeciderOutcome{Dropped: "engine serve restarted while it ran"})
	case !got.done:
		c.endDecider(t.Run, control.DeciderOutcome{Failed: fmt.Sprintf("it took over %.0f minutes", deciderLimit.Minutes())})
	default:
		c.endDecider(t.Run, deciderOutcome(t.Question, got))
	}
}

// deciderOutcome reads a decider's reply: its answer, or why it has none.
func deciderOutcome(q control.Update, call deciderCall) control.DeciderOutcome {
	switch {
	case call.err != nil:
		return control.DeciderOutcome{Failed: clip("it could not run: " + recovery.Redact(call.err.Error()))}
	case call.reply.TimedOut:
		return control.DeciderOutcome{Failed: fmt.Sprintf("it took over %.0f minutes", deciderLimit.Minutes())}
	case call.reply.Failed != "":
		return control.DeciderOutcome{Failed: clip(recovery.Redact(call.reply.Failed))}
	}
	a, err := call.question.Answer(call.reply.Answer)
	if err != nil {
		return control.DeciderOutcome{Failed: clip("invalid answer: " + err.Error())}
	}
	out := control.DeciderOutcome{HandBack: a.HandBack, Decision: a.Own, Reason: a.Reason, Undo: a.Undo}
	if !a.HandBack && a.Own == "" {
		out.Decision = q.Choices[a.Pick]
	}
	return out
}
