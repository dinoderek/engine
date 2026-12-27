package controlrun

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// apply does one action of a pass decided on tx. A Merge is applied by
// merge, before the rest of the pass.
func (c *Coordinator) apply(tx *control.Tx, a reconcile.Action, cfg *hosts.Config) error {
	switch a.Kind {
	case reconcile.Dispatch:
		return c.dispatch(tx, a, cfg)
	case reconcile.SetState:
		if err := c.change(a.Item, a.State); err != nil || a.Key == "" {
			return err
		}
		return c.notice(a.Item, a.Key, a.Parts)
	case reconcile.EndAttempt:
		return c.endAttempt(a)
	case reconcile.Notice:
		return c.mark(a)
	case reconcile.Resume:
		return c.resume(a, cfg)
	case reconcile.Release:
		return c.release(a, cfg)
	case reconcile.Stop:
		return c.stop(a.Item)
	}
	return nil
}

// endAttempt ends a dead session's attempt and tells the operator how: a
// vanished task resumes, a session that died before claiming its task is
// dispatched again once, and a second early death, or the crash that makes
// control.DeathCap in a row, fails the task. Outside legacy, recovery's
// death class chooses what follows a death short of those. A death while
// an upgrade ran is reported as an engine bug, with its tail. Any other
// death in a host-wide loss says nothing more: its host's notice did.
func (c *Coordinator) endAttempt(a reconcile.Action) error {
	if a.AtLimit {
		return c.endAtLimit(a)
	}
	end := c.Service.EndDead
	if a.OOM {
		end = func(id, body, tail string) (control.Attempt, error) {
			return c.Service.EndOOM(id, body, tail, a.MemoryPeak)
		}
	}
	at, err := end(a.Attempt, a.Text, a.Tail)
	if err == nil && at.Upgraded {
		return c.notice(a.Item, "upgrade-death/"+at.ID, control.NoticeOf(control.NoticeSession, capital(a.Text)+" while engine upgrade ran.",
			control.Paragraphs("No session should die from an upgrade, so this is an engine bug: report it, with the tail below. The death counts toward no limit, and "+
				c.nextAfterDeath(a.Item, at, "the work resumes", "the work")+".",
				tails([]control.Attempt{at})), ""))
	}
	if err != nil || at.HostLost {
		// A host-wide loss told the operator once for the host.
		return err
	}
	plan, history, err := c.history(a.Item)
	if err != nil {
		return err
	}
	if plan {
		return c.plannerEnded(history, a, at)
	}
	switch {
	case at.Reason == control.EndVanished:
		return c.session(a.Item, "vanished/"+at.ID, capital(a.Text)+"; "+c.nextAfterDeath(a.Item, at, "the task stays resumable and is dispatched again as a resume", "the task")+".", "")
	case at.Reason == control.EndEarlyDeath:
		return c.session(a.Item, "early/"+at.ID, capital(a.Text)+" before it claimed the task; "+c.nextAfterDeath(a.Item, at, "the task is dispatched again once", "the task")+".", tails([]control.Attempt{at}))
	case at.Early:
		return c.failed(at, capital(a.Text)+" before it claimed the task, for the second time; the task failed.", tails(earlyAttempts(history)))
	case at.Crashed:
		return c.failed(at, fmt.Sprintf("%s after claiming the task, %d such deaths in a row; the task failed.",
			capital(a.Text), control.DeathCap), tails(lastCrashes(history)))
	}
	return c.failed(at, capital(a.Text)+".", "")
}

// endAtLimit ends the attempt of a session that died at a usage limit,
// resumable, and tells the operator when its task is dispatched again: a
// probe's end, which only restarts the wait, tells no one.
func (c *Coordinator) endAtLimit(a reconcile.Action) error {
	at, err := c.Service.EndAtLimit(a.Attempt, a.Text, a.ResetsAt)
	if err != nil || a.Probe {
		return err
	}
	if at.APIKeyName != "" {
		return c.session(a.Item, "limit-death/"+at.ID, fmt.Sprintf("%s on %s using api key %q.", capital(a.Text), at.Host, at.APIKeyName),
			"The failure is recorded on the attempt and recovery keeps the same key.")
	}
	plan, history, err := c.history(a.Item)
	if err != nil {
		return err
	}
	if plan {
		return c.plannerAtLimit(history, a, at)
	}
	return c.session(a.Item, "limit-death/"+at.ID, fmt.Sprintf("%s; the task stays resumable and is dispatched again %s, from its own branch.", capital(a.Text), limitWhen(at)),
		fmt.Sprintf("Until then no task starts on %s on %s; another host or harness with quota may take it.", at.Harness, at.Host))
}

