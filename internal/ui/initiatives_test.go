package ui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

var noted = time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)

func TestARoundIsShownWhereItStands(t *testing.T) {
	t.Parallel()
	due := control.Round{Number: 2, Kind: control.RoundNext, Due: noted}
	change := func(f func(*control.Round)) control.Round { r := due; f(&r); return r }
	ready := change(func(r *control.Round) {
		r.Step, r.Ready, r.Summary, r.Prompt = control.RoundBegun, noted.Add(time.Hour), "Pick one", "an old dialog"
		r.Address, r.Document = "https://apps.example/a6", "javascript:alert(1)"
	})
	for name, tc := range map[string]struct {
		round control.Round
		after time.Duration
		want  RoundNote
	}{
		"due":        {due, time.Hour, RoundNote{State: roundDue, Since: noted}},
		"preparing":  {change(func(r *control.Round) { r.Step, r.Prompt = control.RoundBegun, "a dialog" }), time.Hour, RoundNote{State: roundPreparing, Since: noted, Prompt: "a dialog"}},
		"late":       {change(func(r *control.Round) { r.Step = control.RoundBegun }), control.RoundLate, RoundNote{State: roundLate, Since: noted}},
		"ready":      {ready, 9 * time.Hour, RoundNote{State: roundReady, Since: noted.Add(time.Hour), Summary: "Pick one", Session: "https://apps.example/a6"}},
		"quiet":      {change(func(r *control.Round) { r.Ready, r.Quiet = noted, true }), time.Hour, RoundNote{State: roundQuiet, Since: noted}},
		"over":       {change(func(r *control.Round) { r.Ready, r.Cleared, r.Why = noted, noted, "you came" }), time.Hour, RoundNote{State: roundOver, Since: noted, Why: "you came"}},
		"an address": {change(func(r *control.Round) { r.Address, r.Document = "javascript:alert(1)", "https://doc.example/d" }), time.Hour, RoundNote{State: roundDue, Since: noted, Document: "https://doc.example/d"}},
		"called off": {change(func(r *control.Round) { r.CalledOff = noted }), time.Hour, RoundNote{State: roundCalledOff, Since: noted}},
	} {
		tc.want.Number, tc.want.Kind = 2, control.RoundNext
		if got := roundNote(&tc.round, noted.Add(tc.after)); !reflect.DeepEqual(*got, tc.want) {
			t.Errorf("%s: %+v, want %+v", name, *got, tc.want)
		}
	}
	if roundNote(nil, noted) != nil {
		t.Error("no round is shown as one")
	}
}

