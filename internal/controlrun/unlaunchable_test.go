package controlrun

import (
	"strings"
	"testing"
)

// A host whose status says a harness cannot be launched takes no task with
// it and gets one note per host, harness and reason across passes, naming
// `engine setup --host`. A new reason gets its own note, and once status
// finds the binary the task is placed.
func TestCoordinatorNotesAnUnlaunchableHarnessOncePerReason(t *testing.T) {
	c, h, _, _, _ := readySetup(t)
	h.status.Unlaunchable = map[string]string{"claude": "/h/bin/claude is not an executable claude binary (hosts.toml, host devbox, bin): it does not exist"}
	settled(t, c)
	settled(t, c)
	settled(t, c)
	if len(h.launches) != 0 {
		t.Fatalf("launched on a host that cannot launch claude: %v", h.launches)
	}
	got := notes(t, c, "Host devbox cannot launch claude")
	if len(got) != 1 || !strings.Contains(got[0].Body, "it does not exist") || !strings.Contains(got[0].Body, "`engine setup --host devbox`") {
		t.Fatalf("notes %+v", got)
	}
	h.status.Unlaunchable["claude"] = "/h/bin/claude is not an executable claude binary (hosts.toml, host devbox, bin): it is a directory"
	settled(t, c)
	settled(t, c)
	if got := notes(t, c, "Host devbox cannot launch claude"); len(got) != 2 || !strings.Contains(got[1].Body, "it is a directory") {
		t.Errorf("a new reason: notes %+v", got)
	}
	h.status.Unlaunchable = nil
	settled(t, c)
	if len(h.launches) != 1 {
		t.Errorf("once launchable, launches %v", h.launches)
	}
}
