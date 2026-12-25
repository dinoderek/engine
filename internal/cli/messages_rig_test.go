package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/telegram"
)

// The fixture of the acceptance tests of operator messages, one test per
// objective in messages_acceptance_test.go and
// messages_surfaces_acceptance_test.go.

// coordinatorActor writes as the coordinator inside engine serve does.
var coordinatorActor = control.Actor{Name: "coordinator", Role: "coordinator"}

// mail is a control server with one coordinating plan whose task's session
// runs on devbox, and the Telegram loop engine serve runs beside it, against
// a fake Bot API. A test drives the loop one pass at a time, a minute apart
// unless it says otherwise.
type mail struct {
	t          *testing.T
	s          *controlStack
	sd         *seeder
	tg         *fakeTelegram
	loop       *telegram.Loop
	plan, task control.Item
	worker     control.Client
	tokenFile  string
	at         time.Time
}

func newMail(t *testing.T) *mail {
	t.Helper()
	s := newControlStack(t, "devbox")
	m := &mail{t: t, s: s, tg: newFakeTelegram(t), at: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)}
	m.sd = &seeder{t: t, s: s, op: s.operator(), w: &world{attempts: map[string]control.Attempt{}, windows: map[string]string{}}, workers: map[string]control.Client{}}
	repo := m.sd.repo("Alpha", "owner/alpha")
	m.plan = m.sd.plan(repo, "Phone messages", "## Outcome\n\nMessages fit a phone.\n")
	m.task = m.sd.task(m.plan, "Docs pass", "## Outcome\n\nDocs.\n")
	m.sd.call(m.sd.op, control.Request{Op: "approve", ID: m.plan.ID, Version: m.plan.Version})
	m.sd.state(m.sd.op, m.plan.ID, "planned")
	m.sd.call(m.sd.op, control.Request{Op: "run", ID: m.plan.ID})
	m.sd.run(m.task, "devbox", "@4")
	m.worker = m.sd.workers[m.task.ID]
	m.tokenFile = filepath.Join(t.TempDir(), "server-token")
	writeFile(t, m.tokenFile, m.worker.Token+"\n")
	s.hosts["devbox"].set([]hostops.Window{{Name: fmt.Sprintf("alpha-%d", control.Number(m.task.ID)), ID: "@4", Alive: true, State: session.StateWaiting}}, nil)
	s.observe()
	m.loop = &telegram.Loop{Service: s.service, Bot: m.tg.bot(), Chat: operatorChat, Dashboard: dashboardURL, Logf: t.Logf}
	// The first pass finds the plan running and, with plan messages off, has
	// nothing to send.
	m.s.planMessages("off")
	m.pass()
	return m
}

// engine runs an engine command as the task's session runs it, holding only
// the execution credential its launch wrote.
func (m *mail) engine(args ...string) (int, string) {
	m.t.Helper()
	vars := map[string]string{"ENGINE_SERVER_URL": m.s.url(), "ENGINE_SERVER_TOKEN_FILE": m.tokenFile}
	var out bytes.Buffer
	code := Run(args, Env{In: strings.NewReader(""), Out: &out, Err: &out, Home: m.t.TempDir(),
		Getenv: func(k string) string { return vars[k] }})
	return code, out.String()
}

// must is engine, failing the test unless the command exits 0; it returns
// the updates the command wrote.
func (m *mail) must(args ...string) []control.Update {
	m.t.Helper()
	code, out := m.engine(args...)
	var got control.Response
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil {
		m.t.Fatalf("engine %s: exit %d: %s", strings.Join(args, " "), code, out)
	}
	return got.Updates
}

// notice tells the operator p about item as the coordinator does
// (controlrun's notice): a say with parts, addressed to the operator.
func (m *mail) notice(item string, p control.Parts) control.Update {
	m.t.Helper()
	out, err := m.s.service.Execute(coordinatorActor, control.Request{Op: "say", ID: item, Key: control.Secret(), Parts: p, Recipient: "operator"})
	if err != nil {
		m.t.Fatal(err)
	}
	return out.Updates[0]
}

