package recovery

import (
	"encoding/json"
	"fmt"
	"slices"
)

// The bundle's bounds: bytes per text field, entries per list, and bytes
// of the whole bundle as JSON. Text is redacted as it is cut.
const (
	MaxBundleBytes = 48 << 10
	maxLogText     = 4 << 10
	minLogText     = 256
	maxSummaryText = 2000
	maxUpdateText  = 600
	maxProbeText   = 2000
	maxNoteText    = 300
	maxTitleText   = 200
	maxUpdates     = 20
	minUpdates     = 5
	maxEntries     = 16
	maxResults     = 10
	maxActionsEv   = 10
	maxRoundsEv    = 10
	maxRefsEv      = 20
	maxTargets     = 64
	maxWindows     = 8
)

// Bounded is b with every text field redacted and cut to its bound, every
// list cut to its newest entries, and, while the whole still exceeds
// MaxBundleBytes, logs halved and then the oldest updates and probe results
// dropped, then the sessions' text and the rest of the text emptied; and
// every target it no longer describes dropped. Identifiers and references
// are not cut: the records bound them, and the lists' bounds their number.
// Cut names each field it shortened or list it dropped from.
func (b Bundle) Bounded() Bundle { return b.clipped().fit() }

// fit is the clipped bundle b cut, as Bounded says, to MaxBundleBytes.
func (b Bundle) fit() Bundle {
	b.Sessions, b.Items, b.Hosts, b.Updates = slices.Clone(b.Sessions), slices.Clone(b.Items), slices.Clone(b.Hosts), slices.Clone(b.Updates)
	for log := maxLogText / 2; b.size() > MaxBundleBytes && log >= minLogText; log /= 2 {
		if b.shortenLogs(log) {
			b.note(fmt.Sprintf("logs to %d bytes", log))
		}
	}
	// size never undercounts: a note is measured as it is added, and a
	// dropped entry frees at least its own bytes and comma.
	size := b.size()
	for size > MaxBundleBytes && len(b.Updates) > minUpdates {
		size = b.noting("oldest updates", size)
		size -= sizeOf(b.Updates[0])
		b.Updates = b.Updates[1:]
	}
	for size > MaxBundleBytes && len(b.Results) > 0 {
		size = b.noting("oldest probe results", size)
		size -= sizeOf(b.Results[0])
		b.Results = b.Results[1:]
	}
	for i := range b.Sessions {
		if size <= MaxBundleBytes {
			break
		}
		size = b.noting("session text", size)
		size -= sizeOf(b.Sessions[i].Untrusted)
		b.Sessions[i].Untrusted = SessionText{}
	}
	return b.emptied(size)
}

// emptied is b with, while it exceeds MaxBundleBytes, its remaining text
// emptied, untrusted text first: JSON escapes can make short text long.
func (b Bundle) emptied(size int) Bundle {
	stages := []struct {
		what  string
		empty func()
	}{
		{"attempt logs", func() {
			for i := range b.Items {
				b.Items[i].Untrusted = ""
			}
		}},
		{"host text", func() {
			for i := range b.Hosts {
				b.Hosts[i].Untrusted = ""
			}
		}},
		{"update bodies", func() {
			for i := range b.Updates {
				b.Updates[i].Untrusted = ""
			}
		}},
		{"incident summary and history", func() {
			b.Incident.Summary, b.Incident.Rounds, b.Incident.Actions = "", nil, nil
		}},
		{"item titles", func() {
			for i := range b.Items {
				b.Items[i].Title, b.Items[i].EndedFor = "", ""
			}
		}},
	}
	for _, s := range stages {
		if size <= MaxBundleBytes {
			break
		}
		s.empty()
		b.note(s.what)
		size = b.size()
	}
	return b
}

// shortenLogs cuts the session and attempt logs, already redacted, to
// their last log bytes, and reports whether any was longer.
func (b *Bundle) shortenLogs(log int) bool {
	cut := false
	short := func(s string) string {
		cut = cut || len(s) > log
		return tail(s, log)
	}
	for i, x := range b.Sessions {
		x.Untrusted.Screen, x.Untrusted.PaneTail = short(x.Untrusted.Screen), short(x.Untrusted.PaneTail)
		b.Sessions[i] = x
	}
	for i, x := range b.Items {
		x.Untrusted = short(x.Untrusted)
		b.Items[i] = x
	}
	return cut
}

