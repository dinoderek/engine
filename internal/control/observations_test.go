package control

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// observedWorld is a server with one running execution, a clock and a disk
// whose free space a test sets.
type observedWorld struct {
	Service
	repo, plan Item
	task       Item
	worker     Actor
	token      string
	now        *time.Time
	free       *uint64
}

func newObservedWorld(t *testing.T) observedWorld {
	t.Helper()
	s, now := retentionClock(t)
	free := uint64(100 << 30)
	s.FreeSpace = func(string) (uint64, error) { return free, nil }
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	worker, out := dispatch(t, s, task)
	return observedWorld{Service: s, repo: repo, plan: plan, task: task, worker: worker, token: out.Credential, now: now, free: &free}
}

// payload is an observation payload of run with n cases in lane unit, and
// lane lint left out, as gateRecord's lanes need.
func payload(t *testing.T, run string, n int) []byte {
	t.Helper()
	w := gate.NewObservationWriter(run, "test", []gate.ObservationLane{{Name: "unit", Reports: 1}})
	for i := range n {
		name := fmt.Sprintf("case %d", i)
		if err := w.Add(gate.CaseObservation{Lane: "unit", Group: gate.SuiteKey("s" + name), Case: gate.CaseKey("s", "", name), Timed: true, Seconds: 0.5, Result: gate.Pass}); err != nil {
			t.Fatal(err)
		}
	}
	data, _, err := w.Close([]gate.ObservationLimit{{Lane: "lint", Limit: gate.LimitSummaryOnly}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// submitted is the upload of n cases for a run the worker has just had
// stored.
func (w observedWorld) submitted(t *testing.T, run string, n int) ObservationUpload {
	t.Helper()
	rec := gateRecord(run, w.now.Add(-time.Minute))
	call(t, w.Service, w.worker, Request{Op: "gate-submit", Body: encoded(t, rec)})
	return ObservationUpload{Repo: "owner/demo", Run: run, Attempt: w.worker.Attempt, Host: rec.Run.Host, Started: rec.Run.Started, Payload: payload(t, run, n)}
}

func uploadOf(up ObservationUpload) Request {
	return Request{Op: OpObservationSubmit, Observations: &up}
}

// kept are the names in the observation cache.
func kept(t *testing.T, s Service) []string {
	t.Helper()
	entries, err := os.ReadDir(s.Store.ObservationDir())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// rows is every row of every table, to show that nothing was written.
func rows(t *testing.T, s Service) string {
	t.Helper()
	out, err := s.Store.sql("SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	var tables []struct{ Name string }
	if err = json.Unmarshal(out, &tables); err != nil || len(tables) == 0 {
		t.Fatal(tables, err)
	}
	var all strings.Builder
	for _, table := range tables {
		data, err := s.Store.sql("SELECT * FROM " + table.Name)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&all, "%s: %s\n", table.Name, data)
	}
	return all.String()
}

// An execution's observations are kept beside the run it submitted, as one
// private file holding the payload as sent. The same upload again gets the
// same reply and no longer life. The database, the archive and a backup
// gain nothing.
func TestObservationsAreKeptBesideTheirRun(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	up := w.submitted(t, "run-1", 3)
	before, stored := rows(t, w.Service), *w.now
	*w.now = stored.Add(time.Minute)
	first := call(t, w.Service, w.worker, uploadOf(up)).Observations
	if want := (ObservationsKept{Run: "run-1", Cases: 3, Bytes: len(up.Payload), Expires: stored.Add(14 * day)}); first == nil || *first != want {
		t.Fatalf("replied %+v, want %+v", first, want)
	}
	names := kept(t, w.Service)
	if len(names) != 1 {
		t.Fatalf("kept %v", names)
	}
	path := filepath.Join(w.Store.ObservationDir(), names[0])
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, up.Payload) {
		t.Errorf("kept %d bytes, %v", len(data), err)
	}
	made, err := os.Stat(path)
	if err != nil || made.Mode() != 0o600 {
		t.Errorf("file %v, %v", made.Mode(), err)
	}
	if dir, err := os.Stat(w.Store.ObservationDir()); err != nil || dir.Mode().Perm() != 0o700 {
		t.Errorf("directory %v, %v", dir.Mode(), err)
	}
	*w.now = stored.Add(9 * time.Minute)
	if again := call(t, w.Service, w.worker, uploadOf(up)).Observations; *again != *first {
		t.Errorf("a replay replied %+v, want %+v", again, first)
	}
	if after, err := os.Stat(path); err != nil || !os.SameFile(made, after) || !after.ModTime().Equal(made.ModTime()) || len(kept(t, w.Service)) != 1 {
		t.Errorf("a replay wrote again: %v", err)
	}
	other := up
	other.Payload = payload(t, "run-1", 4)
	reject(t, w.Service, w.worker, uploadOf(other), 409)
	if got := rows(t, w.Service); got != before {
		t.Errorf("the database changed:\n%s\nwant\n%s", got, before)
	}
	backup := filepath.Join(t.TempDir(), "backup.db")
	if err := w.Store.Backup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{BackupArchive(backup), w.Store.ArchiveDir(), filepath.Join(filepath.Dir(backup), ObservationDirName)} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s exists: %v", dir, err)
		}
	}
}

// Only the execution that submitted a run may attach to it, naming it as
// stored, within ten minutes, and with nothing else in the request.
func TestObservationsAreRefusedForAnyOtherClaim(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	up := w.submitted(t, "run-1", 1)
	other, out := dispatch(t, w.Service, newTask(t, w.Service, w.repo.ID, w.plan.ID))
	planner := *call(t, w.Service, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: w.repo.ID, Title: "Planned", Body: "Agreed requirements"}}).Item
	planning, _ := dispatch(t, w.Service, approve(t, w.Service, planner))
	call(t, w.Service, op, Request{Op: "gate-submit", Body: encoded(t, gateRecord("operators", w.now.Add(-2*time.Minute)))})
	at := Attempt{ID: w.worker.Attempt}
	if err := w.RecordArchive(at.ID, ArchiveUpload{Files: []ArchiveBlob{blobOf(t, "gate-runs/archived.jsonl", encoded(t, gateRecord("archived", w.now.Add(-3*time.Minute))))}}); err != nil {
		t.Fatal(err)
	}
	summarised := w.now.Add(-4 * time.Minute)
	if err := w.RecordArchive(at.ID, ArchiveUpload{Gates: &gate.Summary{Started: summarised, Lanes: []gate.SummaryLane{{Lane: "unit", Passed: true, Seconds: 1}}}}); err != nil {
		t.Fatal(err)
	}
	change := func(edit func(*ObservationUpload)) Request {
		changed := up
		edit(&changed)
		return uploadOf(changed)
	}
	extra := uploadOf(up)
	extra.ID = w.task.ID
	for name, c := range map[string]struct {
		as     Actor
		r      Request
		status int
	}{
		"the operator":        {op, uploadOf(up), 403},
		"another execution":   {other, uploadOf(up), 403},
		"its own attempt":     {other, change(func(u *ObservationUpload) { u.Attempt = out.Attempt.ID }), 403},
		"a planner":           {planning, uploadOf(up), 403},
		"another attempt":     {w.worker, change(func(u *ObservationUpload) { u.Attempt = out.Attempt.ID }), 403},
		"another host":        {w.worker, change(func(u *ObservationUpload) { u.Host = "devbox" }), 403},
		"another start":       {w.worker, change(func(u *ObservationUpload) { u.Started = u.Started.Add(time.Second) }), 403},
		"another repository":  {w.worker, change(func(u *ObservationUpload) { u.Repo = "owner/second" }), 403},
		"an unknown run":      {w.worker, change(func(u *ObservationUpload) { u.Run = "run-2" }), 404},
		"the operator's run":  {w.worker, change(func(u *ObservationUpload) { u.Run, u.Started = "operators", w.now.Add(-2*time.Minute) }), 403},
		"an archived run":     {w.worker, change(func(u *ObservationUpload) { u.Run, u.Started = "archived", w.now.Add(-3*time.Minute) }), 403},
		"a summary's run":     {w.worker, change(func(u *ObservationUpload) { u.Run, u.Started = summaryRunID(at.ID, summarised), summarised }), 403},
		"a long name":         {w.worker, change(func(u *ObservationUpload) { u.Host = strings.Repeat("h", 201) }), 400},
		"another field":       {w.worker, extra, 400},
		"no observations":     {w.worker, Request{Op: OpObservationSubmit}, 400},
		"another operation":   {w.worker, Request{Op: "say", ID: w.task.ID, Body: "x", Observations: &up}, 400},
		"an operator's write": {op, Request{Op: "gate-runs", ID: w.repo.ID, Observations: &up}, 400},
	} {
		t.Run(name, func(t *testing.T) { reject(t, w.Service, c.as, c.r, c.status) })
	}
	stored := *w.now
	*w.now = stored.Add(-time.Second)
	reject(t, w.Service, w.worker, uploadOf(up), 410)
	*w.now = stored.Add(observationWindow + time.Nanosecond)
	reject(t, w.Service, w.worker, uploadOf(up), 410)
	if names := kept(t, w.Service); len(names) != 0 {
		t.Fatalf("refusals kept %v", names)
	}
	*w.now = stored.Add(observationWindow)
	call(t, w.Service, w.worker, uploadOf(up))
	if names := kept(t, w.Service); len(names) != 1 {
		t.Fatalf("kept %v at the window's end", names)
	}
	w.end(t)
	reject(t, w.Service, w.worker, uploadOf(up), 403)
}

