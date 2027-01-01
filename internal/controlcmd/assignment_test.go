package controlcmd

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
)

// focused is a server that serves assignments, with a running task in an
// initiative, and the CLI of the operator and of that task's session.
type focused struct {
	svc                    control.Service
	operator, lead         Env
	repo, goal, side, task string
}

func newFocused(t *testing.T) *focused {
	t.Helper()
	e, svc := environmentOf(t, control.Service{Delegation: true})
	f := &focused{svc: svc, operator: e}
	f.repo = command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo").Item.ID
	f.goal = command(t, e, "initiative", "create", "--repo", f.repo, "--word", "goal", "--title", "Goal").Item.ID
	f.side = command(t, e, "initiative", "create", "--repo", f.repo, "--word", "side", "--title", "Side").Item.ID
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", f.repo, "--title", "Feature", "--initiative", f.goal).Item.ID
	command(t, e, "plan", "approve", plan, "--version", "1")
	command(t, e, "run", plan)
	task := command(t, e, "task", "create", "--word", "demo", "--repo", f.repo, "--plan", plan, "--title", "Build").Item
	f.task = task.ID
	at, err := svc.Dispatch(*task, "devbox", "claude", "", "dispatch")
	if err != nil {
		t.Fatal(err)
	}
	f.lead = f.as(at.Credential)
	return f
}

// as is the CLI with the credential token.
func (f *focused) as(token string) Env {
	e := f.operator
	e.Out, e.Err = &bytes.Buffer{}, &bytes.Buffer{}
	e.Client = &control.Client{URL: f.operator.Client.URL, Token: token}
	return e
}

// start claims the queued session id for a host, and is its CLI.
func (f *focused) start(t *testing.T, id string) Env {
	t.Helper()
	as := command(t, f.operator, "session", "show", id, "--json").Context.Assignment
	out, err := f.svc.Execute(control.Actor{Name: "coordinator", Role: "coordinator"},
		control.Request{Op: control.OpAssignmentClaim, ID: id, Version: as.Version, Body: "mac", State: "claude", Key: control.Secret()})
	if err != nil {
		t.Fatal(err)
	}
	return f.as(out.Credential)
}

// prints is what args print, when they end with code.
func prints(t *testing.T, e Env, code int, args ...string) string {
	t.Helper()
	e.Out.(*bytes.Buffer).Reset()
	e.Err.(*bytes.Buffer).Reset()
	if got := Main(args, e); got != code {
		t.Fatalf("%v: %d, want %d: %s", args, got, code, e.Err)
	}
	return e.Out.(*bytes.Buffer).String() + e.Err.(*bytes.Buffer).String()
}

var stoodAt = regexp.MustCompile(`(s[0-9]+) is ([a-z]+), version ([0-9]+)\n$`)

// stands is the session, its state and its version, which the command args ends
// its answer with.
func stands(t *testing.T, e Env, args ...string) (id, state, version string) {
	t.Helper()
	text := prints(t, e, 0, append([]string{"session"}, args...)...)
	m := stoodAt.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("%v printed %q", args, text)
	}
	return m[1], m[2], m[3]
}