// clipped is b with its text redacted and cut, and its lists, copied, cut
// to their newest entries.
func (b Bundle) clipped() Bundle {
	b.Targets = newest(&b, "targets", b.Targets, maxTargets)
	b.Windows = newest(&b, "windows", b.Windows, maxWindows)
	b.Items = newest(&b, "items", b.Items, maxEntries)
	b.Sessions = newest(&b, "sessions", b.Sessions, maxEntries)
	b.Hosts = newest(&b, "hosts", b.Hosts, maxEntries)
	b.Updates = newest(&b, "updates", b.Updates, maxUpdates)
	b.Results = newest(&b, "probe results", b.Results, maxResults)
	b.Incident = b.Incident.clipped(&b)
	for i, x := range b.Items {
		x.Title, x.EndedFor, x.Untrusted = Clip(x.Title, maxTitleText), Clip(x.EndedFor, maxNoteText), ClipTail(x.Untrusted, maxLogText)
		if x.Merge != nil {
			m := *x.Merge
			m.Untrusted = Clip(m.Untrusted, maxNoteText)
			x.Merge = &m
		}
		if x.Dispatch != nil {
			d := *x.Dispatch
			d.Untrusted = Clip(d.Untrusted, maxNoteText)
			x.Dispatch = &d
		}
		if x.Cleanup != nil {
			c := *x.Cleanup
			c.Worktree, c.Untrusted = Clip(c.Worktree, maxNoteText), Clip(c.Untrusted, maxNoteText)
			c.Orphans = slices.Clone(c.Orphans[:min(len(c.Orphans), maxEntries)])
			x.Cleanup = &c
		}
		b.Items[i] = x
	}
	for i, x := range b.Sessions {
		x.Untrusted = SessionText{Screen: ClipTail(x.Untrusted.Screen, maxLogText), PaneTail: ClipTail(x.Untrusted.PaneTail, maxLogText),
			Denial: Clip(x.Untrusted.Denial, maxNoteText)}
		b.Sessions[i] = x
	}
	for i, x := range b.Hosts {
		x.Untrusted = Clip(x.Untrusted, maxNoteText)
		b.Hosts[i] = x
	}
	for i, x := range b.Updates {
		x.Untrusted = Clip(x.Untrusted, maxUpdateText)
		b.Updates[i] = x
	}
	for i, x := range b.Results {
		x.Untrusted = Clip(x.Untrusted, maxProbeText)
		b.Results[i] = x
	}
	// A target whose item or host the lists dropped is no target.
	if n := len(b.Targets); n > 0 {
		b.Targets = slices.DeleteFunc(b.Targets, func(t Target) bool { return !b.describes(t) })
		if len(b.Targets) < n {
			b.note("targets")
		}
	}
	return b
}

// describes reports whether the bundle holds the target's item or host.
func (b Bundle) describes(t Target) bool {
	if t.Kind == HostTarget {
		return slices.ContainsFunc(b.Hosts, func(h HostEv) bool { return h.Ref == t.Ref })
	}
	return slices.ContainsFunc(b.Items, func(i ItemEv) bool { return i.Ref == t.Ref })
}

func (i IncidentEv) clipped(b *Bundle) IncidentEv {
	i.Summary = Clip(i.Summary, maxSummaryText)
	i.Refs = newest(b, "incident refs", i.Refs, maxRefsEv)
	for n, r := range i.Refs {
		i.Refs[n] = Clip(r, maxNoteText)
	}
	i.Rounds = newest(b, "round outcomes", i.Rounds, maxRoundsEv)
	for n, r := range i.Rounds {
		i.Rounds[n] = Clip(r, maxNoteText)
	}
	i.Actions = newest(b, "earlier actions", i.Actions, maxActionsEv)
	for n, a := range i.Actions {
		a.Result = Clip(a.Result, maxNoteText)
		i.Actions[n] = a
	}
	return i
}

// newest is a copy of the last n of list, noting a cut on b.
func newest[T any](b *Bundle, what string, list []T, n int) []T {
	if len(list) > n {
		b.note(what)
		list = list[len(list)-n:]
	}
	if list == nil {
		return nil
	}
	return append([]T(nil), list...)
}

// note records a cut once, and reports whether it was new.
func (b *Bundle) note(what string) bool {
	if slices.Contains(b.Cut, what) {
		return false
	}
	b.Cut = append(b.Cut, what)
	return true
}

// noting notes a cut, and is the bundle's size: size, or remeasured when
// the note is new.
func (b *Bundle) noting(what string, size int) int {
	if b.note(what) {
		return b.size()
	}
	return size
}

// size is the bundle's length as JSON.
func (b Bundle) size() int { return sizeOf(b) - 1 }

// sizeOf is x's length as JSON, with the comma that separates it in a list.
// What the bundle holds always encodes.
func sizeOf(x any) int {
	data, _ := json.Marshal(x)
	return len(data) + 1
}