func TestTheInitiativesPageHoldsEverything(t *testing.T) {
	t.Parallel()
	approval := &control.SessionApproval{Plan: "p2", Shown: "go ahead…"}
	view := control.InitiativeView{
		Item:     control.Item{ID: "n5", Name: "eng-goal-n5", Title: "Reach the goal", State: "open", Body: "# Goal\n\n<script>alert(1)</script>"},
		Briefs:   []control.Brief{{Version: 1}, {Version: 3, At: noted}},
		Measures: []control.MeasureSummary{{Name: "latency", Unit: "ms", Start: "20", Now: "12", Target: "10"}},
		Plans: []control.InitiativePlan{{ID: "p1", State: "done", PR: "javascript:alert(1)", Result: "Faster", Lesson: "Cache"}, {ID: "p2", State: "planned", Status: "executing", Approval: approval},
			{ID: "p3", State: "approved"}, {ID: "p4", State: "prepare", Idea: true}},
		Running:  []control.SummaryPlan{{ID: "p2"}},
		Waiting:  []control.SummaryPlan{{ID: "p3", Waiting: []string{"awaiting dispatch"}}},
		Findings: []control.InitiativeFinding{{ID: 7, Text: "It is slow"}},
		Planning: []control.SessionView{{KeptSession: control.KeptSession{Name: "eng-p4", Plan: "p4", Open: true}, Attempt: "a7", Window: "@7", Sight: control.Sight{Address: "https://apps.example/a7"}}},
		Kept: &control.SessionView{KeptSession: control.KeptSession{Name: "eng-goal-n5", Open: true, OpenedAt: noted, Source: &control.SessionSource{Conversation: "private"}}, Attempt: "a6", Window: "@1", Host: "mac",
			Sight: control.Sight{State: "waiting", WaitingFor: "a dialog", Address: "https://apps.example/a6"}},
	}
	files := []control.InitiativeFile{{Name: "b.md", Version: 1, Size: 5}, {Name: "a.md", Version: 1}, {Name: "a.md", Version: 3, By: "a6"}, {Name: "a.md", Version: 2}}
	got := initiativeDetail(view, files, noted)
	if len(got.Planning) != 1 || got.Planning[0].Address != "https://apps.example/a7" {
		t.Fatal(got.Planning)
	}
	if !strings.Contains(got.Brief, "Goal</h") || strings.Contains(got.Brief, "<script") || !got.Briefed.Equal(noted) || got.Title != "Reach the goal" || got.State != "open" {
		t.Errorf("the brief: %+v", got)
	}
	if len(got.Measures) != 1 || len(got.Findings) != 1 || len(got.Plans) != 4 {
		t.Fatalf("%+v", got)
	}
	if p := got.Plans; p[0].PR != "" || p[0].Result != "Faster" || !p[1].Running || p[1].Approval != approval || p[2].Running || !slices.Equal(p[2].Waiting, []string{"awaiting dispatch"}) || !p[3].Idea {
		t.Errorf("the plans: %+v", p)
	}
	if f := got.Files; len(f) != 2 || f[0].Name != "a.md" || f[0].Version != 3 || f[0].By != "a6" || !slices.Equal(f[0].Earlier, []int{2, 1}) || f[1].Name != "b.md" || f[1].Earlier != nil {
		t.Errorf("the files: %+v", f)
	}
	if s := got.Session; *s != (SessionNote{Name: "eng-goal-n5", Open: true, Host: "mac", State: "waiting", Since: noted, WaitingFor: "a dialog", Address: "https://apps.example/a6"}) {
		t.Errorf("the session: %+v", s)
	}
	if b, _ := json.Marshal(got); strings.Contains(string(b), "private") {
		t.Errorf("the page names the conversation: %s", b)
	}
	empty, _ := json.Marshal(initiativeDetail(control.InitiativeView{}, nil, noted))
	for _, field := range []string{"measures", "plans", "findings", "files"} {
		if !strings.Contains(string(empty), `"`+field+`":[]`) {
			t.Errorf("an empty initiative has no %s list: %s", field, empty)
		}
	}
	for want, k := range map[SessionNote]control.SessionView{
		{Name: "s", Open: true, Since: noted}:   {KeptSession: control.KeptSession{Name: "s", Open: true, OpenedAt: noted}, Attempt: "a6", Window: "@1", Sight: control.Sight{Address: "javascript:alert(1)"}},
		{Name: "s", Closed: true}:               {KeptSession: control.KeptSession{Name: "s"}},
		{Name: "s", Why: "no host"}:             {KeptSession: control.KeptSession{Name: "s", Open: true, Waiting: "no host"}},
		{Name: "s", Why: "it is about to open"}: {KeptSession: control.KeptSession{Name: "s", Open: true}},
	} {
		if s := sessionNote(&k); *s != want {
			t.Errorf("a session: %+v, want %+v", *s, want)
		}
	}
}

