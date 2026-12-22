package timings

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

const fixtureRun = "20261219T201500Z-4f2a"

// observedServer answers one run's observations.
type observedServer struct {
	fakeServer
	asked []string
	reply control.ObservedRun
	err   error
}

func (o *observedServer) Observations(_ context.Context, repo, run string) (control.ObservedRun, error) {
	o.asked = append(o.asked, repo+" "+run)
	return o.reply, o.err
}

// fixture is the contract's worked payload, changed, as the server sends it
// for a failed run.
func fixture(t *testing.T, change func(string) string) control.ObservedRun {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("..", "gate", "testdata", "observations", "payload.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	_, err = zw.Write([]byte(change(string(text))))
	if err = errors.Join(err, zw.Close()); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 19, 20, 15, 0, 0, time.FixedZone("here", 3600))
	return control.ObservedRun{Repo: "r1", Run: fixtureRun, Task: "t11", Attempt: "a12", Host: "mac <1>", Dirty: true, Started: at, Seconds: 84.2, Result: "fail",
		Stored: at.Add(time.Minute), Expires: at.Add(14*24*time.Hour + time.Minute), Payload: out.Bytes(),
		Cache: &control.ObservationUsage{Files: 2, Bytes: 3 << 20, Limit: 1 << 30, RepoBytes: 1 << 20, RepoLimit: 512 << 20, Oldest: at}}
}

func same(s string) string { return s }

func exported(t *testing.T, server *observedServer) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Main([]string{"owner/demo", "observations", fixtureRun, "--json"}, Env{Out: &out, Err: &errOut, Connect: func() (Caller, error) { return server, nil }})
	return code, out.String(), errOut.String()
}

// The export of the contract's worked example, whole: its header, the rows in
// report order with the repeated label, the missing and the zero duration,
// and its end. What it says of itself goes to stderr.
func TestExportIsTheDocumentedStream(t *testing.T) {
	t.Parallel()
	server := &observedServer{reply: fixture(t, same)}
	code, out, errOut := exported(t, server)
	const foo = `{"kind":"test","lane":"backend","group":"4b391d7441f2ccfd10f36075d195cdb0","case":"`
	want := `{"kind":"header","version":1,"repo":"r1","run":"20261219T201500Z-4f2a","task":"t11","attempt":"a12","host":"mac <1>","commit":"","dirty":true,` +
		`"started":"2026-12-19T19:15:00Z","command":"test-impacted","lanes":[{"name":"backend","reports":2,"cases":7,"pass":4,"fail":2,"skip":1},` +
		`{"name":"web","reports":1,"cases":2,"pass":2,"fail":0,"skip":0}],"limits":[{"lane":"lint","limit":"summary-only"},{"lane":"tools","limit":"unsupported-format"},` +
		`{"lane":"web","limit":"suite-failure","count":1}],"seconds":84.2,"result":"fail","stored":"2026-12-19T19:16:00Z","expires":"2027-01-02T19:16:00Z"}
` + foo + `e267acc9da863972a3816165728f08e0","ordinal":1,"seconds":0.3,"result":"pass"}
` + foo + `e267acc9da863972a3816165728f08e0","ordinal":2,"seconds":0,"result":"pass"}
` + foo + `e267acc9da863972a3816165728f08e0","ordinal":3,"seconds":0.0125,"result":"fail"}
` + foo + `e8743858f8d6d0714721c7d41c7ddb7c","ordinal":1,"seconds":null,"result":"pass"}
` + foo + `b4129a676167a68874a9f59ff15c6002","ordinal":1,"seconds":1200.25,"result":"fail"}
` + foo + `b54d061cbf4cd455a0f25634216625d5","ordinal":1,"seconds":0,"result":"skip"}
` + foo + `bbab9d43a64d924d44fea079e9309730","ordinal":1,"seconds":null,"result":"pass"}
{"kind":"test","lane":"web","group":"1da0349e0b99a2a161462460ba7fd4e7","case":"689a953f973f28bc8e6e99ec1c701c40","ordinal":1,"seconds":0.0021,"result":"pass"}
{"kind":"test","lane":"web","group":"b5f22d876cadd253bb81a8440fd3be1c","case":"457654872bc2547dfb762c2d0d46be98","ordinal":1,"seconds":0.1,"result":"pass"}
{"kind":"end","cases":9,"complete":true}
`
	if code != 0 || out != want {
		t.Errorf("exit %d\n%s\nwant\n%s", code, out, want)
	}
	if want := "engine timings: 9 cases of 2 lanes in run " + fixtureRun + ", " + size(int64(len(server.reply.Payload))) + " kept until 2027-01-02T19:16:00Z at the latest; " +
		"the server's cache holds 2 files, 3.0 MiB of 1024.0 MiB, and 1.0 MiB of 512.0 MiB for r1, the oldest from 2026-12-19T19:15:00Z\n"; errOut != want {
		t.Errorf("stderr %q\nwant %q", errOut, want)
	}
	if len(server.asked) != 1 || server.asked[0] != "owner/demo "+fixtureRun || len(server.reqs) != 0 {
		t.Errorf("asked %v and sent %+v", server.asked, server.reqs)
	}
	server.reply.Cache.Partial = true
	if _, again, errOut := exported(t, server); again != out || !strings.Contains(errOut, "holds at least 2 files") {
		t.Errorf("a second export differs, or stderr %q", errOut)
	}
	server.reply.Cache = nil
	if code, again, errOut := exported(t, server); code != 0 || again != out || !strings.Contains(errOut, "cache is unknown") {
		t.Errorf("without the cache's size: exit %d, stderr %q", code, errOut)
	}
}

