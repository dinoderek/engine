package gatecmd

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/gatewrite"
	"github.com/dinoderek/engine/internal/session"
)

// keepRecord keeps a valid record of repo's run that started at started,
// built in worktree, and returns its run ID.
func (g *recordRig) keepRecord(started time.Time, repo, worktree string) string {
	g.t.Helper()
	run := gatewrite.RunID(started, "mac", worktree)
	data, err := gate.Encode(gate.Record{Run: gate.Run{Run: run, Repo: repo, Host: "mac", Writer: "w", Started: started, Result: gate.Pass}})
	if err == nil {
		err = gatewrite.UnsentIn(filepath.Join(g.data, "engine")).Keep(run, worktree, data)
	}
	if err != nil {
		g.t.Fatal(err)
	}
	return run
}

// sessionRig is a rig inside an engine session that spawned at 20:10 in
// the rig's worktree, its credential in the environment the session
// exports.
func sessionRig(t *testing.T) *recordRig {
	g := newRecordRig(t, adopted())
	dir, err := session.RunDir(g.home, "demo-7-20261219T201000Z")
	if err == nil {
		err = session.WriteRecord(dir, session.Record{RunID: "demo-7-20261219T201000Z", Worktree: g.root, Spawned: time.Date(2026, 12, 19, 20, 10, 0, 0, time.UTC)})
	}
	if err != nil {
		t.Fatal(err)
	}
	g.vars["ENGINE_SERVER_TOKEN_FILE"], g.vars[session.RunDirVar], g.vars["ENGINE_ATTEMPT_ID"] = filepath.Join(dir, "server-token"), dir, "a7"
	return g
}

func (g *recordRig) sentRuns() []string {
	var out []string
	for _, rec := range g.submitted() {
		out = append(out, rec.Run.Run)
	}
	return out
}

// With a session's credential, only its own run's unsent records are sent:
// never another worktree's, another repo's or an earlier attempt's, which
// the server would store under this attempt or refuse.
func TestRecordInASessionSendsOnlyItsOwnUnsentRecords(t *testing.T) {
	t.Parallel()
	g := sessionRig(t)
	at := func(m int) time.Time { return time.Date(2026, 12, 19, 20, m, 0, 0, time.UTC) }
	own := g.keepRecord(at(12), "owner/demo", g.root)
	others := []string{g.keepRecord(at(5), "owner/demo", g.root), g.keepRecord(at(13), "owner/demo", t.TempDir()),
		g.keepRecord(at(14), "owner/other", t.TempDir())}
	code, out, errOut := g.record()
	sent := g.sentRuns()
	if code != 0 || errOut != "" || len(sent) != 2 || sent[0] != own || !strings.HasSuffix(out, "; 1 unsent run(s) sent first\n") {
		t.Fatalf("exit %d, stdout %q, stderr %q, sent %v", code, out, errOut, sent)
	}
	slices.Sort(others)
	if left := g.unsent(); !slices.Equal(left, others) {
		t.Errorf("left %v, want %v", left, others)
	}
}

// A refusal of the credential keeps every record: a 403 of a session's
// credential, which may have ended, and a 401 of any.
func TestRecordKeepsRecordsWhenTheCredentialIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		rig    func(*testing.T) *recordRig
		status int
	}{{"session 403", sessionRig, http.StatusForbidden}, {"operator 401", func(t *testing.T) *recordRig { return newRecordRig(t, adopted()) }, http.StatusUnauthorized}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := c.rig(t)
			old := g.keepRecord(time.Date(2026, 12, 19, 20, 12, 0, 0, time.UTC), "owner/demo", g.root)
			g.reply = replyStatus(c.status)
			code, out, errOut := g.record()
			if left := g.unsent(); code != 0 || out != "" || len(left) != 2 || !slices.Contains(left, old) || len(g.submitted()) != 1 ||
				!strings.Contains(errOut, "did not take the runs before it") {
				t.Errorf("exit %d, stdout %q, stderr %q, left %v, %d sent", code, out, errOut, left, len(g.submitted()))
			}
		})
	}
}