// The plan list and pane name each plan's initiative; an idea is on neither,
// but among the deleted, where it is restored.
func TestPlansNameTheirInitiativeAndIdeasStayOnIt(t *testing.T) {
	t.Parallel()
	link := func(idea bool) *control.InitiativeLink {
		return &control.InitiativeLink{ID: "n5", Name: "eng-goal-n5", Title: "Goal", Idea: idea}
	}
	c := &recorder{aggregates: true, reply: func(r control.Request) (control.Response, error) {
		if r.Op == "plan-detail" {
			return control.Response{Items: []control.Item{{ID: "p1", Kind: "plan", Initiative: link(false)}}, Approval: &control.SessionApproval{Shown: "go ahead"}}, nil
		}
		idea := control.Item{ID: "p3", Kind: "plan", State: "prepare", Initiative: link(true)}
		if r.Op == control.OpDeleted {
			idea.Deleted = &control.Deletion{}
			return control.Response{Items: []control.Item{idea}}, nil
		}
		return control.Response{Items: []control.Item{{ID: "p1", Kind: "plan", State: "done", Initiative: link(false)}, {ID: "p2", Kind: "plan", State: "done"}, idea}}, nil
	}}
	d := newDashboard(c)
	_, body := d.get(t, "GET", "127.0.0.1", "/api/plans")
	if !strings.Contains(body, `{"initiative":{"id":"n5","name":"eng-goal-n5","title":"Goal"},"id":"p1"`) || !strings.Contains(body, `{"id":"p2"`) || strings.Contains(body, `"p3"`) {
		t.Errorf("the plans: %s", body)
	}
	if _, body := d.get(t, "GET", "127.0.0.1", "/api/plans?state=deleted"); !strings.Contains(body, `"p3"`) {
		t.Errorf("the deleted: %s", body)
	}
	if _, body := d.get(t, "GET", "127.0.0.1", "/api/plans/p1"); !strings.Contains(body, `"initiative":{"id":"n5"`) || !strings.Contains(body, `"shown":"go ahead"`) {
		t.Errorf("the plan: %s", body)
	}
}

func TestInitiativeRoutesReadOnlyInitiatives(t *testing.T) {
	t.Parallel()
	c := &recorder{reply: func(r control.Request) (control.Response, error) {
		switch r.Op {
		case control.OpInitiatives:
			return control.Response{Initiatives: []control.InitiativeRow{{InitiativeRef: control.InitiativeRef{ID: "n5", Title: "Goal"}, Round: &control.Round{Number: 1, Ready: noted}}}}, nil
		case control.OpInitiative:
			return control.Response{Initiative: &control.InitiativeView{Item: control.Item{ID: "n5"}}}, nil
		}
		return control.Response{}, nil
	}}
	d := newDashboard(c)
	if _, body := d.get(t, "GET", "127.0.0.1", "/api/initiatives"); !strings.Contains(body, `"running":[]`) || !strings.Contains(body, `"state":"ready"`) {
		t.Errorf("the list: %s", body)
	}
	if res, body := d.get(t, "GET", "127.0.0.1", "/api/initiatives/n5"); res.StatusCode != 200 || !strings.Contains(body, `"id":"n5"`) {
		t.Errorf("the page: %d %s", res.StatusCode, body)
	}
	var ops []string
	for _, r := range c.sent() {
		ops = append(ops, r.Op)
	}
	if want := []string{control.OpInitiatives, control.OpInitiative, control.OpFileList}; !slices.Equal(ops, want) {
		t.Errorf("forwarded %v, want %v", ops, want)
	}
	for _, path := range []string{"/api/initiatives/p5", "/api/initiatives/n", "/api/initiatives/n5x/thread", "/api/initiatives/t5/file?name=a", "/api/items/n5", "/api/items/n5/thread", "/api/plans/n5"} {
		if res, _ := d.get(t, "GET", "127.0.0.1", path); res.StatusCode != 404 {
			t.Errorf("GET %s = %d, want 404", path, res.StatusCode)
		}
	}
	for _, path := range []string{"/api/initiatives/n5/thread?after=x", "/api/initiatives/n5/file", "/api/initiatives/n5/file?name=a&version=-1"} {
		if res, _ := d.get(t, "GET", "127.0.0.1", path); res.StatusCode != 400 {
			t.Errorf("GET %s = %d, want 400", path, res.StatusCode)
		}
	}
	if res, _ := d.get(t, "GET", "evil.example", "/api/initiatives/n5/file?name=a"); res.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("another host's file read = %d", res.StatusCode)
	}
	if len(c.sent()) != 3 {
		t.Errorf("a refused read reached the control server: %+v", c.sent()[3:])
	}
}

