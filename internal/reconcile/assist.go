package reconcile

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// What the session loop does next for a helper that a host was asked for
// (DecideAssist).
const (
	// AssistWait: nothing is known, or nothing can be done yet.
	AssistWait = "wait"
	// AssistAsk asks the host again for the window it never confirmed.
	AssistAsk = "ask"
	// AssistGiveUp leaves the host, which did not open it, for another.
	AssistGiveUp = "give-up"
	// AssistSee records what its live window shows.
	AssistSee = "see"
	// AssistKeep is AssistSee, and says that it is kept for the work it holds.
	AssistKeep = "keep"
	// AssistAbandon closes it for being idle, unless it is used before that.
	AssistAbandon = "abandon"
	// AssistEnd closes it.
	AssistEnd = "end"
)

// AssistStep is the decision, with the reason a person reads.
type AssistStep struct{ Do, Why string }

// DecideAssist says what to do at now for h, whose host answered report, or
// did not, as unread says; resting is whether its live window does nothing.
//
// engine opens a helper once and never resumes it: a window that ended ends
// the helper.
func DecideAssist(h control.Assist, report hostops.SessionReport, unread string, resting bool, now time.Time) AssistStep {
	known := report.Known && report.Attempt == h.Session()
	alive := known && report.Alive
	ending := !h.Closing.IsZero() || !h.Resolved.IsZero() && h.Opened.IsZero()
	switch {
	case unread != "":
		return AssistStep{AssistWait, unread}
	case ending && !known && h.Pending && now.Sub(h.Asked) < control.AssistSettle:
		return AssistStep{AssistWait, "its host may still be opening it, and is asked to close it then"}
	case ending && alive && h.Closing.IsZero():
		// It opened as its problem ended: the conversation is the operator's.
		return AssistStep{Do: AssistSee}
	case ending:
		return AssistStep{AssistEnd, "the problem ended or changed before it opened"}
	case h.Pending && !alive && now.Sub(h.Placed) < control.AssistTry:
		return AssistStep{Do: AssistAsk}
	case h.Pending && !alive && now.Sub(h.Asked) < control.AssistSettle:
		return AssistStep{AssistWait, cmp.Or(h.Waiting, "its host did not open it, and may still")}
	case h.Pending && !alive:
		return AssistStep{Do: AssistGiveUp}
	case !known:
		return AssistStep{AssistEnd, "its host does not know it any more"}
	case !alive:
		return AssistStep{AssistEnd, "its window ended"}
	case resting && abandoned(h, report, now):
		if holds := cmp.Or(report.Changes, report.WorktreeError); holds != "" {
			return AssistStep{AssistKeep, holds}
		}
		return AssistStep{AssistAbandon, fmt.Sprintf("it was idle for %d hours", int(control.AssistIdleLimit.Hours()))}
	}
	return AssistStep{Do: AssistSee}
}

// abandoned reports whether h was idle for its limit. report may show a turn
// that began and ended since h was last seen, so it counts too.
func abandoned(h control.Assist, report hostops.SessionReport, now time.Time) bool {
	return !h.Idle.IsZero() && now.Sub(h.Idle) >= control.AssistIdleLimit && now.Sub(time.Unix(report.LastActivity, 0)) >= control.AssistIdleLimit
}

// AssistPlacement is where a helper opens; or why it waits; or, with Failed,
// why no host can take it as they are.
type AssistPlacement struct {
	Host, Harness string
	Why           string
	Failed        bool
}

// PlaceAssist picks h's host: the one its problem is about when that can take
// it, else the one with the most free slots, and last the one that just
// refused it. harnessOf is what a host would run it on, or "" for nothing that
// can.
//
// It takes no slot from work that runs, and starts no probe of an account at
// its usage limit.
func (f Fleet) PlaceAssist(h control.Assist, harnessOf func(host string) string) AssistPlacement {
	hosts := slices.Clone(f.Hosts)
	slices.SortStableFunc(hosts, func(a, b HostLoad) int {
		rank := func(l HostLoad) int {
			switch l.Name {
			case h.Avoid:
				return 2
			case h.Affected:
				return 0
			}
			return 1
		}
		return cmp.Or(rank(a)-rank(b), cmp.Compare(b.FreeSlots, a.FreeSlots), cmp.Compare(a.Name, b.Name))
	})
	running := f.Running()
	var lacks, waits []string
	for _, l := range hosts {
		harness := harnessOf(l.Name)
		if i := slices.IndexFunc(h.Skipped, func(s control.AssistSkip) bool { return s.Host == l.Name }); i >= 0 {
			lacks = append(lacks, l.Name+": "+h.Skipped[i].Why)
			continue
		}
		lack, wait := f.assistVerdict(l, harness, running)
		switch {
		case lack != "":
			lacks = append(lacks, lack)
		case wait != "":
			waits = append(waits, wait)
		default:
			return AssistPlacement{Host: l.Name, Harness: harness}
		}
	}
	if len(waits) == 0 {
		return AssistPlacement{Why: cmp.Or(strings.Join(lacks, "; "), "hosts.toml has no host"), Failed: true}
	}
	return AssistPlacement{Why: strings.Join(append(waits, lacks...), "; ")}
}

// assistVerdict is what l lacks for a helper on harness, or what it waits for.
func (f Fleet) assistVerdict(l HostLoad, harness string, running map[string]int) (lack, wait string) {
	if harness == "" {
		return l.Name + " has no harness whose sessions can be opened from its apps", ""
	}
	v := f.verdict(Want{}, l, harness, nil)
	_, probe, _ := f.gate(l.Name, harness)
	switch {
	case v.lack != "" || v.wait != "":
		return v.lack, v.wait
	case l.Unreachable != "":
		return "", "cannot read " + l.Name + ": " + l.Unreachable
	case probe || l.limited(harness):
		return "", fmt.Sprintf("%s on %s is at a usage limit", harness, l.Name)
	case l.FreeSlots < 1:
		return "", l.Name + " has no free slot"
	case f.Caps[harness] > 0 && running[harness] >= f.Caps[harness]:
		return "", fmt.Sprintf("%s is at its cap of %d sessions", harness, f.Caps[harness])
	}
	return "", ""
}
