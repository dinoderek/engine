package telegram

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func say(t *testing.T, l *Loop, plan, body string) control.Update {
	t.Helper()
	return command(t, l.Service, control.Request{Op: "say", ID: plan, Recipient: "operator", Body: body}).Updates[0]
}

// A plan's completion is told by its own message (plans_test.go), never from
// the coordinator's notice.
func TestPlanCompleteNoticesAreNeverSent(t *testing.T) {
	l, f, plan := unpairedLoop(t)
	complete(t, l, plan, "stale plan")
	q := ask(t, l, plan)
	pass(t, l, instant)
	complete(t, l, plan, "fresh plan")
	pass(t, l, instant.Add(time.Minute))
	sends := f.calls["sendMessage"]
	if len(sends) != 1 || !strings.Contains(sends[0]["text"].(string), "Question") {
		t.Fatalf("sent %+v", sends)
	}
	if rows, _, _ := l.Service.Store.TelegramState(); len(rows) != 1 || rows[0].Update != q.ID || rows[0].Message == 0 {
		t.Fatalf("deliveries %+v", rows)
	}
}