// A lead delegates, its child asks it, and a new conversation of the lead has
// the answer, with the operator asked nothing.
func TestAQuestionIsDelegatedAndItsAnswerRecovered(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	id, state, _ := stands(t, f.lead, "spawn", "research", "--objective", "Compare the two caches", "--constraints", "No new library", "--for", f.task+","+f.side)
	if state != "queued" {
		t.Fatalf("%s is %s", id, state)
	}
	holds(t, "list", prints(t, f.lead, 0, "session", "list"), id+"  queued  research — Compare the two caches")
	child := f.start(t, id)

	q := command(t, child, "ask", id, "Which", "load?").Updates[0]
	holds(t, "the lead's thread", prints(t, f.lead, 0, "updates", f.task), id+" asks: Which load?", fmt.Sprintf("engine reply %d", q.ID))
	if got := command(t, f.operator, "inbox", "--operator").Updates; len(got) != 0 {
		t.Errorf("the operator was asked %+v", got)
	}
	command(t, f.lead, "reply", itoa(q.ID), "The nightly one")
	holds(t, "a wait for what came", prints(t, child, 0, "session", "wait", id, "--version", "2", "--for", itoa(q.ID)), "No wait: "+itoa(q.ID)+" needs none", id+" is running, version 2")
	command(t, f.lead, "tell", strings.ToUpper(id), "Mind the disk")

	holds(t, "a save without a version", prints(t, child, 2, "session", "checkpoint", id, "Halfway"), "requires --version", "usage: engine session")
	stands(t, child, "checkpoint", id, "--version", "2", "The", "first", "is", "measured")
	holds(t, "a save over another", prints(t, child, 1, "session", "checkpoint", id, "--version", "2", "Mine"), "version is 3")
	_, state, _ = stands(t, child, "wait", id, "--version", "3", "--why", "the night to pass")
	if state != "waiting" {
		t.Errorf("it is %s", state)
	}
	command(t, f.lead, "reply", itoa(q.ID), "No, the weekly one")
	holds(t, "a corrected answer", prints(t, child, 0, "session", "show", id), "No, the weekly one", "of 2 answers")
	holds(t, "a fresh look", prints(t, f.operator, 0, "session", "show", id), id+"  research, waiting, version 4", "Waits: the night to pass", "Asked for by "+f.task+" (executor)",
		"Objective\nCompare the two caches", "Constraints\nNo new library", "Checkpoint\nThe first is measured", "to the requester: Which load?", "Messages to it", "Mind the disk", f.task+"  task", f.side+"  initiative", "engine initiative load "+f.goal)
	stands(t, child, "resume", id, "--version", "4")
	if _, state, _ = stands(t, child, "finish", id, "--version", "5", "The second is better"); state != "completed" {
		t.Errorf("it is %s", state)
	}

	// The lead's next conversation starts from its thread alone.
	last := command(t, f.lead, "updates", f.task).Updates
	holds(t, "the return", last[len(last)-1].Body, "engine session show "+id)
	holds(t, "the answer", prints(t, f.lead, 0, "session", "show", id), "Result\nThe second is better")
	holds(t, "the whole record", prints(t, f.lead, 0, "session", "show", id, "--full"), "Result\nThe second is better", "For\n   "+f.task+"\n   "+f.side+"\n   "+f.goal)
	holds(t, "a message to no one", prints(t, f.lead, 1, "tell", id, "More"), id+" is completed")
}

// Whoever is asked reads the whole question, and what it offers.
func TestAQuestionIsReadWithItsEvidenceAndChoices(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	id, _, _ := stands(t, f.lead, "spawn", "research", "--objective", "Measure")
	child := f.start(t, id)
	why := strings.Repeat("Each has its cost. ", 25) + "The end of the evidence."
	q := command(t, child, "ask", id, "Which should I measure first?", "--why", why, "--choice", "Redis", "--choice", "Memcached", "--recommend", "0").Updates[0]
	holds(t, "the notice", prints(t, f.lead, 0, "updates", f.task), "Redis; Memcached")
	holds(t, "the question", prints(t, f.lead, 0, "session", "show", id), "Which should I measure first?", "The end of the evidence.", "- Redis  (recommended)", "- Memcached\n")
	command(t, f.lead, "reply", itoa(q.ID), "Redis.\n"+strings.Repeat("It matters more. ", 100))
	whole := fmt.Sprintf("updates %s --after %d", id, q.ID-1)
	holds(t, "a long answer", prints(t, child, 0, "session", "show", id), "Redis.\n      It matters more.", "(cut: engine "+whole+" has it whole)")
	holds(t, "the whole answer", prints(t, child, 0, strings.Fields(whole)...), strings.Repeat("It matters more. ", 99))
	tell := command(t, f.lead, "tell", id, strings.Repeat("Go on. ", 200)).Updates[0]
	holds(t, "a long message", prints(t, child, 0, "session", "show", id), fmt.Sprintf("(cut: engine updates %s --after %d has it whole)", id, tell.ID-1))
}

