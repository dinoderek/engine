package hostops

import (
	"errors"
	"fmt"

	"github.com/dinoderek/engine/internal/session"
)

// markedRuns prefers the identity set on a live or recently exited pane over
// time ordering. The host clock and reusable tmux IDs cannot identify a run.
func (d Deps) markedRuns(windows []session.WindowInfo, runs map[string]session.Run) (map[string]string, error) {
	marked := make(map[string]string, len(windows))
	var failures []error
	for _, w := range windows {
		id, err := d.Tmux.PaneRunID(w.PaneID)
		if err != nil {
			continue // a window can close while status reads it
		}
		marked[w.ID] = id
		if id == "" || runs[w.Name].Record.RunID == id {
			continue
		}
		run, err := d.markedRun(w.Name, id)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		runs[w.Name] = run
	}
	return marked, errors.Join(failures...)
}

func (d Deps) markedRun(name, id string) (session.Run, error) {
	dir, err := session.RunDir(d.Home, id)
	if err != nil {
		return session.Run{}, fmt.Errorf("invalid run identity for window %s", name)
	}
	rec, err := session.ReadRecord(dir)
	if err != nil || rec.Name != name || rec.RunID != id {
		return session.Run{}, fmt.Errorf("could not verify the run on window %s", name)
	}
	return session.Run{Dir: dir, Record: rec}, nil
}

// Old windows lack a marker. Only fleets without named key declarations
// retain legacy screen capture for those windows.
func screenAllowed(w Window, run session.Run, markedID string, keyedFleet bool) bool {
	if w.APIKeyName != "" {
		return false
	}
	if markedID == "" {
		return !keyedFleet
	}
	return markedID == run.Record.RunID && run.Record.Tmux == session.Name+":"+w.ID
}
