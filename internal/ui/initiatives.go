package ui

import (
	"cmp"
	"context"
	"errors"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// InitiativeRow is one initiative in the list of them.
type InitiativeRow struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	Title   string     `json:"title"`
	Repo    string     `json:"repo"`
	State   string     `json:"state"`
	Running []string   `json:"running"`
	Plans   int        `json:"plans"`
	Done    int        `json:"done"`
	Ideas   int        `json:"ideas"`
	Round   *RoundNote `json:"round,omitempty"`
	Moved   time.Time  `json:"moved,omitzero"`
}

// Where a round stands, as the page shows it.
const (
	roundCalledOff = "called-off"
	roundQuiet     = "quiet"
	roundOver      = "over"
	roundReady     = "ready"
	roundLate      = "late"
	roundPreparing = "preparing"
	roundDue       = "due"
)

// RoundNote is an initiative's last round: where it stands since when, and
// its invitation. Session and Document are addresses the page may link.
type RoundNote struct {
	Number   int       `json:"number"`
	Kind     string    `json:"kind"`
	State    string    `json:"state"`
	Since    time.Time `json:"since"`
	Prompt   string    `json:"prompt,omitempty"`
	Summary  string    `json:"summary,omitempty"`
	Session  string    `json:"session,omitempty"`
	Document string    `json:"document,omitempty"`
	File     string    `json:"file,omitempty"`
	Why      string    `json:"why,omitempty"`
	Plans    []string  `json:"plans,omitempty"`
}

func roundNote(r *control.Round, now time.Time) *RoundNote {
	if r == nil {
		return nil
	}
	n := RoundNote{Number: r.Number, Kind: r.Kind, Summary: r.Summary, Session: prLink(r.Address), Document: prLink(r.Document), File: r.File, Why: r.Why, Plans: r.Plans}
	switch {
	case !r.CalledOff.IsZero():
		n.State, n.Since = roundCalledOff, r.CalledOff
	case r.Quiet:
		n.State, n.Since = roundQuiet, r.Ready
	case !r.Cleared.IsZero():
		n.State, n.Since = roundOver, r.Cleared
	case !r.Ready.IsZero():
		n.State, n.Since = roundReady, r.Ready
	case r.Late(now):
		n.State, n.Since = roundLate, r.Due
	case r.Started():
		n.State, n.Since = roundPreparing, r.Due
	default:
		n.State, n.Since = roundDue, r.Due
	}
	if r.Open() {
		n.Prompt = r.Prompt
	}
	return &n
}

// InitiativeDetail is one initiative's page.
type InitiativeDetail struct {
	ID       string                      `json:"id"`
	Name     string                      `json:"name"`
	Title    string                      `json:"title"`
	State    string                      `json:"state"`
	Round    *RoundNote                  `json:"round,omitempty"`
	Brief    string                      `json:"brief_html"`
	Briefed  time.Time                   `json:"briefed,omitzero"`
	Measures []control.MeasureSummary    `json:"measures"`
	Plans    []InitiativePlan            `json:"plans"`
	Findings []control.InitiativeFinding `json:"findings"`
	Files    []FileRow                   `json:"files"`
	Planning []SessionNote               `json:"planning,omitempty"`
	Session  *SessionNote                `json:"session,omitempty"`
}

// InitiativePlan is one of its plans or ideas. Running is one with a session
// open, and Waiting what another unfinished one waits for.
type InitiativePlan struct {
	control.InitiativePlan
	Running bool     `json:"running,omitempty"`
	Waiting []string `json:"waiting,omitempty"`
}