// limitWhen says when the item of at, ended at a usage limit, is dispatched
// again.
func limitWhen(at control.Attempt) string {
	if reconcile.KnownReset(at.ResetsAt, at.Ended) {
		return "at " + time.Unix(at.ResetsAt, 0).Add(reconcile.ResumeDelay).UTC().Format(time.RFC3339) + ", once the reset has passed"
	}
	return fmt.Sprintf("by a probe every %d minutes, the reset being unknown", int(reconcile.ProbeEvery.Minutes()))
}

// history is whether item is a plan, and all its attempts, as the records
// hold them now.
func (c *Coordinator) history(item string) (plan bool, attempts []control.Attempt, err error) {
	err = read(c.Service.Store, func(tx *control.Tx) error {
		it, _ := tx.Item(item)
		plan, attempts = it.Kind == "plan", tx.AttemptsFor(item)
		return nil
	})
	return plan, attempts, err
}

// earlyAttempts are the attempts of at's task that died before claiming it,
// oldest first, at the newest.
func earlyAttempts(history []control.Attempt) []control.Attempt {
	return attemptsOf(history, func(o control.Attempt) bool { return o.Early })
}

// lastCrashes are the last two crashes of at's item, at the newest: the
// deaths the cap counted last.
func lastCrashes(history []control.Attempt) []control.Attempt {
	out := attemptsOf(history, func(o control.Attempt) bool { return o.Crashed })
	return out[max(0, len(out)-2):]
}

// attemptsOf are the attempts of one item among history that keep, oldest
// first.
func attemptsOf(history []control.Attempt, keep func(control.Attempt) bool) []control.Attempt {
	var out []control.Attempt
	for _, o := range history {
		if keep(o) {
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(x, y control.Attempt) int { return control.Number(x.ID) - control.Number(y.ID) })
	return out
}

// tails is each attempt's pane log tail, for a notice's detail.
func tails(attempts []control.Attempt) string {
	var texts []string
	for _, at := range attempts {
		texts = append(texts, fmt.Sprintf("Pane log tail of %s:\n%s", at.ID, cmp.Or(at.Tail, "(the host showed no pane log)")))
	}
	return control.Paragraphs(texts...)
}

// session tells the operator, once per key, a session notice: lead, then
// the detail a renderer folds.
func (c *Coordinator) session(item, key, lead, detail string) error {
	return c.notice(item, key, control.NoticeOf(control.NoticeSession, lead, detail, ""))
}

// failed tells the operator that at's end failed its task, which then waits
// for them.
func (c *Coordinator) failed(at control.Attempt, lead, detail string) error {
	return c.notice(at.Item, "failed/"+at.ID, control.NoticeOf(control.NoticeStuck, lead, detail, ""))
}

// capital is text with its first letter upper case, as a lead starts.
func capital(text string) string {
	r, n := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(r)) + text[n:]
}

// mark sends a notice, then records on its attempt what it flagged: the
// stall's start or wait, the last activity of a quiet session, or the limit
// reset it alerted.
func (c *Coordinator) mark(a reconcile.Action) error {
	send := c.notice
	switch {
	case a.Thread:
		send = c.thread
	case a.Host != "":
		send = func(id, key string, p control.Parts) error { return c.hostNotice(a.Host, id, key, p) }
	}
	if err := send(a.Item, a.Key, a.Parts); err != nil || a.Attempt == "" {
		return err
	}
	if a.Stalled.IsZero() && a.Limit == 0 {
		return nil
	}
	return write(c.Service.Store, func(tx *control.Tx) error {
		at, _ := tx.Attempt(a.Attempt)
		switch {
		case !a.Stalled.IsZero():
			at.Notice = a.Stalled
		case a.Far:
			at.FarFor = a.Limit
		default:
			at.StuckFor = a.Limit
		}
		tx.PutAttempt(at)
		return nil
	})
}

// ResumeText is what a resume types into a session stopped at a usage
// limit.
const ResumeText = "continue"

// resume types continue once per reset, after rechecking that the attempt
// is current and no hard stop parks it.
func (c *Coordinator) resume(a reconcile.Action, cfg *hosts.Config) error {
	return c.resumeChecked(a, cfg, nil)
}

