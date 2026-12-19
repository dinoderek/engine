package reconcile

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// EvidenceInput is what a diagnosis's evidence holds beyond the View and
// the incident: records and probe results the coordinator read for it.
type EvidenceInput struct {
	// Updates are the recent updates on the incident's items.
	Updates []control.Update
	// Probes are the results of the read-only probes engine ran.
	Probes []recovery.ProbeResult
	// Budget is the incident's class and subject's budget, nil when unread.
	Budget *control.RecoveryBudget
	// Windows are authoritative maintenance windows, beyond the usage
	// limit resets the View shows.
	Windows []recovery.Window
}

// Evidence is the bounded, redacted bundle a diagnosis of incident inc
// reads, under policy p: the incident, its targets, their items, sessions
// and hosts as this View shows them, in's records and results, and the
// actions, probes and windows a decision may use. Only records name
// targets: nothing a session or host printed adds one.
func (v View) Evidence(inc control.Incident, p recovery.Policy, in EvidenceInput) recovery.Bundle {
	class := recovery.Class(inc.Class)
	targets := v.recoveryTargets(inc)
	b := recovery.Bundle{
		Prompt: recovery.PromptVersion, Now: v.Now, Class: class, Mode: p.Class(class).Mode,
		Allowed: allowed(inc, p), Targets: targets, Probes: recovery.Probes(class),
		MaxWaitMinutes: p.Limit(recovery.MaxWaitMinutes), Incident: incidentEv(inc),
	}
	if in.Budget != nil {
		b.Budget = &recovery.BudgetEv{Rounds: in.Budget.Rounds, MaxDiagnoses: p.Limit(recovery.MaxDiagnoses),
			Interventions: in.Budget.Interventions, MaxInterventions: p.Limit(recovery.MaxInterventions)}
	}
	if class == recovery.Limit && v.LimitNeedsOperator(inc.Target) {
		b.Allowed = []recovery.Action{recovery.Escalate}
	}
	harness := ""
	if it, ok := v.recoveryItem(inc.Target); ok && inc.Target != "" {
		harness = it.Current.Harness
	}
	for _, t := range targets {
		switch t.Kind {
		case recovery.ItemTarget:
			it, _ := v.recoveryItem(t.ID)
			ev := itemEv(it)
			ev.Dispatch = v.dispatchEv(it)
			ev.Cleanup = v.cleanupEv(it)
			if ev.Death != nil {
				ev.Death.Near = v.nearDeaths(it)
			}
			b.Items = append(b.Items, ev)
			b.Sessions = appendSession(b.Sessions, it)
			if class == recovery.Limit {
				if reset := v.LimitReset(it.ID); !reset.IsZero() {
					b.Windows = append(b.Windows, recovery.Window{Ref: "reset:" + it.ID, Kind: "limit-reset", Until: reset})
				}
			} else {
				b.Windows = append(b.Windows, v.sessionReset(it)...)
			}
		case recovery.HostTarget:
			h, _ := v.Fleet.Host(t.ID)
			b.Hosts = append(b.Hosts, hostEv(h))
			b.Windows = append(b.Windows, v.hostResets(h, harness)...)
		}
	}
	for i, w := range in.Windows {
		w.Ref = cmp.Or(w.Ref, fmt.Sprintf("window:%d", i+1))
		b.Windows = append(b.Windows, w)
	}
	b.Updates = updatesEv(in.Updates)
	for _, r := range in.Probes {
		r.Ref = recovery.ProbeRef(r.Name, r.Target)
		b.Results = append(b.Results, r)
	}
	return b.Bounded()
}

// allowed are the actions a decision on inc may take under policy p: the
// class's, less each it takes once per incident that inc has recorded
// other than as a proposal, so a second is rejected as not permitted.
func allowed(inc control.Incident, p recovery.Policy) []recovery.Action {
	class := recovery.Class(inc.Class)
	return slices.DeleteFunc(slices.Clone(p.Class(class).Actions), func(a recovery.Action) bool {
		return recovery.OncePerIncident(class, a) && slices.ContainsFunc(inc.Actions, func(r control.RecoveryAction) bool {
			return r.Action == string(a) && r.Status != control.ActionProposed
		})
	})
}