// FileRow is a file's last version, with the ones before it, newest first.
type FileRow struct {
	Name    string    `json:"name"`
	Version int       `json:"version"`
	Size    int64     `json:"size"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
	Earlier []int     `json:"earlier,omitempty"`
}

// SessionNote is the initiative's session: State is what its host shows of it
// while it is open, and Why the reason that it is not.
type SessionNote struct {
	Name       string    `json:"name"`
	Open       bool      `json:"open"`
	Closed     bool      `json:"closed,omitempty"` // by the operator
	Host       string    `json:"host,omitempty"`
	State      string    `json:"state,omitempty"`
	Since      time.Time `json:"since,omitzero"`
	WaitingFor string    `json:"waiting_for,omitempty"`
	Address    string    `json:"address,omitempty"`
	Why        string    `json:"why,omitempty"`
}

func isInitiative(id string) bool { return itemID(id, 'n') }

func registerInitiatives(mux *http.ServeMux, up *upstream) {
	mux.HandleFunc("GET /api/initiatives", func(w http.ResponseWriter, r *http.Request) {
		env, status := up.fresh(r.Context(), up.initiatives)
		reply(w, status, env)
	})
	one := func(route string, serve func(http.ResponseWriter, *http.Request, string)) {
		mux.HandleFunc("GET /api/initiatives/{id}"+route, func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if !isInitiative(id) {
				reply(w, 404, Envelope{Error: "unknown initiative"})
				return
			}
			serve(w, r, id)
		})
	}
	one("", func(w http.ResponseWriter, r *http.Request, id string) {
		env, status := up.fresh(r.Context(), func(ctx context.Context) (any, error) { return up.initiative(ctx, id) })
		reply(w, status, env)
	})
	one("/thread", func(w http.ResponseWriter, r *http.Request, id string) {
		after, ok := count(r.URL.Query().Get("after"))
		if !ok {
			reply(w, 400, Envelope{Error: "after must be an update sequence"})
			return
		}
		env, status := up.fresh(r.Context(), func(ctx context.Context) (any, error) {
			return up.conversation(ctx, id, after, r.URL.Query().Get("all") == "1")
		})
		reply(w, status, env)
	})
	one("/file", up.file)
}

func (u *upstream) initiatives(ctx context.Context) (any, error) {
	got, err := u.call(ctx, control.Request{Op: control.OpInitiatives})
	if err != nil {
		return nil, err
	}
	out := []InitiativeRow{}
	for _, in := range got.Initiatives {
		out = append(out, InitiativeRow{ID: in.ID, Name: in.Name, Title: in.Title, Repo: in.Repo, State: in.State, Running: append([]string{}, in.Running...),
			Plans: in.Plans, Done: in.Done, Ideas: in.Ideas, Round: roundNote(in.Round, u.now()), Moved: in.Moved})
	}
	return out, nil
}

func (u *upstream) initiative(ctx context.Context, id string) (any, error) {
	got, err := u.call(ctx, control.Request{Op: control.OpInitiative, ID: id})
	if err != nil {
		return nil, err
	}
	if got.Initiative == nil {
		return nil, errors.New("the control server sent no initiative")
	}
	v := *got.Initiative
	files := control.Response{}
	if v.Item.Deleted == nil {
		if files, err = u.call(ctx, control.Request{Op: control.OpFileList, ID: id}); err != nil {
			return nil, err
		}
	}
	return initiativeDetail(v, files.Files, u.now()), nil
}

func initiativeDetail(v control.InitiativeView, files []control.InitiativeFile, now time.Time) InitiativeDetail {
	it := v.Item
	out := InitiativeDetail{ID: it.ID, Name: it.Name, Title: it.Title, State: shownState(it), Round: roundNote(v.Round, now),
		Brief: RenderMarkdown(it.Body), Measures: append([]control.MeasureSummary{}, v.Measures...), Plans: []InitiativePlan{},
		Findings: append([]control.InitiativeFinding{}, v.Findings...), Files: fileRows(files), Session: sessionNote(v.Kept)}
	for _, k := range v.Planning {
		out.Planning = append(out.Planning, *sessionNote(&k))
	}
	if n := len(v.Briefs); n > 0 {
		out.Briefed = v.Briefs[n-1].At
	}
	of := func(plans []control.SummaryPlan, id string) (control.SummaryPlan, bool) {
		i := slices.IndexFunc(plans, func(p control.SummaryPlan) bool { return p.ID == id })
		if i < 0 {
			return control.SummaryPlan{}, false
		}
		return plans[i], true
	}
	for _, p := range v.Plans {
		row := InitiativePlan{InitiativePlan: p}
		row.PR = prLink(p.PR)
		_, row.Running = of(v.Running, p.ID)
		if waits, ok := of(v.Waiting, p.ID); ok {
			row.Waiting = waits.Waiting
		}
		out.Plans = append(out.Plans, row)
	}
	return out
}

// fileRows is a row for each file name, in order.
func fileRows(files []control.InitiativeFile) []FileRow {
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b control.InitiativeFile) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), b.Version-a.Version)
	})
	out := []FileRow{}
	for _, f := range files {
		if n := len(out); n > 0 && out[n-1].Name == f.Name {
			out[n-1].Earlier = append(out[n-1].Earlier, f.Version)
			continue
		}
		out = append(out, FileRow{Name: f.Name, Version: f.Version, Size: f.Size, By: f.By, At: f.At})
	}
	return out
}

func sessionNote(k *control.SessionView) *SessionNote {
	if k == nil {
		return nil
	}
	out := SessionNote{Name: k.Name, Open: k.Opened(), Closed: !k.Open, Host: k.Host}
	switch {
	case out.Open:
		out.State, out.Since, out.WaitingFor, out.Address = k.Sight.State, k.OpenedAt, k.Sight.WaitingFor, prLink(k.Sight.Address)
	case !out.Closed:
		out.Why = cmp.Or(k.Waiting, "it is about to open")
	}
	return &out
}

// Conversation is the end of an initiative's thread. Earlier says that
// messages before these are left out, and Next is the cursor for what comes.
type Conversation struct {
	Messages []Message `json:"messages"`
	Earlier  bool      `json:"earlier"`
	Next     int       `json:"next"`
}

// conversation reads an initiative's messages after a cursor: the last
// pageSize of them, or all.
func (u *upstream) conversation(ctx context.Context, id string, after int, all bool) (Conversation, error) {
	out := Conversation{Messages: []Message{}, Next: after}
	for range maxThreadReads {
		page, err := u.call(ctx, control.Request{Op: "updates", ID: id, After: out.Next})
		if err != nil {
			return Conversation{}, err
		}
		out.Messages = append(out.Messages, messagesOf(id, page.Updates)...)
		if n := len(out.Messages) - pageSize; n > 0 && !all {
			out.Messages, out.Earlier = slices.Clone(out.Messages[n:]), true
		}
		if len(page.Updates) > 0 {
			out.Next = page.Updates[len(page.Updates)-1].ID
		}
		if len(page.Updates) < 200 {
			return out, nil
		}
	}
	return Conversation{}, &control.Problem{Status: 502, Message: "thread too long to show"}
}

// filePolicy is a download's own: were it ever shown as a page, it could run,
// load and submit nothing, and has no origin.
const filePolicy = "default-src 'none'; sandbox; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// Each download is whole in memory until the browser has read it: at most
// maxDownloads at once, each with downloadTime to arrive, which is a file at
// the limit over a slow phone link.
const (
	maxDownloads = 2
	downloadTime = 10 * time.Minute
)

// fromElsewhere reports whether a browser says that another site's page made
// the request. It could not read the answer, but the work would be done.
func fromElsewhere(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site != "" && site != "same-origin" && site != "none"
}

// file sends one version of an initiative's file, the last by default, always
// as a download of plain bytes: a session wrote it, and nothing in it or in
// its name may become a page of the dashboard's origin.
func (u *upstream) file(w http.ResponseWriter, r *http.Request, id string) {
	name := r.URL.Query().Get("name")
	version, ok := count(r.URL.Query().Get("version"))
	if name == "" || !ok {
		reply(w, 400, Envelope{Error: "name a file, and a version from 1"})
		return
	}
	if fromElsewhere(r) {
		reply(w, 403, Envelope{Error: "a file is downloaded from the dashboard's own page"})
		return
	}
	select {
	case u.downloads <- struct{}{}:
		defer func() { <-u.downloads }()
	default:
		reply(w, 503, Envelope{Error: "other downloads are running: try again when one ends"})
		return
	}
	data, _, err := control.Download(control.Request{Op: control.OpFileGet, ID: id, Version: version, File: &control.InitiativeFileRequest{Name: name}},
		func(req control.Request) (control.Response, error) { return u.call(r.Context(), req) })
	if err != nil {
		status, message := u.failure(err)
		reply(w, status, Envelope{Error: message})
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", cmp.Or(mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}), "attachment"))
	h.Set("Content-Security-Policy", filePolicy)
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	// The server's own deadline fits a page. A writer without one has none to move.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(downloadTime))
	_, _ = w.Write(data)
}
