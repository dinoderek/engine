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

// Fleet is every host in hosts.toml as placement sees it this pass.
type Fleet struct {
	// Probes reserved in the final placement turn, for capacity reporting.
	reservedProbes map[pair]bool
	// Parked records the attempts whose idle executors gave up their
	// capacity to wait on engine. True defers a wake, false reserves
	// a slot for delivery. Neither may be reaped during this pass.
	Parked map[string]bool
	// Waits are what idle executors wait on of engine's, by attempt, whether
	// or not they gave up their capacity. One with a reserved wake has only
	// the message it is woken for: it waits no more.
	Waits map[string]control.EngineWait
	// Local is this host's name: the planner starts here.
	Local          string
	DefaultHarness string
	HarnessRatio   map[string]int
	// PlannerRatio applies an operator-set balance to unpinned planners too.
	PlannerRatio bool
	// QuotaThresholds is the percent of each usage window, by window name,
	// at which a harness is near full and goes after those with room.
	QuotaThresholds map[string]int
	// Caps is each harness's max_sessions, across all hosts.
	Caps map[string]int
	// Heavy are the capabilities that make a task heavy.
	Heavy []string
	// Hosts are sorted by name.
	Hosts []HostLoad
	// CheckKeyHost validates a keyed selection against the fleet declaration.
	CheckKeyHost func(name, harness, host string) error
	// Now is the pass's time, and Limits the host × harness pairs at a
	// usage limit then: placement starts no task on one until its reset, or
	// its next probe (gate).
	Now    time.Time
	Limits []control.HarnessLimit
}

// HostLoad is one host: what it runs, and how full it is now.
type HostLoad struct {
	Name         string
	Harnesses    []string
	Capabilities []string
	FreeSlots    int
	// Paused is the host's pause, the operator's or recovery's (Record
	// says whose): the host starts nothing new, though its running
	// sessions carry on.
	Paused bool
	// PauseSubscriptionsOnly restricts an automatic subscription evacuation
	// to unkeyed launches, including the planner.
	PauseSubscriptionsOnly bool
	// FreeHeavySlots is how many heavy sessions the host can start now.
	FreeHeavySlots int
	// Heavy is how many of the host's heavy slots hold a session.
	Heavy int
	// Sessions counts the live sessions of each harness on the host.
	Sessions map[string]int
	// Live names the host's live windows.
	Live []string
	// Unreachable says why the host's status could not be read. Such a host
	// takes no task, and its sessions are unknown.
	Unreachable string
	// Status is the host's reply, which the session check reads.
	Status hostops.Status
	// Ready is the host's readiness for each repo, by repo ID; nil when the
	// coordinator does not probe, and every repo may then be placed.
	Ready map[string]Readiness
	// Record is what the control server saved of the host: whose pause it
	// is, its unreachable stretch, its latest host-wide loss and its recent
	// session deaths, which the host class reads.
	Record control.HostRecord
}

// Readiness is what a host's readiness probe for one repo says.
type Readiness struct {
	// Known is false until a probe answers: the host then takes no task of
	// the repo, and that is no reason to tell the operator.
	Known bool
	// Unready says why the host takes no task of the repo: a failed check,
	// or a probe that could not run.
	Unready string
	// Gen is the host's readiness generation the probe was asked under.
	Gen int
}

// readiness is the host's readiness for repo. An answer asked under an
// earlier generation, before an upgrade's hold was set or lifted, is no
// answer: the host waits for a probe of its upgraded setup.
func (h HostLoad) readiness(repo string) Readiness {
	if h.Ready == nil {
		return Readiness{Known: true}
	}
	if r := h.Ready[repo]; r.Gen == h.Record.ReadyGen {
		return r
	}
	return Readiness{}
}

// Load is a host's load from its status: its free slots, heavy and all, and
// its live sessions by the harness their newest run names.
func Load(name string, harnesses, capabilities []string, st hostops.Status, err error) HostLoad {
	l := HostLoad{Name: name, Harnesses: harnesses, Capabilities: capabilities, Sessions: map[string]int{}}
	if err != nil {
		l.Unreachable = err.Error()
		return l
	}
	l.FreeSlots, l.FreeHeavySlots, l.Status = st.FreeSlots, st.FreeHeavySlots, st
	harness, heavy := map[string]string{}, map[string]bool{}
	for _, r := range st.Runs {
		harness[r.Name], heavy[r.Name] = r.Record.Harness, r.Record.Heavy
	}
	for _, w := range st.Windows {
		if !w.Alive {
			continue
		}
		l.Live = append(l.Live, w.Name)
		if hn := harness[w.Name]; hn != "" {
			l.Sessions[hn]++
		}
		if heavy[w.Name] {
			l.Heavy++
		}
	}
	return l
}