// Anything but a run's whole observations prints nothing on stdout and fails
// with its reason.
func TestExportPrintsNothingItCannotVouchFor(t *testing.T) {
	t.Parallel()
	replace := func(old, now string) control.ObservedRun {
		return fixture(t, func(s string) string { return strings.Replace(s, old, now, 1) })
	}
	other := fixture(t, same)
	other.Run = "another"
	cut := fixture(t, same)
	cut.Payload = cut.Payload[:len(cut.Payload)-4]
	for name, c := range map[string]struct {
		reply control.ObservedRun
		err   error
		code  int
		says  string
	}{
		"nothing kept": {err: &control.Problem{Status: 404, Reason: control.ReasonObservationsUnavailable, Message: "none"}, code: 1, says: "observations-unavailable: none"},
		"a bad name":   {err: &control.Problem{Status: 400, Message: "a name is over 200 bytes"}, code: 2, says: "over 200 bytes"},
		"no payload":   {code: 1, says: "observations-invalid: the server's reply cannot be used: invalid observations"},
		"cut short":    {reply: cut, code: 1, says: "observations-invalid: the server's reply cannot be used: invalid observations"},
		"no end row":   {reply: fixture(t, func(s string) string { return s[:strings.Index(s, `{"kind":"end"`)] }), code: 1, says: "observations-invalid: "},
		"a lost row":   {reply: replace(`[1,"1da0349e0b99a2a161462460ba7fd4e7","689a953f973f28bc8e6e99ec1c701c40",1,0.0021,"pass"]`+"\n", ""), code: 1, says: "observations-invalid: "},
		"version 2":    {reply: replace(`"version":1`, `"version":2`), code: 1, says: "observations-unsupported: the server's reply cannot be used: unsupported observation version"},
		"another run":  {reply: other, code: 1, says: "observations-invalid: the server's reply is of another run"},
		"its payload":  {reply: replace(fixtureRun, "another"), code: 1, says: "observations-invalid: the server's reply is of another run"},
	} {
		code, out, errOut := exported(t, &observedServer{reply: c.reply, err: c.err})
		if code != c.code || out != "" || !strings.HasPrefix(errOut, "engine timings: ") || !strings.Contains(errOut, c.says) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want %d and %q", name, code, out, errOut, c.code, c.says)
		}
	}
}

// fullDisk takes room bytes and then fails.
type fullDisk struct {
	bytes.Buffer
	room int
}

func (d *fullDisk) Write(p []byte) (int, error) {
	if len(p) > d.room {
		n, _ := d.Buffer.Write(p[:d.room])
		d.room = 0
		return n, errors.New("no space left")
	}
	d.room -= len(p)
	return d.Buffer.Write(p)
}

// An export its destination cuts short fails, and holds no end row.
func TestExportCutShortFails(t *testing.T) {
	t.Parallel()
	server := &observedServer{reply: fixture(t, same)}
	for _, room := range []int{0, 700, 1500} {
		disk, errOut := &fullDisk{room: room}, &bytes.Buffer{}
		code := Main([]string{"r1", "observations", fixtureRun, "--json"}, Env{Out: disk, Err: errOut, Connect: func() (Caller, error) { return server, nil }})
		if code != 1 || !strings.Contains(errOut.String(), "the export is incomplete: no space left") || strings.Contains(disk.String(), `"kind":"end"`) {
			t.Errorf("%d bytes: exit %d, %q", room, code, errOut)
		}
	}
}