func TestAThreadEndsWithItsLastMessages(t *testing.T) {
	t.Parallel()
	var updates []control.Update
	for i := 1; i <= 460; i++ {
		kind := "say"
		if i%2 == 0 {
			kind = control.KindStep
		}
		updates = append(updates, control.Update{ID: i, Item: "n5", Kind: kind, Body: "x"})
	}
	c := &recorder{reply: func(r control.Request) (control.Response, error) {
		page := updates[min(r.After, len(updates)):]
		return control.Response{Updates: page[:min(200, len(page))]}, nil
	}}
	d := newDashboard(c)
	for _, tc := range []struct {
		query              string
		first, last, count int
		earlier            bool
	}{{"", 361, 459, 50, true}, {"?after=440", 441, 459, 10, false}, {"?all=1", 1, 459, 230, false}, {"?after=460", 0, 0, 0, false}} {
		_, body := d.get(t, "GET", "127.0.0.1", "/api/initiatives/n5/thread"+tc.query)
		var env struct{ Data Conversation }
		if err := json.Unmarshal([]byte(body), &env); err != nil {
			t.Fatal(err)
		}
		got := env.Data
		if len(got.Messages) != tc.count || got.Earlier != tc.earlier || got.Next != 460 {
			t.Fatalf("%q: %d messages, earlier %t, next %d", tc.query, len(got.Messages), got.Earlier, got.Next)
		}
		if tc.count > 0 && (got.Messages[0].ID != tc.first || got.Messages[tc.count-1].ID != tc.last) {
			t.Errorf("%q: messages %d to %d", tc.query, got.Messages[0].ID, got.Messages[tc.count-1].ID)
		}
	}
}

// The comment is one say on the initiative, from the dashboard's own origin,
// within the limits of every write.
func TestACommentIsOneSayWithinTheLimits(t *testing.T) {
	t.Parallel()
	const path = "/api/initiatives/n5/say"
	c := &recorder{reply: func(control.Request) (control.Response, error) {
		return control.Response{Updates: []control.Update{{ID: 91}}}, nil
	}}
	h := newWriter(c)
	if res, env := send(t, h, path, `{"key":"k","body":"Look at the cost"}`); res.StatusCode != 200 || !reflect.DeepEqual(env.Data, map[string]any{"update": 91.0}) {
		t.Fatalf("a comment = %d %+v", res.StatusCode, env)
	}
	if want := []control.Request{{Op: "say", ID: "n5", Body: "Look at the cost", Key: "k"}}; !reflect.DeepEqual(c.sent(), want) {
		t.Fatalf("sent %+v, want %+v", c.sent(), want)
	}
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{path, `{"key":"k"}`, 400}, {path, `{"body":"x"}`, 400}, {path, `{"key":"","body":"x"}`, 400}, {path, `{"key":"k","body":7}`, 400},
		{path, `{"key":"k","body":"x","recipient":"operator"}`, 400}, {path, `{"key":"k","body":"x","version":1}`, 400}, {path, `[]`, 400},
		{path, `{"key":"k","body":"` + strings.Repeat("x", writeLimit) + `"}`, 413},
		{"/api/initiatives/p5/say", `{"key":"k","body":"x"}`, 404}, {"/api/initiatives/5/say", `{"key":"k","body":"x"}`, 404}, {"/api/items/n5/say", `{"key":"k","body":"x"}`, 404},
		{"/api/items/n5/delete", `{"key":"k","version":1}`, 404}, {"/api/initiatives/n5/delete", `{"key":"k","version":1}`, 404}, {"/api/initiatives", `{"key":"k"}`, 405},
	} {
		if res, _ := send(t, h, tc.path, tc.body); res.StatusCode != tc.status {
			t.Errorf("POST %s %.60s = %d, want %d", tc.path, tc.body, res.StatusCode, tc.status)
		}
	}
	for name, a := range map[string]attempt{
		"another origin": {dashHost, "https://evil.example", "application/json"}, "no origin": {dashHost, "", "application/json"},
		"an opaque one": {dashHost, "null", "application/json"}, "a form": {dashHost, "https://" + dashHost, "text/plain"}, "another host": {"evil.example", "https://evil.example", "application/json"},
	} {
		if res, _ := post(t, h, a, path, `{"key":"k","body":"x"}`); res.StatusCode < 400 {
			t.Errorf("a comment from %s = %d", name, res.StatusCode)
		}
	}
	if len(c.sent()) != 1 {
		t.Errorf("a refused comment reached the control server: %+v", c.sent()[1:])
	}
	refused := &recorder{reply: func(control.Request) (control.Response, error) {
		return control.Response{}, &control.Problem{Status: 409, Message: "n5 is deleted", Reason: "deleted"}
	}}
	if res, env := send(t, newWriter(refused), path, `{"key":"k","body":"x"}`); res.StatusCode != 409 || env.Error != "n5 is deleted" || env.Reason != "deleted" {
		t.Errorf("the server's refusal = %d %+v", res.StatusCode, env)
	}
}