// An unsent record the server takes too long for is kept, and the run's
// own record is still sent; a second timeout ends the resending.
func TestRecordGoesOnPastAnUnsentRecordThatTimesOut(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, adopted())
	slow := []string{g.keepRecord(time.Date(2026, 12, 19, 19, 0, 0, 0, time.UTC), "owner/demo", g.root),
		g.keepRecord(time.Date(2026, 12, 19, 19, 1, 0, 0, time.UTC), "owner/demo", g.root)}
	later := g.keepRecord(time.Date(2026, 12, 19, 19, 2, 0, 0, time.UTC), "owner/demo", g.root)
	steady := replyWith(control.StoredGateRun{Judgement: &gate.Judgement{Baseline: 5}})
	g.reply = func(w http.ResponseWriter, r *http.Request) {
		if req := readRequest(r); strings.Contains(req, slow[0]) || strings.Contains(req, slow[1]) {
			<-r.Context().Done()
			return
		}
		steady(w, r)
	}
	code, out, errOut := g.recordWithTimeouts()
	if sent := g.sentRuns(); len(sent) != 3 || !slices.Equal(sent[:2], slow) || !strings.HasPrefix(sent[2], "20261219T201500Z-") {
		t.Errorf("want just the two slow runs followed by the current run, sent %v", sent)
	}
	if left := g.unsent(); code != 0 || !strings.HasPrefix(out, "gate run 20261219T201500Z-") || !slices.Equal(left, append(slow, later)) ||
		strings.Count(errOut, "took too long") != 2 {
		t.Errorf("exit %d, stdout %q, stderr %q, left %v", code, out, errOut, left)
	}
}

// An operator who gives the CLI its credential by ENGINE_SERVER_TOKEN_FILE
// is no session: every unsent record on the host is resent.
func TestRecordOutsideASessionResendsEveryUnsentRecord(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, adopted())
	g.vars["ENGINE_SERVER_TOKEN_FILE"] = filepath.Join(t.TempDir(), "token")
	at := func(m int) time.Time { return time.Date(2026, 12, 19, 20, m, 0, 0, time.UTC) }
	kept := []string{g.keepRecord(at(5), "owner/demo", g.root), g.keepRecord(at(6), "owner/other", t.TempDir())}
	code, out, errOut := g.record()
	if sent := g.sentRuns(); code != 0 || errOut != "" || len(sent) != 3 || !slices.Equal(sent[:2], kept) || len(g.unsent()) != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q, sent %v", code, out, errOut, sent)
	}
}

// A session resends nothing from a checkout that is not its run's
// worktree, nor when its run is not known; the run directory's credential
// resends only what was built after the run spawned.
func TestRecordInASessionResendsOnlyFromItsOwnWorktree(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return time.Date(2026, 12, 19, 20, m, 0, 0, time.UTC) }
	g := sessionRig(t)
	elsewhere := t.TempDir()
	writeFile(t, filepath.Join(elsewhere, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(elsewhere, ".test-ai-results", "summary.md"), recordSummary)
	g.keepRecord(at(12), "owner/demo", elsewhere)
	g.env.Dir = elsewhere
	if code, _, errOut := g.record(); code != 0 || errOut != "" || len(g.sentRuns()) != 1 || len(g.unsent()) != 1 {
		t.Errorf("another checkout: exit %d, stderr %q, sent %v", code, errOut, g.sentRuns())
	}

	g = newRecordRig(t, adopted())
	url := g.vars["ENGINE_SERVER_URL"]
	delete(g.vars, "ENGINE_SERVER_URL")
	dir, err := session.RunDir(g.home, "demo-7-20261219T201000Z")
	if err == nil {
		err = session.WriteRecord(dir, session.Record{RunID: "demo-7-20261219T201000Z", Worktree: g.root, Spawned: at(10)})
	}
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "server-session.json"), `{"URL":"`+url+`","Attempt":"a7"}`)
	writeFile(t, filepath.Join(dir, "server-token"), strings.Repeat("s", 64)+"\n")
	before, after := g.keepRecord(at(5), "owner/demo", g.root), g.keepRecord(at(12), "owner/demo", g.root)
	code, _, errOut := g.record()
	if sent := g.sentRuns(); code != 0 || errOut != "" || len(sent) != 2 || sent[0] != after || !slices.Equal(g.unsent(), []string{before}) {
		t.Errorf("the run directory's credential: exit %d, stderr %q, sent %v, left %v", code, errOut, sent, g.unsent())
	}
}

