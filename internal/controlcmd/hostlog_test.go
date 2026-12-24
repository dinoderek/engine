package controlcmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// A host's log is its notices, newest first and paged by number; the inbox
// has none of them.
func TestHostLogReadsAHostsNotices(t *testing.T) {
	t.Parallel()
	e, svc := environment(t)
	for i, host := range []string{"mac", "devbox", "mac"} {
		p := control.NoticeOf(control.NoticeHost, "Note "+itoa(i)+" on "+host+".", "", "")
		if _, err := svc.Execute(control.Actor{Role: "coordinator"}, control.Request{Op: "say", Key: "k" + itoa(i), Recipient: "operator", Host: host, Notice: p.Notice, Lead: p.Lead}); err != nil {
			t.Fatal(err)
		}
	}
	got := command(t, e, "host", "log", "mac").Updates
	if len(got) != 2 || got[0].Body != "Note 2 on mac." || got[1].Body != "Note 0 on mac." {
		t.Fatalf("log %+v", got)
	}
	if older := command(t, e, "host", "log", "mac", "--before", itoa(got[0].ID)).Updates; len(older) != 1 || older[0].ID != got[1].ID {
		t.Fatalf("older %+v", older)
	}
	if inbox := command(t, e, "inbox").Updates; len(inbox) != 0 {
		t.Fatalf("inbox %+v", inbox)
	}
	for _, args := range [][]string{{"host", "log"}, {"host", "log", "mac", "--before", "-1"}, {"inbox", "--before", "3"}, {"ack", "3"}} {
		e.Err.(*bytes.Buffer).Reset()
		if code := Main(args, e); code != 2 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "engine host log <host>") {
			t.Errorf("%v: exit %d: %s", args, code, e.Err)
		}
	}
}
