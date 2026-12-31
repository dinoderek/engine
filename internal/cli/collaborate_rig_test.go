package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// collabCard is a card that lint passes.
const collabCard = "## Outcome\nIt works\n## Tests\nProve it"

// collab is a control server on a store of its own, with its log, and the four
// kinds of session at work in one repository. Everyone acts through the engine
// command, holding a made-up credential.
type collab struct {
	t        *testing.T
	stack    *controlStack
	url      string
	log      *syncBuffer
	operator *collabSession

	repo, far        string // repositories
	goal, rival      string // initiatives of repo
	farGoal          string // the other repository's initiative
	farPlan, farTask string
	home, homeTask   string // the executor's own, in goal
	next             string // the other task of home
	groups           []collabGroup
	draft, cardless  string // the planning conversation's plan and the planner's
	sessions         map[string]*collabSession
}

// collabGroup is a running plan with a task to do, and how it stands to the
// sessions' initiative.
type collabGroup struct{ kind, plan, task string }

// collabSession is one who runs engine commands: a session or the operator.
type collabSession struct {
	c                   *collab
	kind, attempt, own  string
	credential, keyFile string
}

func newCollab(t *testing.T) *collab {
	t.Helper()
	c := &collab{t: t, stack: newControlStack(t, "box"), log: &syncBuffer{}, sessions: map[string]*collabSession{}}
	logged := c.stack.service
	logged.Logf = func(format string, args ...any) { fmt.Fprintf(c.log, format+"\n", args...) }
	server := httptest.NewServer(control.Handler(logged, c.stack.token, logged.Logf))
	t.Cleanup(server.Close)
	c.url = server.URL
	c.operator = c.holding("operator", c.stack.token)
	op := c.operator
	c.repo = op.item("", "repo", "add", "--title", "Demo", "--slug", "o/demo", "--remote", "ssh://example.test/o/demo").ID
	op.must("repo", "gates", c.repo, "--version", "1", "--focused", "./check <paths>", "--full", "./check", "--check", "gates")
	c.far = op.item("", "repo", "add", "--title", "Far", "--slug", "o/faraway", "--remote", "ssh://example.test/o/faraway").ID
	c.goal, c.rival = c.initiative(c.repo, "goal"), c.initiative(c.repo, "rival")
	c.farGoal = c.initiative(c.far, "elsewhere")
	c.farPlan = c.plan(c.far, "faraway", "")
	c.farTask = c.card(op, c.far, c.farPlan, "distant")

	c.home = c.plan(c.repo, "home", c.goal)
	c.homeTask = c.card(op, c.repo, c.home, "build")
	c.next = c.card(op, c.repo, c.home, "after", "--depends", c.homeTask)
	c.starts(c.home)
	for _, g := range []struct{ kind, initiative string }{{"plan", c.goal}, {"initiative", c.rival}, {"ungrouped", ""}} {
		plan := c.plan(c.repo, g.kind, g.initiative)
		c.groups = append(c.groups, collabGroup{g.kind, plan, c.card(op, c.repo, plan, "work")})
		c.starts(plan)
	}
	c.draft = c.plan(c.repo, "draft", c.goal, "--idea")
	c.cardless = c.plan(c.repo, "cardless", c.goal)
	op.must("plan", "approve", c.cardless, "--version", "1")
	op.must("run", c.cardless)

	c.stack.operatorCall(control.Request{Op: control.OpSessionOpen, ID: c.goal}) // the command would wait for a host
	c.opens("initiative", c.goal)
	c.sessions["initiative"].must("plan", "session", "open", c.draft)
	c.opens("planning", c.draft)
	c.sessions["planner"], c.sessions["executor"] = c.dispatches("planner", c.cardless), c.dispatches("executor", c.homeTask)
	return c
}

// holding is one who holds credential in a file of their own.
func (c *collab) holding(kind, credential string) *collabSession {
	c.t.Helper()
	s := &collabSession{c: c, kind: kind, credential: credential, keyFile: filepath.Join(c.t.TempDir(), "token")}
	writeFile(c.t, s.keyFile, credential+"\n")
	return s
}

