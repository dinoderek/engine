package recovery

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRedactRemovesCredentials(t *testing.T) {
	cases := []struct{ name, in, secret string }{
		{"github token", "push failed: ghp_" + strings.Repeat("A1", 18), "ghp_"},
		{"github pat", "github_pat_" + strings.Repeat("b2", 15) + " rejected", "github_pat_"},
		{"anthropic key", "key sk-ant-api03-" + strings.Repeat("x", 30), "sk-ant"},
		{"openai key", "OPENAI sk-proj" + strings.Repeat("Q", 30), "sk-proj"},
		{"aws key", "aws AKIAABCDEFGHIJKLMNOP done", "AKIAABCDEFGHIJKLMNOP"},
		{"slack token", "xoxb-1234567890-abcdefghij", "xoxb-"},
		{"telegram token", "bot 123456789:" + strings.Repeat("Z", 35), ":ZZZZ"},
		{"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTYifQ.c2lnbmF0dXJlXzEyMw", "eyJ"},
		{"bearer header", "Authorization: Bearer abcdefghijklmnop0123", "abcdefghijklmnop0123"},
		{"env assignment", "ENGINE_TOKEN=s3cr3tvalue next", "s3cr3tvalue"},
		{"json key", `{"api_key": "hunter2hunter2"}`, "hunter2"},
		{"password", "password: correct-horse", "correct-horse"},
		{"quoted password", `password = "correct horse battery"`, "horse battery"},
		{"quoted json value", `{"password": "a b c"}`, " b c"},
		{"escaped quote", `{"password": "a\"b c"}`, "b c"},
		{"single-quoted option", "app --token 'abc def ghi'", "def ghi"},
		{"gitlab token", "using glpat-abcdefghijklmnopqrst now", "glpat-"},
		{"password option", "mysql --password hunter2xyz -h db", "hunter2xyz"},
		{"token option", "gh auth login --with-token=abcdefgh1234", "abcdefgh1234"},
		{"url credentials", "fetch https://user:hunter2hunter2@github.com/x.git", "hunter2hunter2"},
		{"oauth url", "remote https://oauth2:glpat-abcdefghij@gitlab.com/x", "glpat-abcdefghij"},
		{"private key", "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXk\n-----END OPENSSH PRIVATE KEY-----", "b3BlbnNzaC1rZXk"},
		{"key tail", "AAAB3NzaC1yc2EAAAADAQAB\nQ29udGludWVk\n-----END RSA PRIVATE KEY-----\n$ ls", "Q29udGludWVk"},
		{"unterminated key", "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA", "MIIEpAIBAAKCAQEA"},
		{"key file", "reading /home/dino/.config/anthropic-api-key failed", "anthropic-api-key"},
		{"home key file", "cat ~/.config/openai-api-key", "openai-api-key"},
		{"ssh key", "using $HOME/.ssh/id_ed25519", "id_ed25519"},
		{"token file", "ENGINE_SERVER_TOKEN_FILE is /run/engine/attempt.token", "attempt.token"},
		{"netrc", "found /root/.netrc", ".netrc"},
		{"pem", "load /etc/ssl/private/server.pem", "server.pem"},
	}
	for _, c := range cases {
		got := Redact(c.in)
		if strings.Contains(got, c.secret) || !strings.Contains(got, Redacted) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

func TestRedactKeepsOrdinaryEvidence(t *testing.T) {
	for _, s := range []string{
		"head 3f6c1a2b9d8e7f60514233a9b8c7d6e5f4a3b2c1 checks pending",
		"task-runner exited 137 after 4m; branch engine/p1-t7",
		"/home/dino/work/engine/internal/reconcile/view.go:12",
		"waiting for input: permission to run go test",
	} {
		if got := Redact(s); got != s {
			t.Errorf("%q became %q", s, got)
		}
	}
}

func TestClipBoundsAndMarks(t *testing.T) {
	long := strings.Repeat("é", 400) // 800 bytes
	head, tail := Clip(long, 100), ClipTail(long, 100)
	for _, s := range []string{head, tail} {
		if len(s) > 100 || !utf8.ValidString(s) || !strings.Contains(s, Cut) {
			t.Errorf("%d bytes, %q", len(s), s)
		}
	}
	if !strings.HasPrefix(head, "é") || !strings.HasSuffix(tail, "é") || !strings.HasPrefix(tail, Cut) {
		t.Errorf("head %q, tail %q", head, tail)
	}
	if odd := Clip(long, 101); len(odd) > 101 || !utf8.ValidString(odd) {
		t.Errorf("odd cut %q", odd)
	}
	if Clip("short", 100) != "short" || ClipTail("short", 100) != "short" {
		t.Error("short text changed")
	}
	if got := ClipTail("x ghp_"+strings.Repeat("a", 40), 100); strings.Contains(got, "ghp_") {
		t.Errorf("clipping skipped redaction: %q", got)
	}
}

func TestBoundedCutsFieldsAndLists(t *testing.T) {
	b := bundle(Session, auto())
	b.Incident.Summary = strings.Repeat("s", 5000)
	b.Sessions[0].Untrusted = SessionText{Screen: "old\n" + strings.Repeat("l", 9000) + "\nnewest line", PaneTail: strings.Repeat("p", 100)}
	b.Updates = nil
	for i := range 30 {
		b.Updates = append(b.Updates, UpdateEv{Ref: fmt.Sprintf("update:%d", i), ID: i, Untrusted: strings.Repeat("u", 900)})
	}
	got := b.Bounded()
	switch {
	case len(got.Incident.Summary) > maxSummaryText:
		t.Errorf("summary %d bytes", len(got.Incident.Summary))
	case len(got.Sessions[0].Untrusted.Screen) > maxLogText || !strings.HasSuffix(got.Sessions[0].Untrusted.Screen, "newest line"):
		t.Errorf("screen %d bytes", len(got.Sessions[0].Untrusted.Screen))
	case len(got.Updates) != maxUpdates || got.Updates[0].ID != 10 || len(got.Updates[0].Untrusted) > maxUpdateText:
		t.Errorf("updates %d from %d", len(got.Updates), got.Updates[0].ID)
	case !strings.Contains(strings.Join(got.Cut, ","), "updates"):
		t.Errorf("cut %v", got.Cut)
	}
	if len(b.Updates) != 30 || len(b.Incident.Summary) != 5000 {
		t.Error("Bounded changed its receiver's lists")
	}
	if got.size() > MaxBundleBytes {
		t.Errorf("%d bytes", got.size())
	}
}

// A dispatch's host text, a refusal or a wait, reaches a diagnostician
// redacted and cut; the receiver keeps its own.
func TestBoundedRedactsAndCutsTheDispatch(t *testing.T) {
	text := "refused: ghp_" + strings.Repeat("A1", 18) + " " + strings.Repeat("r", 900)
	b := Bundle{Items: []ItemEv{{Ref: "item:t1", Dispatch: &DispatchEv{Refusals: 3, Untrusted: text}}}}
	got := b.Bounded().Items[0].Dispatch
	if strings.Contains(got.Untrusted, "ghp_") || len(got.Untrusted) > maxNoteText || got.Refusals != 3 {
		t.Errorf("dispatch %d bytes: %.80q", len(got.Untrusted), got.Untrusted)
	}
	if b.Items[0].Dispatch.Untrusted != text {
		t.Error("Bounded changed its receiver's dispatch")
	}
}

// A done item's cleanup text, its report and release error, and its
// worktree path reach a diagnostician redacted and cut, its orphans
// bounded; the receiver keeps its own.
func TestBoundedRedactsAndCutsTheCleanup(t *testing.T) {
	text := "latest release error: ghp_" + strings.Repeat("A1", 18) + " " + strings.Repeat("r", 900)
	orphans := make([]string, maxEntries+4)
	b := Bundle{Items: []ItemEv{{Ref: "item:t1", Cleanup: &CleanupEv{Cleaned: true, Worktree: "/w/" + strings.Repeat("d", 900), Orphans: orphans, Untrusted: text}}}}
	got := b.Bounded().Items[0].Cleanup
	if strings.Contains(got.Untrusted, "ghp_") || len(got.Untrusted) > maxNoteText || len(got.Worktree) > maxNoteText || len(got.Orphans) != maxEntries || !got.Cleaned {
		t.Errorf("cleanup %d bytes, worktree %d, %d orphans: %.80q", len(got.Untrusted), len(got.Worktree), len(got.Orphans), got.Untrusted)
	}
	if b.Items[0].Cleanup.Untrusted != text || len(b.Items[0].Cleanup.Orphans) != maxEntries+4 {
		t.Error("Bounded changed its receiver's cleanup")
	}
}

func TestBoundedFitsTheWholeBundle(t *testing.T) {
	b := bundle(Host, auto())
	b.Sessions, b.Updates, b.Results = nil, nil, nil
	for i := range maxEntries {
		b.Sessions = append(b.Sessions, SessionEv{Ref: fmt.Sprintf("session:t%d", i),
			Untrusted: SessionText{Screen: strings.Repeat("s", 4200), PaneTail: strings.Repeat("p", 4200), Denial: strings.Repeat("d", 900)}})
	}
	for i := range maxUpdates {
		b.Updates = append(b.Updates, UpdateEv{Ref: fmt.Sprintf("update:%d", i), Untrusted: strings.Repeat("u", 900)})
	}
	for i := range maxResults {
		b.Results = append(b.Results, ProbeResult{Ref: fmt.Sprintf("probe:%d", i), Untrusted: strings.Repeat("r", 3000)})
	}
	b.Items, b.Hosts = nil, nil
	for i := range maxEntries {
		b.Items = append(b.Items, ItemEv{Ref: fmt.Sprintf("item:t%d", i), Title: strings.Repeat("t", 900), EndedFor: strings.Repeat("e", 900),
			Untrusted: strings.Repeat("x", 5000)})
		b.Hosts = append(b.Hosts, HostEv{Ref: fmt.Sprintf("host:h%d", i), Untrusted: strings.Repeat("h", 900)})
	}
	for range maxRefsEv {
		b.Incident.Refs = append(b.Incident.Refs, strings.Repeat("r", 900))
		b.Incident.Rounds = append(b.Incident.Rounds, strings.Repeat("o", 900))
		b.Incident.Actions = append(b.Incident.Actions, ActionEv{Result: strings.Repeat("a", 900)})
	}
	b.Incident.Summary = strings.Repeat("s", 9000)
	got := b.Bounded()
	data, _ := json.Marshal(got)
	if len(data) > MaxBundleBytes {
		t.Fatalf("%d bytes, cut %v", len(data), got.Cut)
	}
	cut := strings.Join(got.Cut, ",")
	for _, want := range []string{"logs to 256 bytes", "oldest updates", "oldest probe results", "session text", "earlier actions"} {
		if !strings.Contains(cut, want) {
			t.Errorf("cut %v lacks %q", got.Cut, want)
		}
	}
	if len(got.Updates) != minUpdates {
		t.Errorf("%d updates kept", len(got.Updates))
	}
}

func TestBoundedNeverExceedsTheBoundNearIt(t *testing.T) {
	base := bundle(Host, auto())
	for i := range maxUpdates {
		base.Updates = append(base.Updates, UpdateEv{Ref: fmt.Sprintf("update:%d", i), Untrusted: strings.Repeat("u", 590)})
	}
	// Redaction is slow under the race detector: clip once, then fit
	// bundles whose size sweeps, byte by byte, past the bound, and past
	// it again by about one update, where the first update is dropped and
	// what notes the drop must still fit.
	base = base.clipped()
	over, update := MaxBundleBytes-base.size(), sizeOf(base.Updates[0])
	dropped := 0
	for pad := over - 50; pad < over+update+50; pad++ {
		if pad == over+50 {
			pad = over + update - 100
		}
		b := base
		b.Incident.Refs = []string{strings.Repeat("p", pad)}
		got := b.fit()
		if n := got.size(); n > MaxBundleBytes {
			t.Fatalf("pad %d: %d bytes, cut %v", pad, n, got.Cut)
		}
		if len(got.Updates) < len(base.Updates) {
			dropped++
		}
	}
	if dropped == 0 {
		t.Fatal("no padding reached the bound")
	}
}

func TestBoundedEmptiesEscapedTextToFit(t *testing.T) {
	b := bundle(Host, auto())
	b.Incident.Summary = strings.Repeat("<", 1990)
	b.Updates = nil
	for i := range maxUpdates {
		b.Updates = append(b.Updates, UpdateEv{Ref: fmt.Sprintf("update:%d", i), Untrusted: strings.Repeat(">", 590)})
	}
	for i := range maxEntries {
		b.Items = append(b.Items, ItemEv{Ref: fmt.Sprintf("item:x%d", i), Title: strings.Repeat("<", 190), Untrusted: strings.Repeat("&", 5000)})
		b.Hosts = append(b.Hosts, HostEv{Ref: fmt.Sprintf("host:h%d", i), Untrusted: strings.Repeat("&", 290)})
	}
	got := b.Bounded()
	if n := got.size(); n > MaxBundleBytes {
		t.Fatalf("%d bytes, cut %v", n, got.Cut)
	}
	cut := strings.Join(got.Cut, ",")
	for _, want := range []string{"attempt logs", "host text", "update bodies"} {
		if !strings.Contains(cut, want) {
			t.Errorf("cut %v lacks %q", got.Cut, want)
		}
	}
	if b.Updates[0].Untrusted == "" || b.Hosts[1].Untrusted == "" {
		t.Errorf("Bounded emptied its receiver's text: %d %d", len(b.Updates[0].Untrusted), len(b.Hosts[1].Untrusted))
	}
}
