package controlrun

import (
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
)

// droppedLaunch is a launch that holds a drop back, with the name its window
// would have. No call of it was made after since: its plan was stopped then.
type droppedLaunch struct {
	at     control.Attempt
	window string
	since  time.Time
}

// settleDroppedLaunches settles the launches of unknown outcome that hold a
// drop back in a stopped plan, which no plan's pass replays: one its host
// shows is adopted, for the drop to stop, and one that left nothing ends.
// Nothing is launched. A host it cannot read is tried again on the next pass.
func (c *Coordinator) settleDroppedLaunches() {
	var held []droppedLaunch
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		for _, at := range tx.DroppedLaunches() {
			item, _ := tx.Item(at.Item)
			since := control.Root(tx, item).StoppedAt
			if at.Started.After(since) {
				since = at.Started
			}
			held = append(held, droppedLaunch{at: at, window: windowName(tx, item), since: since})
		}
		return nil
	}); err != nil {
		c.log("dropped launches: %v", err)
		return
	}
	if len(held) == 0 {
		return
	}
	cfg, _, err := c.configuration()
	if err != nil {
		c.log("dropped launches: %v", err)
		return
	}
	for _, l := range held {
		if err := c.settleDroppedLaunch(l, cfg); err != nil {
			c.log("dropped launch %s of %s: %v", l.at.ID, l.at.Item, err)
		}
	}
}

func (c *Coordinator) settleDroppedLaunch(l droppedLaunch, cfg *hosts.Config) error {
	at := l.at
	host, ok := cfg.Hosts[at.Host]
	if !ok {
		return fmt.Errorf("host %s is not configured", at.Host)
	}
	status, err := c.Client(host).Status()
	if err != nil {
		return err
	}
	if status.RunsError != "" {
		return fmt.Errorf("host %s's run records are unreadable: %s", at.Host, status.RunsError)
	}
	for _, r := range status.Runs {
		if _, window, _ := strings.Cut(r.Record.Tmux, ":"); r.Record.RunID == at.RunID && window != "" {
			return c.Service.Started(at.ID, window, r.PaneKey, r.Record.Branch)
		}
	}
	// A spawn whose caller was cut off may still open its window.
	if c.now().Sub(l.since) < control.ClaimWait {
		return nil
	}
	if err := dispatchGone(status, l.window, at); err != nil {
		return err
	}
	return c.Service.EndDroppedLaunch(at.ID, fmt.Sprintf("host %s showed no window of it and no run record", at.Host))
}
