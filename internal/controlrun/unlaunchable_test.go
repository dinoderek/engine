package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// A host whose status says a harness cannot be launched takes no task with
// it and gets one note per host, harness and reason across passes, naming
// `engine setup --host`. A new reason gets its own note, and once status
// finds the binary the task is placed.
func TestCoordinatorNotesAnUnlaunchableHarnessOncePerReason(t *testing.T) {
	t.Parallel()
	c, h, _, _, _ := readySetup(t)
	h.status.Unlaunchable = map[string]string{"claude": "/h/bin/claude is not an executable claude binary (hosts.toml, host devbox, bin): it does not exist"}
	settled(t, c)
	settled(t, c)
	settled(t, c)
	if len(h.launches) != 0 {
		t.Fatalf("launched on a host that cannot launch claude: %v", h.launches)
	}
	got := notes(t, c, "Host devbox cannot launch claude")
	if len(got) != 1 || !strings.Contains(got[0].Detail, "it does not exist") || got[0].Next != "engine setup --host devbox" || got[0].Notice != control.NoticeHost {
		t.Fatalf("notes %+v", got)
	}
	h.status.Unlaunchable["claude"] = "/h/bin/claude is not an executable claude binary (hosts.toml, host devbox, bin): it is a directory"
	settled(t, c)
	settled(t, c)
	if got := notes(t, c, "Host devbox cannot launch claude"); len(got) != 2 || !strings.Contains(got[1].Detail, "it is a directory") {
		t.Errorf("a new reason: notes %+v", got)
	}
	h.status.Unlaunchable = nil
	settled(t, c)
	if len(h.launches) != 1 {
		t.Errorf("once launchable, launches %v", h.launches)
	}
}

// A notice's raw text is never refused for length: a host's long reason
// reaches the operator whole, in the detail, and so does a notice sent
// straight through the coordinator with every part over its author limit.
func TestALongNoticeReachesTheServerWhole(t *testing.T) {
	t.Parallel()
	c, h, _, _, _ := readySetup(t)
	reason := "/h/bin/claude is not an executable claude binary: " + strings.Repeat("it does not exist; ", 199) + "it does not exist"
	h.status.Unlaunchable = map[string]string{"claude": reason}
	settled(t, c)
	got := notes(t, c, "Host devbox cannot launch claude")
	if len(got) != 1 || !strings.Contains(got[0].Detail, reason) || got[0].Notice != control.NoticeHost {
		t.Fatalf("the long reason was not recorded whole: %+v", got)
	}
	p := control.NoticeOf(control.NoticeSession, strings.Repeat("l", 400), strings.Repeat("d", 5000), strings.Repeat("n", 300))
	if err := c.notice("", "long", p); err != nil {
		t.Fatalf("a long notice was refused: %v", err)
	}
	if got := notes(t, c, strings.Repeat("d", 5000)); len(got) != 1 || got[0].Parts != p {
		t.Errorf("the long notice was not recorded whole: %+v", got)
	}
}