func (h HostLoad) has(capability string) bool { return slices.Contains(h.Capabilities, capability) }

// SignedOut reports whether the host's own check says harness is signed out
// there. A session started with it would stop at its first prompt.
func (h HostLoad) SignedOut(harness string) bool {
	return h.Unreachable == "" && slices.Contains(h.Status.SignedOut, harness)
}

// Unlaunchable is why harness's pinned binary cannot be launched on the
// host, as its status reports, or empty when it can. A host that cannot be
// read reports nothing.
func (h HostLoad) Unlaunchable(harness string) string {
	if h.Unreachable != "" {
		return ""
	}
	return h.Status.Unlaunchable[harness]
}

// unlaunchableText says a harness cannot be launched on a host, and where
// the fix is.
func unlaunchableText(host, harness, why string) string {
	return fmt.Sprintf("%s cannot launch %s: %s (fix it, then `engine setup --host %s` checks it)", host, harness, why, host)
}

// Unready is why the host takes no new session while its tmux server's
// working directory is gone, and empty when it does.
func (h HostLoad) Unready() string {
	if h.Unreachable != "" || h.Status.TmuxCwdGone == nil {
		return ""
	}
	return h.Status.TmuxCwdGone.Reason
}

// signedOutIs says a harness is signed out on a host.
func signedOutIs(host, harness string) string {
	return fmt.Sprintf("%s is signed out on %s", harness, host)
}

// signedOutText says a harness is signed out on a host, and where the fix is.
func signedOutText(host, harness string) string {
	return signedOutIs(host, harness) + fmt.Sprintf(" (`%s` names the sign-in)", setupCommand(host))
}

// setupCommand is the command that names a host's sign-in fixes.
func setupCommand(host string) string { return "engine setup --host " + host }

// launchPaused reports whether a pause or a hold keeps a launch on key off the
// host.
func (h HostLoad) launchPaused(key string) bool {
	return h.held() || h.Paused && (key == "" || !h.PauseSubscriptionsOnly)
}

// free is how many slots the host has free now, and how many of them a heavy
// task may take. An unreadable host has no known slots.
func (h HostLoad) free() slots {
	if h.Unreachable != "" {
		return slots{}
	}
	all := max(0, h.FreeSlots)
	return slots{all: all, heavy: min(all, max(0, h.FreeHeavySlots))}
}

// slots are a host's free slots as placement hands them out.
type slots struct{ all, heavy int }

// take is the slots left once a task starts.
func (s slots) take(heavy bool) slots {
	s.all--
	if heavy {
		s.heavy--
	}
	s.heavy = min(s.heavy, s.all)
	return s
}

// left is how many tasks like this one the host can still start.
func (s slots) left(heavy bool) int {
	if heavy {
		return s.heavy
	}
	return s.all
}

// Host finds a host by name.
func (f Fleet) Host(name string) (HostLoad, bool) {
	i := slices.IndexFunc(f.Hosts, func(h HostLoad) bool { return h.Name == name })
	if i < 0 {
		return HostLoad{}, false
	}
	return f.Hosts[i], true
}

// LocalFree is how many slots this host has free.
func (f Fleet) LocalFree() int {
	for _, h := range f.Hosts {
		if h.Name == f.Local && !h.launchPaused("") {
			return h.free().all
		}
	}
	return 0
}

// LiveAnywhere reports whether a host that answered has a live window
// named name.
func (f Fleet) LiveAnywhere(name string) bool {
	return slices.ContainsFunc(f.Hosts, func(h HostLoad) bool { return slices.Contains(h.Live, name) })
}

// Running counts the live sessions of each harness on the hosts that
// answered.
func (f Fleet) Running() map[string]int {
	out := map[string]int{}
	for _, h := range f.Hosts {
		for harness, n := range h.Sessions {
			out[harness] += n
		}
	}
	return out
}

// Want is an item placement is asked to start.
type Want struct {
	ID string
	// Repo is the item's repo ID, which readiness is probed for.
	Repo     string
	Requires []string
	// Harness is the item's pinned harness, or "" to follow the ratio, and
	// Pin the rule that pinned it: control.RuleMove for a move's harness,
	// else the card's (control.RuleCard).
	Harness    string
	APIKeyName string
	Pin        string
	// Host, when set, is the only host the item may start on; Avoid is a
	// host it may not. A move sets them.
	Host, Avoid string
	// Memory prefers the host with the most memory available, as a move
	// after an OOM kill does.
	Memory bool
	// LimitMove requires a healthy destination through redispatch.
	LimitMove bool
	// Refused are the item's attempts that ended control.EndRefused for its
	// host's own setup, not the operator's stop or move (control.Attempt.Ending):
	// placement avoids each one's host and harness for control.RefusedHold
	// after it ended.
	Refused []control.Attempt
	// Invalid, when set, is why the item's harness cannot be read: it waits.
	Invalid error
}

