package ghrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeGH answers each call with reply, recording its arguments.
type fakeGH struct {
	mu    sync.Mutex
	calls [][]string
	reply func(ctx context.Context) ([]byte, error)
}

func (f *fakeGH) run(ctx context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, args)
	f.mu.Unlock()
	return f.reply(ctx)
}

func answer(out string, err error) func(context.Context) ([]byte, error) {
	return func(context.Context) ([]byte, error) { return []byte(out), err }
}

var epoch = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// gh's answer is the branch, with gh as its source; a failure, a timeout
// and output that is not a branch are each an error naming the slug.
func TestResolveAsksGH(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, want, err string
		reply           func(context.Context) ([]byte, error)
	}{
		{name: "a non-main branch", want: "trunk", reply: answer(`{"defaultBranchRef":{"name":"trunk"}}`+"\n", nil)},
		{name: "a failure", err: "gh repo view owner/demo: exit status 1: HTTP 404", reply: answer("", errors.New("exit status 1: HTTP 404"))},
		{name: "a timeout", err: "gh repo view owner/demo: no answer within 1ms", reply: func(ctx context.Context) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}},
		{name: "malformed output", err: "the reply is not gh's JSON", reply: answer("not json", nil)},
		{name: "no branch", err: "the reply names no default branch", reply: answer(`{"defaultBranchRef":null}`, nil)},
		{name: "an empty branch", err: "the reply names no default branch", reply: answer(`{"defaultBranchRef":{"name":""}}`, nil)},
		{name: "an unprintable branch", err: "is not a branch name", reply: answer(`{"defaultBranchRef":{"name":"a b"}}`, nil)},
		{name: "an overlong branch", err: "is not a branch name", reply: answer(`{"defaultBranchRef":{"name":"`+strings.Repeat("b", 1025)+`"}}`, nil)},
	} {
		gh := &fakeGH{reply: c.reply}
		r := New(gh.run, func() time.Time { return epoch })
		if c.name == "a timeout" { // the others must not depend on how fast the machine is
			r.timeout = time.Millisecond
		}
		got, err := r.Resolve(context.Background(), "owner/demo", "")
		switch {
		case c.err == "" && (err != nil || got != Branch{Name: c.want, Source: SourceGH}):
			t.Errorf("%s: %+v, %v", c.name, got, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err) || got != Branch{}):
			t.Errorf("%s: %+v, %v; want an error with %q", c.name, got, err, c.err)
		}
		if want := [][]string{{"repo", "view", "owner/demo", "--json", "defaultBranchRef"}}; !slices.EqualFunc(gh.calls, want, slices.Equal) {
			t.Errorf("%s: gh ran %q, want %q", c.name, gh.calls, want)
		}
	}
}

