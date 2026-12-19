package recovery

import "slices"

// ProbeName names one of the fixed, read-only probes engine runs for a
// diagnosis. The diagnostician runs nothing: a probe action asks engine
// to run one.
type ProbeName string

// The probes.
const (
	// PRChecks reads a task's PR checks and mergeability.
	PRChecks ProbeName = "pr-checks"
	// HostStatus reads a host's status: its windows, slots and tmux.
	HostStatus ProbeName = "host-status"
	// RunRecord reads an item's run record on its host: its window, exit,
	// memory and limit markers.
	RunRecord ProbeName = "run-record"
	// Readiness reruns a host's readiness probe.
	Readiness ProbeName = "readiness"
	// ServiceStatus reads the control server's service status through an
	// independent channel.
	ServiceStatus ProbeName = "service-status"
)

// probeKinds is the kind of target each probe reads.
var probeKinds = map[ProbeName]TargetKind{
	PRChecks:      ItemTarget,
	HostStatus:    HostTarget,
	RunRecord:     ItemTarget,
	Readiness:     HostTarget,
	ServiceStatus: HostTarget,
}

// classProbes are the probes each class's bundle lists.
var classProbes = map[Class][]ProbeName{
	Merge:    {PRChecks, HostStatus},
	Session:  {RunRecord, HostStatus},
	Death:    {RunRecord, HostStatus},
	Dispatch: {Readiness, HostStatus, RunRecord},
	Limit:    {HostStatus, RunRecord},
	Host:     {HostStatus, Readiness},
	Cleanup:  {RunRecord, HostStatus},
	Server:   {ServiceStatus},
}

// Probes are the probes class c's bundle lists.
func Probes(c Class) []ProbeName { return slices.Clone(classProbes[c]) }

// ProbeKind is the kind of target probe p reads, or "" for no probe.
func ProbeKind(p ProbeName) TargetKind { return probeKinds[p] }

// actionKinds are the target kinds an action may act on; an action not
// listed acts on either. A resume of a host resumes every item its
// incident holds there, as after a host-wide loss.
var actionKinds = map[Action]TargetKind{
	Wake:         ItemTarget,
	Rework:       ItemTarget,
	Restart:      ItemTarget,
	Move:         ItemTarget,
	Hold:         ItemTarget,
	Reassign:     ItemTarget,
	Reconcile:    ItemTarget,
	RetryCleanup: ItemTarget,
	Preserve:     ItemTarget,
	Pause:        HostTarget,
	Evacuate:     HostTarget,
	Unpause:      HostTarget,
	StartService: HostTarget,
}

// ActsOn reports whether action a may act on a target of kind k.
func ActsOn(a Action, k TargetKind) bool {
	want, ok := actionKinds[a]
	return !ok || want == k
}