// recoveryTargets are what a decision on inc may act on, from the records
// alone: its target item, when this View holds it; its host, or else its
// target's current attempt's, when hosts.toml lists it; and, for a host
// incident, every item of this View whose current attempt runs there, or,
// for a host-wide loss, only those it left waiting on recovery.
func (v View) recoveryTargets(inc control.Incident) []recovery.Target {
	var out []recovery.Target
	add := func(kind recovery.TargetKind, id string) {
		if t := recovery.NewTarget(kind, id); id != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	host := inc.Host
	if it, ok := v.recoveryItem(inc.Target); ok && inc.Target != "" {
		add(recovery.ItemTarget, it.ID)
		host = cmp.Or(host, it.Current.Host)
	}
	if _, ok := v.Fleet.Host(host); ok {
		add(recovery.HostTarget, host)
	}
	if inc.Target == "" && inc.Host != "" {
		for _, it := range v.items() {
			if lostIn(inc, it) || inc.Cause != CauseHostLoss && it.Current.ID != "" && it.Current.Host == inc.Host && it.Current.Ended.IsZero() {
				add(recovery.ItemTarget, it.ID)
			}
		}
	}
	return out
}

// lostIn reports whether it is an item host-wide loss inc holds: lost in
// that loss and waiting on recovery.
func lostIn(inc control.Incident, it Item) bool {
	return inc.Class == string(recovery.Death) && inc.Cause == CauseHostLoss && inLoss(inc, it.Current) && it.Revival.Action == ""
}

// items are the root and its tasks.
func (v View) items() []Item { return append([]Item{v.Root}, v.Tasks...) }

// recoveryItem is the View's item with id.
func (v View) recoveryItem(id string) (Item, bool) {
	all := v.items()
	i := slices.IndexFunc(all, func(t Item) bool { return t.ID == id })
	if i < 0 {
		return Item{}, false
	}
	return all[i], true
}

func incidentEv(inc control.Incident) recovery.IncidentEv {
	ev := recovery.IncidentEv{Ref: "incident:" + inc.ID, ID: inc.ID, Cause: inc.Cause, Target: inc.Target, Host: inc.Host,
		Generation: inc.Generation, Attempt: inc.Attempt, Run: inc.Run, Parent: inc.Parent, State: inc.State,
		Opened: inc.Opened, Seen: inc.Seen, Observations: inc.Observations, Summary: inc.Evidence.Summary,
		Refs: slices.Clone(inc.Evidence.Refs)}
	for _, r := range inc.Rounds {
		if r.Outcome != "" {
			ev.Rounds = append(ev.Rounds, r.Outcome)
		}
	}
	for _, a := range inc.Actions {
		ev.Actions = append(ev.Actions, recovery.ActionEv{Action: a.Action, Target: a.Target, Status: a.Status,
			At: a.Recorded, Result: a.Result})
	}
	return ev
}

func itemEv(it Item) recovery.ItemEv {
	at := it.Current
	ev := recovery.ItemEv{Ref: "item:" + it.ID, ID: it.ID, Kind: it.Kind, Title: it.Title, State: it.State,
		Version: it.Version, PR: it.PR, Attempt: at.ID, Run: at.RunID, Host: at.Host, Harness: at.Harness,
		AtState: at.State, Started: at.Started, Ended: at.Ended, EndedFor: at.Reason, Question: it.Question,
		Stopped: it.Stopped, Claimed: it.Claimed, Blocked: slices.Clone(it.Blocked), Untrusted: at.Tail}
	if it.Merge != nil && it.Merge.Merge != nil {
		ev.MergeHead = it.Merge.Merge.Head
	}
	ev.Merge = mergeEv(it)
	ev.Death = deathEv(it)
	return ev
}

// deathEv is how the item's current attempt died, or nil when it did not.
func deathEv(it Item) *recovery.DeathEv {
	at := it.Current
	if at.State != "ended" || !Died(at) {
		return nil
	}
	ev := &recovery.DeathEv{Early: at.Early, Crashes: it.Crashes, CrashCap: control.DeathCap, OOM: at.OOM,
		HostLost: at.HostLost, Upgraded: at.Upgraded}
	if at.MemoryPeak > 0 {
		ev.MemoryPeak = control.MemorySize(at.MemoryPeak)
	}
	return ev
}

// mergeEv is the item's merge request in the queue and the finalisation
// turn it holds, or nil when it has neither.
func mergeEv(it Item) *recovery.MergeEv {
	if it.Queue == nil && it.FinalTurn == nil {
		return nil
	}
	ev := &recovery.MergeEv{}
	if e := it.Queue; e != nil {
		ev.Request, ev.PR, ev.ReviewedHead, ev.Phase, ev.Overdue = e.Request, e.PR, e.Head, e.Phase, e.Overdue
		ev.HeadSince, ev.LastCall, ev.MergeableUnknown, ev.HostUnreachable = e.HeadAt, e.CheckedAt, e.WaitSince, e.FailSince
		ev.GhFailures, ev.RefreshTurn, ev.RefreshGrants, ev.Untrusted = e.Failures, e.TurnAt, e.Extensions, e.Reason
	}
	if h := it.FinalTurn; h != nil {
		ev.TurnDeadline, ev.TurnGrants = h.Deadline, h.Extensions
	}
	return ev
}

// appendSession adds the item's session, when the hosts show one.
func appendSession(out []recovery.SessionEv, it Item) []recovery.SessionEv {
	s := it.Session
	if s == nil {
		return out
	}
	ev := recovery.SessionEv{Ref: "session:" + it.ID, Item: it.ID, Host: s.Host, Harness: s.Harness, Unknown: s.Unknown,
		Live: s.Live, Working: s.Working, Waiting: s.Waiting, Dialog: s.Dialog, Background: s.Background,
		Limited: s.Limited, DiedAtLimit: s.DiedAtLimit, OOM: s.OOM != nil, SignedOut: s.SignedOut,
		Spawned: s.Spawned, LastActivity: s.LastActivity, WaitingSince: s.WaitingSince, IdleSince: s.IdleSince,
		ResetsAt:  epoch(s.ResetsAt),
		Untrusted: recovery.SessionText{Screen: s.Screen, PaneTail: s.PaneTail}}
	if d := s.Denial; d != nil {
		ev.Untrusted.Denial = fmt.Sprintf("%s %s: %s", d.Decision, d.Tool, d.Reason)
	}
	return append(out, ev)
}

func hostEv(h HostLoad) recovery.HostEv {
	ev := recovery.HostEv{Ref: "host:" + h.Name, Name: h.Name, Reachable: h.Unreachable == "", Paused: h.Paused,
		FreeSlots: h.FreeSlots, Harnesses: slices.Clone(h.Harnesses), Live: len(h.Live), PausedBy: h.Record.PausedBy(),
		UnreachableSince: h.Record.UnreachableSince, LostAt: h.Record.LostAt, Deaths: len(h.Record.Deaths),
		Untrusted: cmp.Or(h.Unreachable, h.Unready())}
	if h.Status.MemoryAvailable > 0 {
		ev.MemoryAvailable = control.MemorySize(h.Status.MemoryAvailable)
	}
	return ev
}

// sessionReset is the item's session's usage limit reset, when it is ahead.
func (v View) sessionReset(it Item) []recovery.Window {
	s := it.Session
	if s == nil || !epoch(s.ResetsAt).After(v.Now) {
		return nil
	}
	return []recovery.Window{{Ref: "reset:" + it.ID, Kind: "limit-reset", Until: epoch(s.ResetsAt),
		About: s.Host + "/" + s.Harness}}
}

// hostResets are the resets ahead of the usage limits on the host of
// harness, or of every harness when it is empty.
func (v View) hostResets(h HostLoad, harness string) []recovery.Window {
	var out []recovery.Window
	for _, l := range v.Fleet.Limits {
		if l.Host == h.Name && (harness == "" || l.Harness == harness) && epoch(l.ResetsAt).After(v.Now) {
			out = append(out, recovery.Window{Ref: "reset:" + l.Host + ":" + l.Harness, Kind: "limit-reset",
				Until: epoch(l.ResetsAt), About: l.Host + "/" + l.Harness})
		}
	}
	return out
}

// updatesEv are the updates, oldest first, their bodies untrusted.
func updatesEv(updates []control.Update) []recovery.UpdateEv {
	sorted := slices.Clone(updates)
	slices.SortFunc(sorted, func(a, b control.Update) int { return a.ID - b.ID })
	out := make([]recovery.UpdateEv, 0, len(sorted))
	for _, u := range sorted {
		out = append(out, recovery.UpdateEv{Ref: fmt.Sprintf("update:%d", u.ID), ID: u.ID, Item: u.Item, Kind: u.Kind,
			Author: u.Author, At: u.At, Untrusted: u.Body})
	}
	return out
}

// epoch is a time in epoch seconds, zero for 0.
func epoch(s int64) time.Time {
	if s == 0 {
		return time.Time{}
	}
	return time.Unix(s, 0).UTC()
}