// end ends the worker's attempt and leaves its task to be dispatched again.
func (w observedWorld) end(t *testing.T) {
	t.Helper()
	if err := w.Store.Write(bg, func(tx *Tx) error {
		ended, _ := tx.Attempt(w.worker.Attempt)
		ended.State = "ended"
		tx.PutAttempt(ended)
		task, _ := tx.Item(w.task.ID)
		task.State, task.Attempt = "todo", ""
		tx.PutItem(task)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
}

// A task's next attempt cannot attach to the run its last one submitted,
// under either attempt's name.
func TestObservationsStayWithTheAttemptThatSubmitted(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	up := w.submitted(t, "run-1", 1)
	w.end(t)
	next, out := dispatch(t, w.Service, w.task)
	if out.Attempt.Item != w.task.ID || next.Attempt == w.worker.Attempt {
		t.Fatalf("dispatched %+v", out.Attempt)
	}
	reject(t, w.Service, next, uploadOf(up), 403)
	up.Attempt = next.Attempt
	reject(t, w.Service, next, uploadOf(up), 403)
	if names := kept(t, w.Service); len(names) != 0 {
		t.Errorf("kept %v", names)
	}
}

// A lane that failed outside its cases is both observed and limited, and
// its observations are kept.
func TestObservationsOfAFailedSuiteAreKept(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	up := w.submitted(t, "run-1", 1)
	up.Payload = regzipped(t, up.Payload, func(s string) string {
		return strings.Replace(s, `"summary-only"}`, `"summary-only"},{"lane":"unit","limit":"suite-failure","count":2}`, 1)
	})
	call(t, w.Service, w.worker, uploadOf(up))
	if names := kept(t, w.Service); len(names) != 1 {
		t.Errorf("kept %v", names)
	}
}

// An attempt that ends while its upload is being stored keeps nothing.
func TestObservationsNeedTheAttemptUntilPublication(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	up := w.submitted(t, "run-1", 1)
	asked := 0
	w.FreeSpace = func(string) (uint64, error) {
		if asked++; asked == 1 {
			w.end(t)
		}
		return 100 << 30, nil
	}
	reject(t, w.Service, w.worker, uploadOf(up), 403)
	if names := kept(t, w.Service); len(names) != 0 || asked != 2 {
		t.Errorf("kept %v after %d looks at the disk", names, asked)
	}
}

// regzipped is the payload's text, changed, in a new gzip member.
func regzipped(t *testing.T, data []byte, change func(string) string) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	_, err = io.WriteString(zw, change(string(text)))
	if err = errors.Join(err, zw.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A payload that is not whole, or not of the run and its lanes, is refused
// and leaves nothing behind.
func TestMalformedObservationsAreRefused(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	up := w.submitted(t, "run-1", 3)
	good := up.Payload
	for name, c := range map[string]struct {
		payload []byte
		status  int
	}{
		"empty":            {nil, 400},
		"not gzip":         {[]byte("{}"), 400},
		"truncated":        {good[:len(good)-9], 400},
		"trailing bytes":   {append(bytes.Clone(good), 0), 400},
		"second member":    {append(bytes.Clone(good), good...), 400},
		"wrong total":      {regzipped(t, good, func(s string) string { return strings.Replace(s, `"cases":3`, `"cases":4`, 1) }), 400},
		"wrong lane count": {regzipped(t, good, func(s string) string { return strings.Replace(s, `"pass":3`, `"pass":2`, 1) }), 400},
		"expands too far":  {regzipped(t, good, func(s string) string { return s + strings.Repeat(" ", gate.MaxObservationBytes) }), 400},
		"another run":      {payload(t, "run-2", 3), 400},
		"a missing lane":   {regzipped(t, good, func(s string) string { return strings.Replace(s, `{"lane":"lint","limit":"summary-only"}`, "", 1) }), 400},
		"a foreign lane":   {regzipped(t, good, func(s string) string { return strings.Replace(s, `"lint"`, `"race"`, 1) }), 400},
		"too many bytes":   {make([]byte, gate.MaxObservationCompressed+1), 413},
	} {
		t.Run(name, func(t *testing.T) {
			bad := up
			bad.Payload = c.payload
			reject(t, w.Service, w.worker, uploadOf(bad), c.status)
		})
	}
	if names := kept(t, w.Service); len(names) != 0 {
		t.Fatalf("kept %v", names)
	}
}

// Over HTTP, an upload may pass the ordinary 2 MiB only as an upload: no
// other operation gets its ceiling by opening as one, and it has its own.
func TestTheUploadCeilingIsTheUploadsAlone(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	c, server := gateServer(t, w.Service)
	c.Token = w.token
	up := w.submitted(t, "big", 55_000)
	if got, err := c.SubmitObservations(context.Background(), up); err != nil || got.Cases != 55_000 || got.Bytes*4/3 < maxBody {
		t.Fatalf("a large upload: %+v, %v", got, err)
	}
	post := func(body string) int {
		req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/command", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+w.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}
	long := strings.Repeat("x", maxBody)
	for name, body := range map[string]string{
		"another operation": observationPrefix + `,"op":"say","body":"` + long + `"}`,
		"not opening as it": `{"key":"` + long + `","op":"` + OpObservationSubmit + `"}`,
	} {
		if got := post(body); got != 413 {
			t.Errorf("%s: HTTP %d, want 413", name, got)
		}
	}
	over := observationPrefix + `,"body":"` + strings.Repeat("x", maxObservationBody) + `"}`
	r := httptest.NewRequest(http.MethodPost, "/v1/command", strings.NewReader(over))
	if _, _, err := make(places, 1).decode(httptest.NewRecorder(), r); err == nil || !strings.Contains(err.Error(), fmt.Sprint(maxObservationBody)) {
		t.Errorf("over its own ceiling: %v", err)
	}
	if got := post(`{"key":"k","op":"` + OpObservationSubmit + `"}`); got != 400 {
		t.Errorf("a short upload with no observations: HTTP %d, want 400", got)
	}
}

// A third upload is refused before its body is read, whatever its length,
// and other operations are not held up.
func TestUploadsAreBoundedInFlight(t *testing.T) {
	t.Parallel()
	slots := make(places, 1)
	leave, err := slots.enter()
	if err != nil {
		t.Fatal(err)
	}
	decode := func(body io.Reader) (func(), error) {
		_, leave, err := slots.decode(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/command", body))
		return leave, err
	}
	unread := failing{errors.New("the body was read")}
	busy := func(err error) bool {
		p, ok := errors.AsType[*Problem](err)
		return ok && p.Status == 503
	}
	if _, err := decode(io.MultiReader(strings.NewReader(observationPrefix), unread)); !busy(err) {
		t.Errorf("an upload past the bound: %v", err)
	}
	if _, err := decode(strings.NewReader(`{"key":"k","op":"` + OpObservationSubmit + `"}`)); !busy(err) {
		t.Errorf("an upload not opening as one: %v", err)
	}
	if _, err := decode(strings.NewReader(`{"op":"list"}`)); err != nil {
		t.Errorf("another operation: %v", err)
	}
	if _, err := decode(unread); err == nil {
		t.Error("a body that cannot be read was accepted")
	}
	leave()
	for range 3 { // each place is given back
		leave, err := decode(strings.NewReader(observationPrefix + "}"))
		if err != nil {
			t.Fatal(err)
		}
		leave()
	}
}

// Through the service, an evicted run's observations can be sent again only
// while its run is new, a full disk is refused with its reason, and a
// failure of the disk is named to the log alone.
func TestTheServiceReportsWhatTheCacheRefuses(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	lim := defaultObservationLimits
	lim.files = 1
	w.observationCaps = &lim
	var logged strings.Builder
	w.Logf = func(f string, args ...any) { fmt.Fprintf(&logged, f+"\n", args...) }
	first := w.submitted(t, "run-1", 1)
	call(t, w.Service, w.worker, uploadOf(first))
	*w.now = w.now.Add(time.Minute)
	second := w.submitted(t, "run-2", 1)
	call(t, w.Service, w.worker, uploadOf(second))
	call(t, w.Service, w.worker, uploadOf(first))
	call(t, w.Service, w.worker, uploadOf(second))
	*w.now = w.now.Add(observationWindow - 30*time.Second)
	reject(t, w.Service, w.worker, uploadOf(first), 410)
	call(t, w.Service, w.worker, uploadOf(second))
	third := w.submitted(t, "run-3", 1)
	*w.free = defaultObservationLimits.free
	reject(t, w.Service, w.worker, uploadOf(third), 507)
	if names := kept(t, w.Service); len(names) != 1 {
		t.Errorf("kept %v", names)
	}
	*w.free = 100 << 30
	if err := os.Chmod(w.Store.ObservationDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := w.Execute(w.worker, uploadOf(third))
	if !errors.Is(err, errObservationStorage) || !strings.Contains(logged.String(), "run-3: not a private directory") {
		t.Errorf("refused %v, logged %q", err, logged.String())
	}
}