// Resending goes on past a 500, which may be the record's own, and stops
// at a 502, 503 or 504, as for a server that cannot be reached. The client
// tries each 5xx twice.
func TestRecordStopsResendingWhenAProxyCannotReachTheServer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		status    int
		sent      int
		untouched bool
	}{{http.StatusInternalServerError, 6, false}, {http.StatusBadGateway, 2, true}, {http.StatusServiceUnavailable, 2, true}, {http.StatusGatewayTimeout, 2, true}} {
		g := newRecordRig(t, adopted())
		g.keepRecord(time.Date(2026, 12, 19, 19, 0, 0, 0, time.UTC), "owner/demo", g.root)
		g.keepRecord(time.Date(2026, 12, 19, 19, 1, 0, 0, time.UTC), "owner/demo", g.root)
		g.reply = replyStatus(c.status)
		code, _, errOut := g.record()
		failed := strings.Count(errOut, "the server failed on unsent run")
		if n := len(g.submitted()); code != 0 || n != c.sent || len(g.unsent()) != 3 || strings.Contains(errOut, "did not take the runs before it") != c.untouched ||
			(failed == 2) == c.untouched {
			t.Errorf("%d: exit %d, %d sent, kept %v, stderr %q", c.status, code, n, g.unsent(), errOut)
		}
	}
}

// A session whose environment names no server sends with its run
// directory's credential, and never with the operator's.
func TestRecordInASessionWithNoServerSetUsesItsRunDirectory(t *testing.T) {
	t.Parallel()
	g := sessionRig(t)
	url := g.vars["ENGINE_SERVER_URL"]
	delete(g.vars, "ENGINE_SERVER_URL")
	g.env.Connect = func() (control.Client, error) {
		t.Error("the operator's credential was asked for")
		return control.Client{}, nil
	}
	if code, _, errOut := g.record(); code != 0 || !strings.Contains(errOut, "the session names no server") || len(g.unsent()) != 1 {
		t.Errorf("no server session: exit %d, stderr %q, kept %v", code, errOut, g.unsent())
	}
	dir := g.vars[session.RunDirVar]
	writeFile(t, filepath.Join(dir, "server-session.json"), `{"URL":"`+url+`","Attempt":"a7"}`)
	writeFile(t, filepath.Join(dir, "server-token"), strings.Repeat("s", 64)+"\n")
	code, out, errOut := g.record()
	if code != 0 || errOut != "" || !strings.Contains(out, "1 unsent run(s) sent first") || g.authors[len(g.authors)-1] != "Bearer "+strings.Repeat("s", 64) {
		t.Errorf("exit %d, stdout %q, stderr %q, sent as %v", code, out, errOut, g.authors)
	}
}

// One engine gate record resends at most MaxResend unsent records, the
// oldest, and leaves the rest for the next.
func TestRecordResendsAtMostMaxResend(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, adopted())
	for i := range MaxResend + 2 {
		g.keepRecord(time.Date(2026, 12, 19, 19, 0, i, 0, time.UTC), "owner/demo", g.root)
	}
	code, out, errOut := g.record()
	if left := g.unsent(); code != 0 || errOut != "" || len(g.submitted()) != MaxResend+1 || len(left) != 2 || !strings.HasPrefix(left[0], "20261219T190020Z-") {
		t.Errorf("exit %d, stdout %q, stderr %q, left %v", code, out, errOut, left)
	}
}

// A server message over several lines still makes one warning line.
func TestRecordWarnsOnOneLine(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, adopted())
	g.reply = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"line 1\nline 2\r\nline 3"}`))
	}
	if code, _, errOut := g.record(); code != 0 || !strings.HasSuffix(errOut, "line 1 line 2 line 3\n") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}
