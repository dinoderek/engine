package controlrun

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// ReadyEvery is how often the coordinator asks a host about a repo. The host
// answers from its cache until the repo's head or hosts.toml changes, or
// hostops.ReadyTTL passes, so most asks cost one fetch.
const ReadyEvery = 5 * time.Minute

// Readiness asks each host, in the background, whether each coordinated
// repo's sessions can work there (the ready op), and keeps the answers for
// placement. A pass never waits for a probe.
type Readiness struct {
	Client func(hosts.Host) remote.Client
	Now    func() time.Time
	Logf   func(string, ...any)

	mu      sync.Mutex
	entries map[readyAt]*readyEntry
	noted   map[string]bool
	reads   sync.WaitGroup
	// gens are each host's readiness generation as the latest ask read it.
	gens map[string]int
}

// readyAt is a host and a repo ID.
type readyAt struct{ host, repo string }

// readyEntry is the latest answer for a host and repo: the probe's result,
// or why the probe could not run, which replaces the result until one comes.
// gen is the host's readiness generation of the latest ask, and answered
// that of the answer kept.
type readyEntry struct {
	slug          string
	result        *hostops.Readiness
	err           string
	asked         time.Time
	inflight      bool
	gen, answered int
}

func (r *Readiness) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Ask starts a probe of every repo on every host whose last ask is
// ReadyEvery old, unless one is in flight. records are the hosts' saved
// records: a host an upgrade holds is not asked until its hold is lifted,
// and a host whose readiness generation moved on is asked afresh, past its
// own cache, even while an older probe is in flight, whose answer is then
// dropped.
func (r *Readiness) Ask(cfg *hosts.Config, repos []control.Item, records map[string]control.HostRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries, r.noted = map[readyAt]*readyEntry{}, map[string]bool{}
	}
	r.gens = map[string]int{}
	for _, name := range cfg.HostNames() {
		rec := records[name]
		r.gens[name] = rec.ReadyGen
		if rec.Upgrade != nil {
			continue
		}
		for _, repo := range repos {
			key := readyAt{name, repo.ID}
			e := r.entries[key]
			if e == nil {
				// A first ask needs no --fresh: the host's cache answers only
				// for the engine build that probed.
				e = &readyEntry{gen: rec.ReadyGen}
				r.entries[key] = e
			}
			stale := e.gen != rec.ReadyGen
			if !stale && (e.inflight || !e.asked.IsZero() && r.now().Sub(e.asked) < ReadyEvery) {
				continue
			}
			e.inflight, e.asked, e.slug, e.gen = true, r.now(), repo.Slug, rec.ReadyGen
			r.reads.Add(1)
			go r.read(cfg.Hosts[name], key, hostops.ReadyRequest{Repo: repo.Slug, Remote: repo.Remote, Fresh: stale}, rec.ReadyGen)
		}
	}
}

// read asks one host under generation gen. An unreachable host leaves the
// answer as it was: its status already keeps it from taking work. An answer
// to an ask a newer generation superseded is dropped.
func (r *Readiness) read(h hosts.Host, key readyAt, req hostops.ReadyRequest, gen int) {
	defer r.reads.Done()
	res, err := remote.Ready(r.Client(h), req)
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[key]
	if e.gen != gen {
		return
	}
	e.inflight = false
	var unreachable *remote.UnreachableError
	switch {
	case errors.As(err, &unreachable):
	case err != nil:
		e.err, e.answered = err.Error(), gen
		if r.Logf != nil {
			r.Logf("readiness of %s on %s: %v", req.Repo, h.Name, err)
		}
	default:
		e.result, e.err, e.answered = &res, "", gen
	}
}

// Settle waits for the probes in flight.
func (r *Readiness) Settle() { r.reads.Wait() }

// For is host's readiness for each repo asked about, for placement, with
// the generation each answer was asked under: a repo with no answer yet is
// unknown.
func (r *Readiness) For(host string) map[string]reconcile.Readiness {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]reconcile.Readiness{}
	for key, e := range r.entries {
		if key.host != host {
			continue
		}
		switch {
		case e.err != "":
			out[key.repo] = reconcile.Readiness{Known: true, Unready: "its readiness probe could not run: " + e.err, Gen: e.answered}
		case e.result != nil:
			out[key.repo] = reconcile.Readiness{Known: true, Unready: unready(*e.result), Gen: e.answered}
		}
	}
	return out
}