func (c *Coordinator) resumeChecked(a reconcile.Action, cfg *hosts.Config, d *reconcile.Decision) error {
	if c.Resume == nil {
		return nil
	}
	eligible := false
	var at control.Attempt
	err := write(c.Service.Store, func(tx *control.Tx) error {
		current, _ := tx.Item(a.Item)
		if control.OwnQuestion(tx, current.ID) > 0 {
			return nil
		}
		at, _ = tx.Attempt(current.Attempt)
		if d != nil && (at.RunID != d.Run || at.APIKeyRejected || current.Held || current.Version != d.Version || !control.Root(tx, current).Coordinating) {
			return fmt.Errorf("the limited session changed before resume")
		}
		if current.State == "needs-human" || at.ID != a.Attempt || at.State == "ended" || resumed(at, a.ResetsAt, c.now()) {
			return nil
		}
		at.ResumedFor = a.ResetsAt
		at.ResumeAt = c.now()
		tx.PutAttempt(at)
		// The resume is on the task's timeline before a later one replaces it.
		control.DeriveTimeline(tx, current.ID)
		eligible = true
		return nil
	})
	if err != nil || !eligible {
		return err
	}
	return c.Resume(a.Session, func(text string) error { return c.typed(cfg, at, text) })
}

// resumed reports whether at was already told to continue: once per known
// reset, and once per ProbeEvery for an unknown one.
func resumed(at control.Attempt, reset int64, now time.Time) bool {
	if reset > 0 {
		return at.ResumedFor == reset
	}
	return at.ResumedFor == 0 && !at.ResumeAt.IsZero() && now.Sub(at.ResumeAt) < reconcile.ProbeEvery
}

func (c *Coordinator) now() time.Time {
	if c.Service.Now != nil {
		return c.Service.Now()
	}
	return time.Now().UTC()
}

// release closes a finished session's window and worktree on its host, and
// ends its attempt. An integrated task's keeps the worktree and branch, for
// its plan's delivery; so does a moved, stopped or waiting one's, whose
// attempt has ended already, after pushing its branch. A release with a Key tells the operator,
// once, and so does a done task's release whose host replied with a note,
// such as the repo's own worktree release failing, and a moved,
// stopped or waiting one's that left work origin lacks.
func (c *Coordinator) release(a reconcile.Action, cfg *hosts.Config) error {
	outcome := hostops.RunEnded
	switch {
	case a.Done:
		outcome = hostops.RunDone
	case a.Stopped, a.Keep:
		outcome = hostops.RunStopped
	case a.Moved:
		outcome = hostops.RunMoved
	}
	c.archiveBeforeRelease(a.Attempt, cfg.Hosts[a.Session.Host])
	reply, err := c.Client(cfg.Hosts[a.Session.Host]).Release(a.Session.Name, outcome, a.Head)
	if err != nil {
		if !a.Moved && !a.Stopped {
			c.releaseFailed(a.Attempt, err)
		}
		if a.Moved {
			err = errors.Join(err, c.keepUnpushed(a))
		}
		return err
	}
	c.releaseDone(a.Attempt)
	if a.Moved {
		pushing, err := c.movedLeft(a, reply)
		if err != nil || pushing {
			return err
		}
		return c.Service.MovedReleased(a.Attempt, reply.Head, reply.Unpushed)
	}
	if a.Key != "" {
		if err := c.notice(a.Item, a.Key, a.Parts); err != nil {
			return err
		}
	}
	if a.Done && reply.Note != "" && a.Attempt != "" {
		if err := c.notice(a.Item, "release-note/"+a.Attempt, control.NoticeOf(control.NoticeGeneric,
			fmt.Sprintf("Releasing %s on host %s left a note.", a.Session.Name, a.Session.Host), reply.Note, "")); err != nil {
			return err
		}
	}
	if a.Attempt == "" {
		return nil
	}
	return c.Service.SetAttempt(a.Attempt, "ended", "")
}

// keepUnpushed keeps the cause movedLeft raised for a's attempt when a later
// release of it fails: its push was not tried.
func (c *Coordinator) keepUnpushed(a reconcile.Action) error {
	plan := ""
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(a.Item)
		plan = item.Plan
		return nil
	}); err != nil {
		return err
	}
	return c.keepFound(plan, func(o control.Cause) bool { return o.Item == a.Item && o.Key == control.PushCause(a.Attempt) })
}