// A spawn says where its work belongs: with its caller, elsewhere or nowhere.
func TestASpawnIsPlacedAsItSays(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	spawn := func(e Env, args ...string) control.Assignment {
		return *command(t, e, append([]string{"session", "spawn", "planning", "--objective", "Plan it", "--json"}, args...)...).Assignment
	}
	for _, c := range []struct {
		args []string
		want string
	}{{nil, f.goal}, {[]string{"--initiative", f.side}, f.side}, {[]string{"--initiative", "none"}, ""}, {[]string{"--initiative="}, ""}} {
		if got := spawn(f.lead, c.args...); got.Initiative != c.want || got.Repo != f.repo || got.Collaborative || got.Role != control.RolePlanning {
			t.Errorf("%v: %+v", c.args, got)
		}
	}
	if got := spawn(f.operator, "--collaborative", "--repo", "owner/demo", "--deliverable", "A plan"); !got.Collaborative || got.Repo != f.repo || got.Deliverable != "A plan" || got.Requester.Kind != "operator" {
		t.Errorf("the operator's: %+v", got)
	}
	command(t, f.operator, "tell", f.task, "Please plan the move of the cache")
	got := spawn(f.lead, "--quote", "plan the move")
	if got.Asked == nil {
		t.Errorf("relayed: %+v", got)
	}
	holds(t, "relayed", prints(t, f.lead, 0, "session", "show", got.ID), "on the operator's own request in update")
	holds(t, "made up", prints(t, f.lead, 1, "session", "spawn", "research", "--objective", "x", "--quote", "go ahead"), "no message of the operator")
}

// dropping is a connection that loses the answer to the first request it
// carries: the server has done what it says it has not.
type dropping struct{ lost atomic.Int32 }

func (d *dropping) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && d.lost.Add(1) == 1 {
		_ = resp.Body.Close()
		return nil, errors.New("connection reset")
	}
	return resp, err
}

// An answer that never arrived is asked for again, and nothing is done twice.
func TestALostAnswerRepeatsNothing(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	losing := func(e Env) Env {
		e.Client = &control.Client{URL: e.Client.URL, Token: e.Client.Token, HTTP: &http.Client{Transport: &dropping{}}}
		return e
	}
	id, _, _ := stands(t, losing(f.lead), "spawn", "research", "--objective", "Find out", "--request-key", "one")
	if again, _, _ := stands(t, f.lead, "spawn", "research", "--objective", "Find out", "--request-key", "one"); again != id {
		t.Errorf("the same spawn made %s and %s", id, again)
	}
	holds(t, "the key for another", prints(t, f.lead, 1, "session", "spawn", "research", "--objective", "Something else", "--request-key", "one"), "already used")
	child := f.start(t, id)
	stands(t, losing(child), "finish", id, "--version", "2", "Found", "--request-key", "end")
	stands(t, child, "finish", id, "--version", "2", "Found", "--request-key", "end")
	returns := 0
	for _, u := range command(t, f.lead, "updates", f.task).Updates {
		if u.Kind == control.KindAssignmentNotice {
			returns++
		}
	}
	if returns != 1 || len(command(t, f.lead, "session", "list", "--json").Assignments) != 1 {
		t.Errorf("%d returns, %s", returns, prints(t, f.lead, 0, "session", "list"))
	}
}