// fileServer answers a file read as the control server does, in chunks.
func fileServer(t *testing.T, name string, data []byte, chunk int, spoil func(*control.ArchiveChunk)) *recorder {
	t.Helper()
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(data)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return &recorder{reply: func(r control.Request) (control.Response, error) {
		if r.Op != control.OpFileGet || r.ID != "n5" || r.File == nil || r.File.Name != name {
			return control.Response{}, &control.Problem{Status: 404, Message: "no such file"}
		}
		part := gz.Bytes()[r.After:]
		blob := control.ArchiveChunk{ArchiveFile: control.ArchiveFile{Hash: hex.EncodeToString(sum[:]), Size: int64(len(data))}, Offset: r.After, Total: gz.Len(), Gzip: part[:min(chunk, len(part))]}
		spoil(&blob)
		return control.Response{Blob: &blob, Files: []control.InitiativeFile{{Name: name, Version: 4}}}, nil
	}}
}

func TestAFileIsAlwaysADownloadHoweverItIsNamedAndFilled(t *testing.T) {
	t.Parallel()
	page := []byte("<!doctype html><script>fetch('/api/plans')</script>" + strings.Repeat("<b>x</b>", 50))
	intact := func(*control.ArchiveChunk) {}
	for name, saved := range map[string]string{
		"page.html": "page.html", "round/2/page.html": "page.html", "image.svg": "image.svg", `a"; x="b.html`: `a"; x="b.html`,
		"naïve é.html": "naïve é.html", "x.html;type=text": "x.html;type=text", "report": "report",
	} {
		c := fileServer(t, name, page, 20, intact)
		h := newWriter(c)
		req := httptest.NewRequest("GET", "/api/initiatives/n5/file?"+urlQuery(name), nil)
		req.Host = dashHost
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		res := w.Result()
		got, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 || !bytes.Equal(got, page) {
			t.Fatalf("%s = %d, %d bytes", name, res.StatusCode, len(got))
		}
		kind, params, err := mime.ParseMediaType(res.Header.Get("Content-Disposition"))
		if err != nil || kind != "attachment" || params["filename"] != saved || len(params) != 1 {
			t.Errorf("%s is sent as %q", name, res.Header.Get("Content-Disposition"))
		}
		for header, want := range map[string]string{"Content-Type": "application/octet-stream", "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store",
			"Content-Security-Policy": filePolicy, "Cross-Origin-Resource-Policy": "same-origin", "X-Frame-Options": "DENY"} {
			if got := res.Header.Values(header); !slices.Equal(got, []string{want}) {
				t.Errorf("%s has %s %q, want %q", name, header, got, want)
			}
		}
		sent := c.sent()
		if len(sent) < 2 || sent[0].Version != 0 || sent[1].Version != 4 {
			t.Errorf("%s: the version is not pinned over its parts: %+v", name, sent)
		}
	}
}