// movedLeft tells the operator, once per moved, stopped or waiting attempt, what
// releasing its window left that origin lacks. A move back onto the same
// host is told nothing: its resume opens on the kept worktree and branch.
// pushing is true while origin lacks a stopped or waiting attempt's commits: its release
// is not recorded, so each pass pushes again and no resume starts without them.
// A dropped task's is alike, as it may be reopened.
func (c *Coordinator) movedLeft(a reconcile.Action, reply hostops.Released) (pushing bool, err error) {
	if reply.Unpushed == "" {
		return false, nil
	}
	var at control.Attempt
	var item control.Item
	var on string
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		at, _ = tx.Attempt(a.Attempt)
		item, _ = tx.Item(a.Item)
		on = control.NoticeItem(tx, item)
		return nil
	}); err != nil {
		return false, err
	}
	if item.State == control.StateCancelled {
		key, next := "dropped-left/", "It stays in that worktree only."
		if !reply.OnlyUncommitted {
			key, next = "dropped-push/", "Engine pushes the branch again on each pass, until origin has those commits."
		}
		return !reply.OnlyUncommitted, c.notice(on, key+a.Attempt, control.NoticeOf(control.NoticeGeneric,
			fmt.Sprintf("%s is dropped, and its session %s on host %s was closed, keeping its worktree there.", a.Item, a.Session.Name, a.Session.Host),
			fmt.Sprintf("What origin lacks: %s. %s", reply.Unpushed, next), ""))
	}
	if at.Shelved() {
		lead, kind, move := a.Item+" waits on another task", "waiting", "engine task move "+a.Item
		if at.Reason == control.EndStopped {
			lead, kind, move = a.Item+" is stopped", "stopped", "Once it is resumed, "+move
		}
		key, next := kind+"-left/", "The task resumes only on that host, with that work"
		if !reply.OnlyUncommitted {
			key, next = kind+"-push/", "Engine pushes the branch again on each pass, and the task resumes only once origin has those commits: "+
				"clear what stops the push, or push the branch from its worktree"
		}
		p := control.NoticeOf(control.NoticeGeneric,
			fmt.Sprintf("%s, and its session %s on host %s was closed, keeping its worktree there.", lead, a.Session.Name, a.Session.Host),
			fmt.Sprintf("What origin lacks: %s. %s. %s starts it elsewhere without that work.", reply.Unpushed, next, move), "")
		if !reply.OnlyUncommitted {
			p.Notice = control.NoticeStuck
			return true, c.raise(item.Plan, control.Cause{Item: a.Item, Reason: control.StuckBlocked, Key: control.PushCause(a.Attempt), After: reconcile.ReleaseFailWait,
				Text: fmt.Sprintf("Origin still lacks work its session left on host %s, though engine pushes its branch on each pass, and it resumes only once origin has it: %s.",
					a.Session.Host, control.Summary(reply.Unpushed))}, p)
		}
		return false, c.notice(a.Item, key+a.Attempt, p)
	}
	if at.MoveHost == a.Session.Host {
		return false, nil
	}
	lead := fmt.Sprintf("The moved task's old session %s on host %s was released, keeping its worktree there.", a.Session.Name, a.Session.Host)
	if at.Recovery != "" {
		// Recovery's move waits for good (reconcile.View.MoveWait).
		return false, c.notice(a.Item, "moved-left/"+a.Attempt, control.NoticeOf(control.NoticeStuck, lead,
			fmt.Sprintf("What origin lacks: %s. Recovery moved the task, so it does not resume elsewhere without that work: "+
				"move it back to resume there, or move it on, which starts without it.", reply.Unpushed),
			fmt.Sprintf("engine task move %s --host %s", a.Item, a.Session.Host)))
	}
	return false, c.notice(a.Item, "moved-left/"+a.Attempt, control.NoticeOf(control.NoticeGeneric, lead,
		fmt.Sprintf("What origin lacks: %s. A resume on another host starts without it.", reply.Unpushed), ""))
}

// stop clears root's coordination intent. Completed and failed intent stays
// persisted; it cannot redispatch a task.
func (c *Coordinator) stop(root string) error {
	out, err := c.Service.Execute(control.Actor{Name: "coordinator", Role: "coordinator"}, control.Request{Op: "get", ID: root})
	if err != nil {
		return err
	}
	return write(c.Service.Store, func(tx *control.Tx) error {
		i, _ := tx.Item(root)
		if i.Version != out.Item.Version {
			return nil
		}
		i.Coordinating = false
		i.Version++
		tx.PutItem(i)
		return nil
	})
}

// nextAfterDeath says what follows item's death in at, short of the cap:
// legacy, its dispatch, or, when recovery handles that death in its place,
// that recovery chooses how what goes on in auto, or that legacy's
// dispatch waits for its advice in advise. A vanish after a stop is no
// death recovery sees, and a subject whose rounds are spent is left to
// legacy.
func (c *Coordinator) nextAfterDeath(item string, at control.Attempt, legacy, what string) string {
	if !at.Crashed && !at.Early && !at.Upgraded && !at.HostLost {
		return legacy
	}
	handled := false
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		// Of a planner's deaths, recovery sees only one before any task.
		it, _ := tx.Item(item)
		handled = (it.Kind != "plan" || at.Reason == control.EndEarlyDeath) && !c.hostTakes(tx, at.Host) && c.recovers(tx, reconcile.DeathKey(item, at))
		return nil
	}); err != nil || !handled {
		return legacy
	}
	if c.RecoveryPolicy().Class(recovery.Death).Mode == recovery.Advise {
		return legacy + ", after recovery's advice (engine recovery status)"
	}
	return "recovery chooses how " + what + " goes on (engine recovery status)"
}
