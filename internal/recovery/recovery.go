// Package recovery holds the recovery policy's vocabulary and its pure
// logic: the incident classes, modes and actions, the bounds a policy may
// set, and the effective policy computed from what a host config states,
// with a revision that names it. It also holds a diagnosis's contract: the
// evidence bundle, its redaction and bounds, the named probes, the
// versioned prompt and answer schema, and the checks an answer must pass.
// It imports no first-party code.
package recovery

import (
	"fmt"
	"slices"
	"strings"
)

// Class is a kind of incident a recovery decision is about.
type Class string

// The classes.
const (
	Merge    Class = "merge"
	Session  Class = "session"
	Death    Class = "death"
	Dispatch Class = "dispatch"
	Limit    Class = "limit"
	Host     Class = "host"
	Cleanup  Class = "cleanup"
	Server   Class = "server"
)

// Classes lists every class, in the order the policy shows them.
var Classes = []Class{Merge, Session, Death, Dispatch, Limit, Host, Cleanup, Server}

// Mode is how far recovery may act on its own.
type Mode string

// The modes, narrowest first.
const (
	// Legacy keeps the deterministic rules, with no diagnosis.
	Legacy Mode = "legacy"
	// Advise diagnoses and recommends through the operator's choices,
	// never intervening itself.
	Advise Mode = "advise"
	// Auto diagnoses and executes the chosen action.
	Auto Mode = "auto"
)

// Modes lists every mode, narrowest first.
var Modes = []Mode{Legacy, Advise, Auto}

// DefaultMode is the mode a host config that names none gets, an omitted
// [recovery] table included: legacy, so no partly integrated class acts on
// its own.
const DefaultMode = Legacy

// Action is a response recovery may take.
type Action string

// The actions.
const (
	Wait         Action = "wait"
	Probe        Action = "probe"
	Wake         Action = "wake"
	Rework       Action = "rework"
	Resume       Action = "resume"
	Restart      Action = "restart"
	Move         Action = "move"
	Hold         Action = "hold"
	Reassign     Action = "reassign"
	Reconcile    Action = "reconcile"
	Pause        Action = "pause"
	Evacuate     Action = "evacuate"
	Unpause      Action = "unpause"
	RetryCleanup Action = "retry-cleanup"
	Preserve     Action = "preserve"
	StartService Action = "start-service"
	Escalate     Action = "escalate"
)

// Actions lists every action, in canonical order.
var Actions = []Action{Wait, Probe, Wake, Rework, Resume, Restart, Move, Hold, Reassign,
	Reconcile, Pause, Evacuate, Unpause, RetryCleanup, Preserve, StartService, Escalate}

// supported is each class's actions besides Escalate, in canonical order.
var supported = map[Class][]Action{
	Merge:    {Wait, Probe, Wake, Rework},
	Session:  {Wait, Wake, Restart, Move},
	Death:    {Wait, Resume, Restart, Move, Hold},
	Dispatch: {Wait, Probe, Reassign, Reconcile},
	Limit:    {Wait, Resume, Move},
	Host:     {Wait, Probe, Pause, Evacuate, Unpause},
	Cleanup:  {Wait, RetryCleanup, Preserve},
	Server:   {Wait, Probe, StartService},
}

// Supported lists the actions a class may take, Escalate last: every class
// has it.
func Supported(c Class) []Action {
	return append(slices.Clone(supported[c]), Escalate)
}

// ParseClass returns the class named s.
func ParseClass(s string) (Class, error) {
	if c := Class(s); slices.Contains(Classes, c) {
		return c, nil
	}
	return "", fmt.Errorf("unknown class %q; known: %s", s, join(Classes))
}

// ParseMode returns the mode named s.
func ParseMode(s string) (Mode, error) {
	if m := Mode(s); slices.Contains(Modes, m) {
		return m, nil
	}
	return "", fmt.Errorf("unknown mode %q; known: %s", s, join(Modes))
}

// ParseAction returns the action named s, which class c supports; with c
// empty, any action.
func ParseAction(c Class, s string) (Action, error) {
	a := Action(s)
	if !slices.Contains(Actions, a) {
		return "", fmt.Errorf("unknown action %q; known: %s", s, join(Actions))
	}
	if c != "" && !slices.Contains(Supported(c), a) {
		return "", fmt.Errorf("action %q is not one class %s supports: %s", s, c, join(Supported(c)))
	}
	return a, nil
}

// Narrower is the narrower of two modes.
func Narrower(a, b Mode) Mode {
	if slices.Index(Modes, a) < slices.Index(Modes, b) {
		return a
	}
	return b
}

func join[T ~string](items []T) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = string(s)
	}
	return strings.Join(out, ", ")
}

// once is each class's actions taken at most once per incident: a session
// is woken once, so a second wake is no decision.
var once = map[Class][]Action{Session: {Wake}}

// OncePerIncident reports whether class c takes action a at most once per
// incident. Once an incident records it, other than as a proposal, its
// bundles no longer allow it.
func OncePerIncident(c Class, a Action) bool { return slices.Contains(once[c], a) }