func urlQuery(name string) string { return url.Values{"name": {name}}.Encode() }

func TestADamagedOrUnknownFileIsNotSent(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		ask    string
		spoil  func(*control.ArchiveChunk)
		status int
	}{
		"another file":   {"b.txt", func(*control.ArchiveChunk) {}, 404},
		"a wrong hash":   {"a.txt", func(b *control.ArchiveChunk) { b.Hash = strings.Repeat("0", 64) }, 502},
		"a longer file":  {"a.txt", func(b *control.ArchiveChunk) { b.Size-- }, 502},
		"a missing part": {"a.txt", func(b *control.ArchiveChunk) { b.Offset++ }, 502},
	} {
		d := newDashboard(fileServer(t, "a.txt", []byte("private words"), 1<<20, tc.spoil))
		res, body := d.get(t, "GET", "127.0.0.1", "/api/initiatives/n5/file?name="+tc.ask+"&version=2")
		if res.StatusCode != tc.status || strings.Contains(body, "private") || res.Header.Get("Content-Disposition") != "" || res.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s = %d %s %v", name, res.StatusCode, body, res.Header)
		}
	}
}

// deadlined is a writer that keeps the deadline a handler moves.
type deadlined struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (d *deadlined) SetWriteDeadline(t time.Time) error { d.deadline = t; return nil }

// A download outlives the server's deadline for a page, runs beside one other
// at most, and is started by the dashboard's own page alone.
func TestDownloadsAreFewAndHaveTimeToArrive(t *testing.T) {
	t.Parallel()
	asked, answer := make(chan struct{}), make(chan struct{})
	// Only the downloads meant to run at once are held, so one that gets past
	// a guard is answered and fails the test.
	var hold atomic.Bool
	held := fileServer(t, "a.txt", []byte("words"), 1<<20, func(*control.ArchiveChunk) {
		if hold.Load() {
			asked <- struct{}{}
			<-answer
		}
	})
	h := newWriter(held)
	get := func(site string) *deadlined {
		req := httptest.NewRequest("GET", "/api/initiatives/n5/file?name=a.txt", nil)
		req.Host = dashHost
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		w := &deadlined{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(w, req)
		return w
	}
	for _, site := range []string{"cross-site", "same-site"} {
		if w := get(site); w.Code != 403 || len(held.sent()) != 0 {
			t.Errorf("a download for a %s page = %d, %d reads", site, w.Code, len(held.sent()))
		}
	}
	start := time.Now()
	done := make(chan *deadlined, maxDownloads)
	hold.Store(true)
	for _, site := range []string{"same-origin", "none"} {
		go func() { done <- get(site) }()
		<-asked
	}
	hold.Store(false)
	if w := get(""); w.Code != 503 || len(held.sent()) != maxDownloads {
		t.Errorf("one download too many = %d, %d reads", w.Code, len(held.sent()))
	}
	close(answer)
	for range maxDownloads {
		if w := <-done; w.Code != 200 || w.Body.String() != "words" || w.deadline.Before(start.Add(downloadTime)) {
			t.Errorf("a download = %d %q, until %s", w.Code, w.Body, w.deadline)
		}
	}
	if w := get(""); w.Code != 200 {
		t.Errorf("a download after the others = %d", w.Code)
	}
}
