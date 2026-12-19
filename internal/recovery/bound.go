package recovery

import (
	"encoding/json"
	"fmt"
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
// dropped, and last the sessions' text. Identifiers and references are
// not cut: the records bound them, and the lists' bounds their number.
// Cut names each field it shortened or list it dropped from.
func (b Bundle) Bounded() Bundle {
	b = b.clipped()
	for log := maxLogText / 2; b.size() > MaxBundleBytes && log >= minLogText; log /= 2 {
		for i, x := range b.Sessions {
			// Already redacted.
			x.Untrusted.Screen, x.Untrusted.PaneTail = tail(x.Untrusted.Screen, log), tail(x.Untrusted.PaneTail, log)
			b.Sessions[i] = x
		}
		b.note(fmt.Sprintf("session logs to %d bytes", log))
	}
	size := b.size()
	for size > MaxBundleBytes && len(b.Updates) > minUpdates {
		size -= sizeOf(b.Updates[0])
		b.Updates = b.Updates[1:]
		b.note("oldest updates")
	}
	for size > MaxBundleBytes && len(b.Results) > 0 {
		size -= sizeOf(b.Results[0])
		b.Results = b.Results[1:]
		b.note("oldest probe results")
	}
	for i := range b.Sessions {
		if size <= MaxBundleBytes {
			break
		}
		size -= sizeOf(b.Sessions[i].Untrusted)
		b.Sessions[i].Untrusted = SessionText{}
		b.note("session text")
	}
	return b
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
		x.Title, x.EndedFor = Clip(x.Title, maxTitleText), Clip(x.EndedFor, maxNoteText)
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
	return b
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

// note records a cut once.
func (b *Bundle) note(what string) {
	for _, c := range b.Cut {
		if c == what {
			return
		}
	}
	b.Cut = append(b.Cut, what)
}

// size is the bundle's length as JSON.
func (b Bundle) size() int { return sizeOf(b) - 1 }

// sizeOf is x's length as JSON, with the comma that separates it in a list.
// What the bundle holds always encodes.
func sizeOf(x any) int {
	data, _ := json.Marshal(x)
	return len(data) + 1
}