// unready says which checks failed, or nothing when every one passed.
func unready(res hostops.Readiness) string {
	var names []string
	for _, c := range res.Failed() {
		names = append(names, c.Name)
	}
	if len(names) == 0 {
		return ""
	}
	return strings.Join(names, " and ") + " failed (the readiness note has the output)"
}

// readyNote is one note for the operator: the host it is about, the
// repository it concerns, if one, its key and its parts.
type readyNote struct {
	host, item, key string
	parts           control.Parts
}

// notes are the notes for every failure seen and not yet noted: one per host,
// repo, check and output, or per probe error, so a repeat posts nothing. A
// check whose failing output changes from run to run posts on each new
// output. A host whose tmux server's directory is gone gets one per server,
// and a harness a host cannot launch one per host, harness and reason.
func (r *Readiness) notes(fleet reconcile.Fleet) []readyNote {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []readyNote
	add := func(n readyNote) {
		if !r.noted[n.key] {
			out = append(out, n)
		}
	}
	for key, e := range r.entries {
		switch {
		case e.err != "":
			add(readyNote{key.host, key.repo, "readiness/" + key.host + "/" + key.repo + "/error/" + digest(e.err), control.NoticeOf(control.NoticeHost,
				fmt.Sprintf("The readiness probe of %s could not run on %s, so no task of %s is placed there.", e.slug, key.host, e.slug), e.err, "")})
		case e.result != nil:
			for _, c := range e.result.Failed() {
				add(readyNote{key.host, key.repo, "readiness/" + key.host + "/" + key.repo + "/" + digest(c.Name+"\n"+c.Output), failedNote(key.host, *e.result, c)})
			}
		}
	}
	for _, h := range fleet.Hosts {
		if gone := h.Status.TmuxCwdGone; gone != nil && h.Unreachable == "" {
			add(readyNote{h.Name, "", fmt.Sprintf("readiness/%s/tmux-cwd/%d", h.Name, gone.Pid), control.NoticeOf(control.NoticeHost,
				"Host "+h.Name+" is unready: its tmux server's directory is gone.", gone.Reason, "")})
		}
		for _, harness := range slices.Sorted(maps.Keys(h.Status.Unlaunchable)) {
			if why := h.Unlaunchable(harness); why != "" {
				add(readyNote{h.Name, "", "readiness/" + h.Name + "/unlaunchable/" + harness + "/" + digest(why), unlaunchableNote(h.Name, harness, why)})
			}
		}
	}
	return out
}

// unlaunchableNote is the note for a harness whose binary a host cannot
// launch: the pair, the reason, and how to check it again.
func unlaunchableNote(host, harness, why string) control.Parts {
	return control.NoticeOf(control.NoticeHost,
		fmt.Sprintf("Host %s cannot launch %s, so no %s session is placed there.", host, harness, harness),
		control.Paragraphs(why, "Fix the binary, then check it; the next status read finds it."), "engine setup --host "+host)
}

// failedNote is a failed check's note: the host, the repo, the check, its
// output, and how to probe again.
func failedNote(host string, res hostops.Readiness, c hostops.ReadyCheck) control.Parts {
	return control.NoticeOf(control.NoticeHost,
		fmt.Sprintf("Host %s is unready for %s, so none of its tasks is placed there.", host, res.Repo),
		control.Paragraphs(fmt.Sprintf("`%s` failed on the default branch's head %s:", c.Name, shortSHA(res.Head)), c.Output, fmt.Sprintf("Once it is fixed, probe again; otherwise the next probe runs on a new head, a hosts.toml change, or after %s.", hostops.ReadyTTL)),
		"engine setup --host "+host)
}

// postNotes sends every new note. One that fails is retried next pass. A
// key the server already holds, as after a restart, was posted: its body may
// differ only in the head, which the key leaves out.
func (c *Coordinator) postNotes(fleet reconcile.Fleet) {
	for _, n := range c.Ready.notes(fleet) {
		if err := c.hostNotice(n.host, n.item, n.key, n.parts); err != nil && !keyUsed(err) {
			c.log("readiness note %s: %v", n.key, err)
			continue
		}
		c.Ready.mu.Lock()
		if c.Ready.noted == nil {
			c.Ready.noted = map[string]bool{}
		}
		c.Ready.noted[n.key] = true
		c.Ready.mu.Unlock()
	}
}

// keyUsed reports a request key the server holds for another body.
func keyUsed(err error) bool {
	var p *control.Problem
	return errors.As(err, &p) && p.Status == 409 && strings.Contains(p.Message, "request key was already used")
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

func shortSHA(sha string) string { return sha[:min(len(sha), 12)] }