// Placement is where one wanted item starts, or why it waits.
type Placement struct {
	ID      string
	Host    string
	Harness string
	// Rule is the placement rule that picked the harness (control.DispatchRules).
	Rule string
	// Wait says why the item cannot start now; it is empty when it starts.
	Wait string
	// Notify is true when no host could take the item even with every slot
	// free.
	Notify bool
	// Refusing, on a wait, are the host × harness pairs that keep the item
	// from starting by refusing its launch: each would otherwise take it now,
	// with a free slot and the harness under its cap. A wait for slots, a
	// capability or anything else has none.
	Refusing []Refusing
	// Refused are those pairs whatever their slots and caps: with Notify, they
	// keep the item from starting however many slots come free.
	Refused []Refusing
}

// Place walks the wanted items in start order and gives each the eligible
// host with the most free slots, then the fewest capabilities, then the
// lowest name. A heavy item counts only a host's free heavy slots. An item
// no host can take now waits, with the reason.
func (f Fleet) Place(wants []Want) []Placement {
	free := map[string]slots{}
	for _, h := range f.Hosts {
		free[h.Name] = h.free()
	}
	running := f.Running()
	probed := map[pair]bool{}
	var out []Placement
	for _, w := range wants {
		p := f.choose(w, free, running, probed)
		p.ID = w.ID
		if p.Wait != "" && w.APIKeyName != "" {
			p.Wait = fmt.Sprintf("waiting for api key %q: %s", w.APIKeyName, p.Wait)
		}
		out = append(out, p)
		if p.Wait != "" {
			continue
		}
		free[p.Host] = free[p.Host].take(f.heavy(w))
		if _, one, _ := f.gate(p.Host, p.Harness); one && w.APIKeyName == "" {
			probed[pair{p.Host, p.Harness}] = true
		}
		running[p.Harness]++
	}
	return out
}

// fits returns the hosts that could take the item with this harness if they
// had a free slot. When none could, why says what each host lacks, and
// probing is true when a host only waits: for its readiness probe, or for
// its usage limit to pass. A host this pass already probes a limit on takes
// no second task with it. refusing are the hosts that would take it but for
// a refused or unlaunchable launch of the harness there.
func (f Fleet) fits(w Want, harness string, probed map[pair]bool) (fits []HostLoad, why string, probing bool, refusing []Refusing) {
	if _, ok := f.Caps[harness]; !ok {
		return nil, fmt.Sprintf("hosts.toml defines no harness %q (a misspelt tier? tiers are deep, standard and light)", harness), false, nil
	}
	var lacks, waits []string
	for _, h := range f.Hosts {
		v := f.hostVerdict(w, h, harness, probed)
		switch {
		case v.skip:
		case v.lack != "":
			lacks = append(lacks, v.lack)
		case v.wait != "":
			waits = append(waits, v.wait)
		default:
			fits = append(fits, h)
		}
		if v.refusing != nil {
			refusing = append(refusing, *v.refusing)
		}
	}
	if len(fits) > 0 {
		return fits, "", false, refusing
	}
	if len(lacks) == 0 && len(waits) == 0 {
		lacks = []string{"hosts.toml has no host"}
		if w.Host != "" {
			lacks = []string{"hosts.toml has no host " + w.Host + ", which the task must resume on"}
		}
	}
	return nil, strings.Join(append(waits, lacks...), "; "), len(waits) > 0, refusing
}

// Refusing is a host × harness whose launch keeps an item from starting,
// though the host would otherwise take it: the host refused the launch for
// its own setup less than control.RefusedHold ago, or its status says the
// harness's binary cannot launch. Reason is the refusal's or the status's,
// and Since the refusal's first, zero for the status's.
type Refusing struct {
	Host, Harness, Reason string
	Since                 time.Time
}

// verdict is what one host says to an item with one harness: skip when the
// item may not go there at all, else what it lacks or waits for, none when
// it fits. refusing is set when a refused or unlaunchable launch is all
// that keeps the host from taking it, its slots aside.
type verdict struct {
	skip       bool
	lack, wait string
	// limited is set when wait is for a usage limit to pass.
	limited  bool
	refusing *Refusing
}