// opens opens the session asked for on id, as the server's loop does.
func (c *collab) opens(kind, id string) {
	c.t.Helper()
	if err := c.stack.service.ReserveSession(id, "box", "box", "claude", "conversation-"+id); err != nil {
		c.t.Fatal(err)
	}
	view := c.stack.operatorCall(control.Request{Op: control.OpInitiative, ID: c.goal}).Initiative
	attempt := view.Item.Attempt
	for _, k := range view.Planning {
		if k.Plan == id {
			attempt = k.Attempt
		}
	}
	o, err := c.stack.service.BeginOpening(attempt, false, 0, false)
	if err != nil {
		c.t.Fatal(err)
	}
	if err = c.stack.service.SessionOpened(attempt, "@"+id, ""); err != nil {
		c.t.Fatal(err)
	}
	c.sessions[kind] = c.holding(kind, o.Credential)
	c.sessions[kind].attempt, c.sessions[kind].own = attempt, id
}

// dispatches starts a session of the plan or task id as a coordinator's pass does.
func (c *collab) dispatches(kind, id string) *collabSession {
	c.t.Helper()
	out := c.stack.operatorCall(control.Request{Op: "claim", ID: id, Body: "box", State: "claude"})
	if err := c.stack.service.Started(out.Attempt.ID, "@"+id, "", "engine/"+id); err != nil {
		c.t.Fatal(err)
	}
	s := c.holding(kind, out.Credential)
	s.attempt, s.own = out.Attempt.ID, id
	return s
}

// fails runs the task id and has the coordinator fail it, as its session died.
func (c *collab) fails(id string) string {
	c.t.Helper()
	at := c.dispatches("executor", id)
	if err := c.stack.service.SetAttempt(at.attempt, "ended", ""); err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.stack.service.Execute(coordinatorActor, control.Request{Op: "state", ID: id, Key: control.Secret(), Version: c.get(id).Version, State: "failed"}); err != nil {
		c.t.Fatal(err)
	}
	return id
}

func (s *controlStack) operatorCall(r control.Request) control.Response {
	s.t.Helper()
	out, err := s.operator().Call(s.t.Context(), r)
	if err != nil {
		s.t.Fatalf("%s %s: %v", r.Op, r.ID, err)
	}
	return out
}

func (c *collab) initiative(repo, word string) string {
	c.t.Helper()
	return c.operator.item("Brief of "+word, "initiative", "create", "--repo", repo, "--word", word, "--title", "Reach "+word, "--brief-file", "-").ID
}

func (c *collab) plan(repo, word, initiative string, flags ...string) string {
	c.t.Helper()
	args := append([]string{"plan", "create", "--repo", repo, "--word", word, "--title", "Do " + word, "--body-file", "-"}, flags...)
	if initiative != "" {
		args = append(args, "--initiative", initiative)
	}
	return c.operator.item("What "+word+" does", args...).ID
}

func (c *collab) card(by *collabSession, repo, plan, word string, flags ...string) string {
	c.t.Helper()
	return by.item(collabCard, append([]string{"task", "create", "--repo", repo, "--plan", plan, "--word", word, "--title", "Do " + word, "--body-file", "-"}, flags...)...).ID
}

// starts has the operator approve plan and run it, its cards passing lint.
func (c *collab) starts(plan string) {
	c.t.Helper()
	c.prepared(plan)
	c.operator.must("run", plan)
}

// prepared has the operator approve plan, which is then planned, at version 3.
func (c *collab) prepared(plan string) {
	c.t.Helper()
	c.operator.must("plan", "approve", plan, "--version", "1")
	c.operator.must("plan", "state", plan, "--version", "2", "--state", "planned")
}

func (c *collab) get(id string) control.Item {
	c.t.Helper()
	return *c.stack.operatorCall(control.Request{Op: "get", ID: id}).Item
}

// newest is the last update on the item id.
func (c *collab) newest(id string) control.Update {
	c.t.Helper()
	all := c.stack.operatorCall(control.Request{Op: "updates", ID: id}).Updates
	return all[len(all)-1]
}

// authors are who wrote the updates on the item id since it was planned.
func (c *collab) authors(id string) (out []string) {
	c.t.Helper()
	for _, u := range c.stack.operatorCall(control.Request{Op: "updates", ID: id}).Updates {
		if out = append(out, u.Author); u.Kind == "state" {
			out = nil
		}
	}
	return out
}

// records are the items ids as they stand.
func (c *collab) records(ids ...string) string {
	c.t.Helper()
	var all []control.Item
	for _, id := range ids {
		all = append(all, c.get(id))
	}
	return control.Encode(all)
}

