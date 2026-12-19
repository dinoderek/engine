package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// ended is how a window died: the pane log's tail and systemd's OOM result.
type ended struct {
	tail string
	oom  *hostops.RunOOM
}

// endWithOOM kills the task's running window, whose run's host read says
// systemd recorded an OOM kill in it, and runs a pass that ends the attempt.
func endWithOOM(t *testing.T, c *Coordinator, h *host, task control.Item, died ended) control.Attempt {
	t.Helper()
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	for i, r := range h.status.Runs {
		if r.Record.RunID == at.RunID {
			h.status.Runs[i].OOM = died.oom
		}
	}
	return dieEarly(t, c, h, task, died.tail)
}

func TestAnOOMEarlyDeathNamesTheKillAheadOfThePaneTail(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	first := endWithOOM(t, c, h, task, ended{"last pane line", &hostops.RunOOM{Result: hostops.ResultOOMKill, MemoryPeak: 6 << 30}})
	st, _ := snapshotOf(c.Service.Store)
	if first.Reason != control.EndEarlyDeath || !first.Early || st.Items[task.ID].State != "todo" {
		t.Fatalf("the first early death counts as a plain one: %+v, task %s", first, st.Items[task.ID].State)
	}
	notices := taskNotices(c, task)
	if len(notices) != 1 {
		t.Fatalf("notices: %q", notices)
	}
	kill, tail := strings.Index(notices[0], "was killed for running out of memory (memory peak 6.0 GiB)"), strings.Index(notices[0], "Pane log tail of")
	if kill < 0 || tail < 0 || kill > tail || !strings.Contains(notices[0], "last pane line") || !strings.Contains(notices[0], "dispatched again once") {
		t.Errorf("the notice names the kill ahead of the tail: %s", notices[0])
	}
	pass(t, c)
	pass(t, c)
	second := endWithOOM(t, c, h, task, ended{"second tail", &hostops.RunOOM{Result: hostops.ResultOOMKill}})
	st, _ = snapshotOf(c.Service.Store)
	if second.Reason != control.EndFailed || !second.Early || st.Items[task.ID].State != "failed" {
		t.Fatalf("the second early death fails the task as a plain one: %+v, task %s", second, st.Items[task.ID].State)
	}
	if last := taskNotices(c, task); !strings.Contains(last[len(last)-1], "was killed for running out of memory before it claimed the task, for the second time") {
		t.Errorf("the failing notice: %s", last[len(last)-1])
	}
}

func TestAnOOMVanishNamesTheKillAndResumes(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	claim(t, c, task)
	at := endWithOOM(t, c, h, task, ended{"tail", &hostops.RunOOM{Result: hostops.ResultOOMKill, MemoryPeak: 1536 << 20}})
	if at.Reason != control.EndVanished || !at.Crashed {
		t.Fatalf("a claimed OOM death is a plain crash: %+v", at)
	}
	notices := taskNotices(c, task)
	if len(notices) != 1 || !strings.Contains(notices[0], "was killed for running out of memory (memory peak 1.5 GiB); the task stays resumable") {
		t.Errorf("notices: %q", notices)
	}
}

// A window that ended with no OOM result is told as before.
func TestAPlainDeathIsNotCalledAnOOMKill(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	endWithOOM(t, c, h, task, ended{"tail", nil})
	if notices := taskNotices(c, task); len(notices) != 1 || strings.Contains(notices[0], "memory") || !strings.Contains(notices[0], "has died before it claimed the task") {
		t.Errorf("notices: %q", notices)
	}
}

// The host-status read lists an OOM-killed run with the attempt that ran it.
func TestHostStatusListsAnEndedOOMRun(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	c.Board = &HostBoard{}
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	endWithOOM(t, c, h, task, ended{"tail", &hostops.RunOOM{Result: hostops.ResultOOMKill, MemoryPeak: 1 << 30}})
	pass(t, c)
	var list []control.HostEnded
	for _, row := range c.Board.Status().Hosts {
		list = append(list, row.Ended...)
	}
	if len(list) != 1 || list[0].Result != hostops.ResultOOMKill || list[0].MemoryPeak != 1<<30 || list[0].Item != task.ID || list[0].Attempt != at.ID {
		t.Errorf("ended: %+v", list)
	}
}