// planDone finishes the plan's task, with result, and the plan, with the
// coordinator's notice.
func (m *mail) planDone(result string) {
	m.t.Helper()
	if err := m.s.service.Store.Write(context.Background(), func(tx *control.Tx) error {
		for _, id := range []string{m.task.ID, m.plan.ID} {
			it, _ := tx.Item(id)
			it.State, it.Coordinating = "done", false
			if it.Kind == "task" {
				it.Result = result
			}
			tx.PutItem(it)
			tx.AppendUpdate(coordinatorActor, control.Request{ID: id}, "state", "done", m.s.clock.now())
		}
		return nil
	}); err != nil {
		m.t.Fatal(err)
	}
	m.notice(m.plan.ID, control.NoticeOf(control.NoticePlanComplete, control.PlanCompleteLead, m.task.ID+": Docs pass", ""))
}

// planMessages sets how Telegram follows plans.
func (s *controlStack) planMessages(mode string) {
	s.t.Helper()
	if _, err := s.operator().Call(context.Background(), control.Request{Op: control.OpReportSettingsChange, Key: control.Secret(),
		ReportSettings: map[string]string{"plan_messages": mode}}); err != nil {
		s.t.Fatal(err)
	}
}

// holds has the coordinator find the plan held by causes, and by nothing
// else.
func (s *controlStack) holds(plan string, causes ...control.Cause) {
	s.t.Helper()
	if err := s.service.SawCauses(plan, causes); err != nil {
		s.t.Fatal(err)
	}
}

// blockedPlan is a cause that holds plan until the operator acts.
func (s *controlStack) blockedPlan(plan string) control.Cause {
	return control.Cause{Item: plan, Reason: control.StuckBlocked, Key: "placement/1", Since: s.clock.now(),
		Text: "No host can run it.", Next: "engine plan show " + plan}
}

// call sends r as the operator, failing the test on an error.
func (m *mail) call(r control.Request) control.Response {
	m.t.Helper()
	out, err := m.s.operator().Call(context.Background(), r)
	if err != nil {
		m.t.Fatalf("%s: %v", r.Op, err)
	}
	return out
}

// pass runs one Telegram loop pass a minute after the last.
func (m *mail) pass() { m.passAfter(time.Minute) }

// passAfter runs one Telegram loop pass d after the last.
func (m *mail) passAfter(d time.Duration) {
	m.t.Helper()
	m.at = m.at.Add(d)
	if err := m.loop.Pass(context.Background(), m.at); err != nil {
		m.t.Fatalf("telegram pass: %v", err)
	}
}

// sends is every message the loop has sent, in order.
func (m *mail) sends() []botCall { return m.tg.sent("sendMessage") }

// textOf is a Bot API call's message text.
func textOf(c botCall) string {
	s, _ := c.Body["text"].(string)
	return s
}

// header is a message's first line: its template's one-line header.
func header(message string) string {
	first, _, _ := strings.Cut(message, "\n")
	return first
}

// visibleText is what a message shows in Telegram, without its tags, as
// Telegram counts it: UTF-16 code units.
func visibleText(message string) int {
	plain := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(message, "")
	for _, e := range [][2]string{{"&lt;", "<"}, {"&gt;", ">"}, {"&quot;", `"`}, {"&#34;", `"`}, {"&#39;", "'"}, {"&amp;", "&"}} {
		plain = strings.ReplaceAll(plain, e[0], e[1])
	}
	n := 0
	for _, r := range plain {
		n++
		if r > 0xFFFF {
			n++
		}
	}
	return n
}

// skill is a skill reference's text, its lines joined by single spaces.
func skill(t *testing.T, name, reference string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "plugins", "engine", "skills", name, "references", reference))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(raw)), " ")
}