// Long text comes from a file or standard input, and what does not fit says
// where it goes.
func TestLongTextGoesInAndComesOutWhole(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	brief := filepath.Join(t.TempDir(), "brief.md")
	long := strings.Repeat("A line of it.\n", 1000)
	if err := os.WriteFile(brief, []byte(long+"the end of the brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.lead.In = strings.NewReader("The objective,\nfrom standard input")
	id, _, _ := stands(t, f.lead, "spawn", "research", "--objective", "-", "--brief-file", brief)
	short := prints(t, f.lead, 0, "session", "show", id)
	holds(t, "cut", short, "from standard input", "(cut: engine session show "+id+" --full has it whole)")
	if strings.Contains(short, "the end of the brief") {
		t.Error("the bounded view has the whole brief")
	}
	holds(t, "whole", prints(t, f.lead, 0, "session", "show", id, "--full"), "the end of the brief")

	child := f.start(t, id)
	child.In = strings.NewReader(long + "the end of the result")
	stands(t, child, "checkpoint", id, "--version", "2", "--file", brief)
	stands(t, child, "finish", id, "--version", "3", "-")
	holds(t, "the result", prints(t, f.lead, 0, "session", "show", id, "--full"), "the end of the result")
	f.lead.In = strings.NewReader(strings.Repeat("x", control.MaxRepairBody+1))
	holds(t, "too long", prints(t, f.lead, 1, "session", "spawn", "research", "--objective", "x", "--brief-file", "-"), "keep the rest in a file")
}

// A list of many comes in pages, each naming the next.
func TestASessionListNamesItsNextPage(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	var last string
	for i := range 51 {
		last = command(t, f.lead, "session", "spawn", "research", "--objective", fmt.Sprint("Part ", i), "--json").Assignment.ID
	}
	page := prints(t, f.lead, 0, "session", "list", f.task, "--state", "queued")
	_, next, ok := strings.Cut(strings.TrimSpace(page), "More: engine ")
	if !ok || strings.Contains(page, last+" ") {
		t.Fatalf("a first page:\n%s", page)
	}
	if rest := prints(t, f.lead, 0, strings.Fields(next)...); !strings.Contains(rest, last+" ") || strings.Count(rest, "\n") != 1 {
		t.Errorf("%s printed\n%s", next, rest)
	}
	if got := prints(t, f.lead, 0, "session", "list", f.side); got != "No sessions.\n" {
		t.Errorf("of another initiative: %q", got)
	}
}

func TestATreeIsStoppedAndAFailureRetried(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	top, _, _ := stands(t, f.lead, "spawn", "research", "--objective", "Top")
	t1 := f.start(t, top)
	low, _, _ := stands(t, t1, "spawn", "research", "--objective", "Low")
	l1 := f.start(t, low)
	command(t, l1, "ask", low, "Which?")
	holds(t, "a failure without a reason", prints(t, l1, 2, "session", "fail", low, "--version", "2"), "requires --why")
	_, _, version := stands(t, l1, "fail", low, "--version", "2", "--why", "No network")
	holds(t, "the parent's view", prints(t, t1, 0, "session", "show", top), low+"  failed", "No network")
	if _, state, _ := stands(t, t1, "retry", low, "--version", version); state != "queued" {
		t.Errorf("retried, it is %s", state)
	}
	if f.start(t, low).Client.Token == l1.Client.Token {
		t.Error("the same attempt")
	}
	holds(t, "a stop without a reason", prints(t, f.lead, 1, "session", "stop", top, "--tree"), "--why")
	holds(t, "a tree", prints(t, f.lead, 0, "session", "stop", top, "--tree", "--why", "Enough"), low+" is stopped", top+" is stopped")

	// A child goes on without its parent, and is told who can still answer.
	over, _, _ := stands(t, f.lead, "spawn", "research", "--objective", "Over")
	o := f.start(t, over)
	left, _, _ := stands(t, o, "spawn", "research", "--objective", "Left")
	l := f.start(t, left)
	command(t, l, "ask", left, "Which?")
	stands(t, o, "finish", over, "--version", "2", "Done")
	holds(t, "left", prints(t, l, 0, "session", "show", left), left+"  research, running", "no requester is left to answer it")
}

func TestAnAttachJoinsTheSessionsWindow(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	writeHostsTOML(t, f.operator.Home, keptHosts)
	if err := os.WriteFile(filepath.Join(hosts.ConfigDir(f.operator.Home), "host"), []byte("box\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, _, _ := stands(t, f.lead, "spawn", "research", "--objective", "Look")
	holds(t, "queued", prints(t, f.operator, 1, "session", "attach", id), id+" is queued and has no window")
	f.start(t, id)
	at := command(t, f.operator, "session", "show", id, "--full", "--json").Attempts[0]
	if err := f.svc.Started(at.ID, "@9", "", ""); err != nil {
		t.Fatal(err)
	}
	var ran []string
	f.operator.Attach = func(args []string) error { ran = args; return nil }
	for _, args := range [][]string{{"session", "attach", id}, {"attach", strings.ToUpper(id)}} {
		ran = nil
		prints(t, f.operator, 0, args...)
		if !strings.Contains(strings.Join(ran, " "), "=engine:@9") {
			t.Errorf("%v ran %q", args, ran)
		}
	}
}

// Evidence goes through the commands of an initiative's files, with their check
// of the version it was made from.
func TestASessionKeepsFiles(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	id, _, _ := stands(t, f.lead, "spawn", "research", "--objective", "Look", "--initiative", "none")
	put := func(code int, text string, args ...string) string {
		f.lead.In = strings.NewReader(text)
		return prints(t, f.lead, code, append([]string{"session", "file", "put", id, "raw.csv"}, args...)...)
	}
	put(0, "1,2\n", "--about", "The raw numbers")
	put(0, "1,2\n3,4\n", "--version", "1")
	holds(t, "over another's", put(1, "5,6\n", "--version", "1"), "at version 2", "+ 3,4")
	holds(t, "listed", prints(t, f.lead, 0, "session", "show", id), "raw.csv  v2  The raw numbers")
	if got := prints(t, f.operator, 0, "session", "file", "get", id, "raw.csv"); !strings.HasPrefix(got, "1,2\n3,4\n") {
		t.Errorf("it holds %q", got)
	}
}

func TestASessionCommandThatSaysTooLittle(t *testing.T) {
	t.Parallel()
	f := newFocused(t)
	for _, args := range [][]string{{}, {"open"}, {"spawn"}, {"spawn", "research"}, {"spawn", "research", "more", "--objective", "x"}, {"spawn", "research", "--objective", "-", "--brief-file", "-"},
		{"show"}, {"show", "s1", "--request-key", "k"}, {"list", "--after", "5"}, {"wait", "s1", "--version", "1"}, {"resume", "s1", "more", "--version", "1"}, {"finish", "s1", "--version", "1"},
		{"finish", "s1", "x", "--file", "y", "--version", "1"}, {"finish", "s1", "-", "--version", "1"}, {"retry", "s1"}, {"retry", "s1", "--version", "0"}, {"stop", "s1", "--for", "s2"}} {
		holds(t, strings.Join(args, " "), prints(t, f.lead, 2, append([]string{"session"}, args...)...), "usage: engine session spawn")
	}
	for args, want := range map[string]string{"file put": "engine session: a session is required", "file put s1": "engine session: a file name is required"} {
		holds(t, args, prints(t, f.lead, 2, append([]string{"session"}, strings.Fields(args)...)...), want, "usage: engine session spawn")
	}
	holds(t, "help", prints(t, f.lead, 0, "session", "--help"), "engine session wait")
	for _, args := range [][]string{{"session", "spawn", "research", "--objective", "x", "--brief-file", "/none"}, {"session", "checkpoint", "s1", "--version", "1", "--file", "/none"}} {
		holds(t, strings.Join(args, " "), prints(t, f.lead, 2, args...), "no such file")
	}
	holds(t, "one there is not", prints(t, f.operator, 1, "session", "show", "s9"), "unknown assignment s9")
	holds(t, "an attach of it", prints(t, f.operator, 1, "session", "attach", "s9"), "unknown assignment s9")
}

// A server that does not serve sessions says so, and a start leaves nothing.
func TestSessionsStayOffUntilTheServerServesThem(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	for _, args := range [][]string{{"spawn", "research", "--objective", "x"}, {"list"}, {"show", "s1"}} {
		holds(t, args[0], prints(t, e, 1, append([]string{"session"}, args...)...), "this server does not serve focused sessions")
	}
}