// verdict is what host h says to item w with harness.
func (f Fleet) verdict(w Want, h HostLoad, harness string, probed map[pair]bool) verdict {
	missing := slices.DeleteFunc(slices.Clone(w.Requires), h.has)
	ready := h.readiness(w.Repo)
	signedOut := w.APIKeyName == "" && h.SignedOut(harness)
	limit := f.placementLimit(w, h, harness, probed)
	otherwise := len(missing) == 0 && ready.Known && ready.Unready == "" && h.Unready() == "" && !signedOut && limit == ""
	refusing := func(reason string, since time.Time) *Refusing {
		if !otherwise {
			return nil
		}
		return &Refusing{Host: h.Name, Harness: harness, Reason: reason, Since: since}
	}
	at, refused := f.refused(w, h.Name, harness)
	switch {
	case w.Host != "" && h.Name != w.Host:
		return verdict{skip: true}
	case h.Name == w.Avoid:
		return verdict{lack: "the task was moved off " + h.Name}
	case h.held():
		return verdict{wait: h.Name + " is " + h.heldText()}
	case h.launchPaused(w.APIKeyName):
		return verdict{wait: h.Name + " is paused"}
	case !slices.Contains(h.Harnesses, harness):
		return verdict{lack: fmt.Sprintf("%s does not run %s", h.Name, harness)}
	case refused:
		return verdict{wait: fmt.Sprintf("%s refused to launch %s (%s); it is tried again after %s", h.Name, harness, at.Refusal,
			at.Ended.Add(control.RefusedHold).UTC().Format(time.RFC3339)), refusing: refusing(at.Refusal, at.RefusedSince)}
	case h.Unready() != "":
		return verdict{lack: h.Name + " is unready: " + h.Unready()}
	case h.Unlaunchable(harness) != "":
		return verdict{lack: unlaunchableText(h.Name, harness, h.Unlaunchable(harness)), refusing: refusing(h.Unlaunchable(harness), time.Time{})}
	case signedOut:
		return verdict{lack: signedOutText(h.Name, harness)}
	case len(missing) > 0:
		return verdict{lack: fmt.Sprintf("%s lacks %s", h.Name, strings.Join(missing, ", "))}
	case ready.Unready != "":
		return verdict{lack: h.Name + " is unready for this repo: " + ready.Unready}
	case !ready.Known:
		return verdict{wait: h.Name + " waits for its readiness probe"}
	}
	return verdict{wait: limit, limited: limit != ""}
}

// refused is the item's launch on host and harness that the host refused
// for its own setup less than control.RefusedHold ago, if any: the item
// avoids the pair until then, though status may still say it cannot launch.
func (f Fleet) refused(w Want, host, harness string) (control.Attempt, bool) {
	for _, at := range w.Refused {
		if at.Host == host && at.Harness == harness && at.APIKeyName == w.APIKeyName && f.Now.Before(at.Ended.Add(control.RefusedHold)) {
			return at, true
		}
	}
	return control.Attempt{}, false
}

// heavy reports whether the item requires a heavy capability.
func (f Fleet) heavy(w Want) bool {
	return slices.ContainsFunc(w.Requires, func(r string) bool { return slices.Contains(f.Heavy, r) })
}

// pick is the host with the most free slots an item like this one may take,
// then the fewest capabilities, then the lowest name, among those with one;
// with memory set, the one with the most memory available comes first,
// unknown counting as none.
func pick(fits []HostLoad, free map[string]slots, heavy, memory bool) (HostLoad, bool) {
	open := slices.DeleteFunc(slices.Clone(fits), func(h HostLoad) bool { return free[h.Name].left(heavy) < 1 })
	if len(open) == 0 {
		return HostLoad{}, false
	}
	return slices.MinFunc(open, func(a, b HostLoad) int {
		byMemory := 0
		if memory {
			byMemory = cmp.Compare(b.Status.MemoryAvailable, a.Status.MemoryAvailable)
		}
		return cmp.Or(byMemory,
			cmp.Compare(free[b.Name].left(heavy), free[a.Name].left(heavy)),
			cmp.Compare(len(a.Capabilities), len(b.Capabilities)),
			cmp.Compare(a.Name, b.Name))
	}), true
}

func slotKind(heavy bool) string {
	if heavy {
		return "heavy slot"
	}
	return "slot"
}

// slotList says, for each host that could take an item, why it has no slot.
func slotList(fits []HostLoad, free map[string]slots, heavy bool) string {
	var parts []string
	for _, h := range fits {
		if h.Unreachable != "" {
			parts = append(parts, h.Name+" (unreachable: "+h.Unreachable+")")
			continue
		}
		parts = append(parts, fmt.Sprintf("%s (%d free)", h.Name, free[h.Name].left(heavy)))
	}
	return strings.Join(parts, ", ")
}