// The cache serves a repeat call for the same slug until it is CacheFor
// old; a failure is never cached, and each slug is its own entry.
func TestResolveCachesEachSlug(t *testing.T) {
	t.Parallel()
	now := epoch
	gh := &fakeGH{reply: answer(`{"defaultBranchRef":{"name":"trunk"}}`, nil)}
	r := New(gh.run, func() time.Time { return now })
	resolve := func(slug string) Branch {
		t.Helper()
		b, err := r.Resolve(context.Background(), slug, "")
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	resolve("owner/demo")
	now = now.Add(CacheFor - time.Second)
	if b := resolve("owner/demo"); b.Name != "trunk" || len(gh.calls) != 1 {
		t.Errorf("a repeat call: %+v after %d gh calls, want the cached branch", b, len(gh.calls))
	}
	resolve("owner/other")
	now = now.Add(time.Second)
	resolve("owner/demo")
	if len(gh.calls) != 3 {
		t.Errorf("gh ran %d times, want 3: one a slug, and again once the entry is CacheFor old", len(gh.calls))
	}
	now = now.Add(-time.Hour)
	resolve("owner/demo")
	if len(gh.calls) != 4 {
		t.Errorf("a clock that went back still served the cache: %d gh calls", len(gh.calls))
	}
	gh.reply = answer("", errors.New("offline"))
	failing := New(gh.run, func() time.Time { return now })
	for range 2 {
		if _, err := failing.Resolve(context.Background(), "owner/demo", ""); err == nil {
			t.Fatal("a failing gh resolved a branch")
		}
	}
	if len(gh.calls) != 6 {
		t.Errorf("a failure was cached: %d gh calls, want 6", len(gh.calls))
	}
}

// An override is the branch, from --default-branch, without gh; an invalid
// slug never reaches gh.
func TestResolveSkipsGH(t *testing.T) {
	t.Parallel()
	gh := &fakeGH{reply: answer(`{"defaultBranchRef":{"name":"trunk"}}`, nil)}
	r := New(gh.run, time.Now)
	if b, err := r.Resolve(context.Background(), "owner/demo", "release"); err != nil || b != (Branch{Name: "release", Source: SourceOverride}) {
		t.Errorf("an override: %+v, %v", b, err)
	}
	for _, slug := range []string{"", "demo", "owner/", "/demo", "-owner/demo", "owner/demo/x", "owner/..", "owner/.", "own er/demo",
		"owner/de;mo", strings.Repeat("o", 40) + "/demo", "owner/" + strings.Repeat("d", 101), "ówner/demo"} {
		if b, err := r.Resolve(context.Background(), slug, ""); err == nil || b != (Branch{}) {
			t.Errorf("slug %q: %+v, %v", slug, b, err)
		}
	}
	if len(gh.calls) != 0 {
		t.Errorf("gh ran %q", gh.calls)
	}
	for _, slug := range []string{"owner/demo", "o-w-n/a.b_c-d", "O1/x"} {
		if !ValidSlug(slug) {
			t.Errorf("%q is a valid slug", slug)
		}
	}
}

// Command runs the program, answering its standard output and explaining a
// failure with its standard error, with gh's prompts and update notices
// off.
func TestCommandRunsTheProgram(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gh := filepath.Join(dir, "gh")
	script := "#!/bin/sh\necho \"$GH_PROMPT_DISABLED$GH_NO_UPDATE_NOTIFIER $*\"\necho noise >&2\n[ \"$1\" = fail ] && exit 3\nexit 0\n"
	syscall.ForkLock.RLock()
	err := os.WriteFile(gh, []byte(script), 0o700)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	out, err := Command(gh)(context.Background(), "repo", "view")
	if err != nil || string(out) != "11 repo view\n" {
		t.Errorf("%q, %v", out, err)
	}
	if _, err = Command(gh)(context.Background(), "fail"); err == nil || !strings.Contains(err.Error(), "exit status 3: noise") {
		t.Errorf("a failure: %v", err)
	}
}

// waitingCtx signals waiting once Resolve first asks for its Done channel,
// which it does only while it waits on a gh call under way.
type waitingCtx struct {
	context.Context
	once    sync.Once
	waiting chan<- struct{}
}

func (c *waitingCtx) Done() <-chan struct{} {
	c.once.Do(func() { c.waiting <- struct{}{} })
	return c.Context.Done()
}

// Concurrent calls for one slug share one gh, which no cache stands in
// for; a caller whose context ends stops waiting, and the others still get
// gh's answer.
func TestResolveSharesOneGHAcrossConcurrentCalls(t *testing.T) {
	t.Parallel()
	release, waiting := make(chan struct{}), make(chan struct{}, 3)
	gh := &fakeGH{reply: func(context.Context) ([]byte, error) {
		<-release
		return []byte(`{"defaultBranchRef":{"name":"trunk"}}`), nil
	}}
	r := New(gh.run, func() time.Time { return epoch })
	r.ttl = 0
	results := make(chan Branch, 3)
	for range 3 {
		go func() {
			b, err := r.Resolve(&waitingCtx{Context: context.Background(), waiting: waiting}, "owner/demo", "")
			if err != nil {
				t.Error(err)
			}
			results <- b
		}()
	}
	for range 3 {
		<-waiting
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Resolve(ctx, "owner/demo", ""); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled caller: %v", err)
	}
	close(release)
	for range 3 {
		if b := <-results; b != (Branch{Name: "trunk", Source: SourceGH}) {
			t.Errorf("a waiting caller got %+v", b)
		}
	}
	if len(gh.calls) != 1 {
		t.Errorf("gh ran %d times, want once for every concurrent call", len(gh.calls))
	}
}