// each runs do for each kind of session, in one order.
func (c *collab) each(do func(s *collabSession)) {
	for _, kind := range []string{"initiative", "planning", "planner", "executor"} {
		do(c.sessions[kind])
	}
}

// engine runs an engine command with in as its input.
func (s *collabSession) engine(in string, args ...string) (int, string, string) {
	vars := map[string]string{"ENGINE_SERVER_URL": s.c.url, "ENGINE_SERVER_TOKEN_FILE": s.keyFile, "ENGINE_ATTEMPT_ID": s.attempt, "ENGINE_RETRY_FOR": "0"}
	var out, errOut bytes.Buffer
	code := Run(args, Env{In: strings.NewReader(in), Out: &out, Err: &errOut, Home: s.c.t.TempDir(), Dir: s.c.t.TempDir(),
		Getenv: func(k string) string { return vars[k] }})
	return code, out.String(), errOut.String()
}

func (s *collabSession) out(in string, args ...string) string {
	s.c.t.Helper()
	code, out, errOut := s.engine(in, args...)
	if code != 0 {
		s.c.t.Fatalf("%s: engine %s: exit %d: %s%s", s.kind, strings.Join(args, " "), code, errOut, out)
	}
	return out
}

func (s *collabSession) must(args ...string) string { s.c.t.Helper(); return s.out("", args...) }

func (s *collabSession) response(in string, args ...string) (r control.Response) {
	s.c.t.Helper()
	out := s.out(in, args...)
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		s.c.t.Fatalf("%s: engine %s printed %s: %v", s.kind, strings.Join(args, " "), out, err)
	}
	return r
}

func (s *collabSession) item(in string, args ...string) control.Item {
	s.c.t.Helper()
	r := s.response(in, args...)
	if r.Item == nil {
		s.c.t.Fatalf("%s: engine %s answered with no item: %+v", s.kind, strings.Join(args, " "), r)
	}
	return *r.Item
}

// edits changes a task at the version it has.
func (s *collabSession) edits(id string, flags ...string) {
	s.c.t.Helper()
	s.must(append([]string{"task", "edit", id, "--version", fmt.Sprint(s.c.get(id).Version)}, flags...)...)
}

// refused expects the server to refuse a command for a reason that holds want.
func (s *collabSession) refused(want string, args ...string) {
	s.c.t.Helper()
	code, out, errOut := s.engine(collabCard, args...)
	if code != 1 || !strings.Contains(errOut, want) {
		s.c.t.Errorf("%s: engine %s: exit %d, want a refusal with %q: %s%s", s.kind, strings.Join(args, " "), code, want, errOut, out)
	}
}

// denied expects the server to refuse a command as not the session's to run.
func (s *collabSession) denied(args ...string) {
	s.c.t.Helper()
	size := len(s.c.log.String())
	s.refused("", args...)
	if lines := s.logged(size, ""); !slices.ContainsFunc(lines, func(r accessRecord) bool { return r.Result == "refused" && r.Status == 403 }) {
		s.c.t.Errorf("%s: engine %s is refused, but not as the session's access: %+v", s.kind, strings.Join(args, " "), lines)
	}
}

// accessRecord is a line of the server's log, as docs/control-server.md says to
// read it.
type accessRecord struct {
	Attempt, Role, Item, Plan, Initiative, Op, Result, Request string
	Status                                                     int
	Targets                                                    []struct{ As, ID, Plan, Initiative, Relation string }
	Found                                                      map[string]int
}

// logged are the session-access lines about what s did since the log was size
// long, op alone if it is not "".
func (s *collabSession) logged(size int, op string) []accessRecord {
	s.c.t.Helper()
	var out []accessRecord
	for line := range strings.Lines(s.c.log.String()[size:]) {
		_, data, ok := strings.Cut(line, "session-access ")
		if !ok {
			continue
		}
		var r accessRecord
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			s.c.t.Fatalf("log line %q: %v", line, err)
		}
		if r.Attempt == s.attempt && (op == "" || r.Op == op) {
			out = append(out, r)
		}
	}
	return out
}

// crosses reports whether r is a committed change of another group's work, as
// the filter of docs/control-server.md finds it.
func (r accessRecord) crosses() bool {
	return r.Result == "committed" && slices.ContainsFunc(r.Targets, func(t struct{ As, ID, Plan, Initiative, Relation string }) bool { return t.Relation != "same" })
}
