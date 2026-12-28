package control

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

const (
	// gateRowRetention is how long a stored run's test rows and file
	// coverage rows are kept, and gateRowSweepLimit caps the rows one write
	// deletes. gateBlockSweepLimit caps the blocks, each of which can hold a
	// whole run's.
	gateRowRetention    = 90 * 24 * time.Hour
	gateRowSweepLimit   = 1000
	gateBlockSweepLimit = 10
	// GateRunsLimit is how many runs a gate-runs read returns unless it
	// asks for another number, and MaxGateRunsLimit the most it may ask
	// for. gateRunsReply bounds the runs' encoded bytes in one reply, well
	// within the client's response limit: older runs past it are left out.
	GateRunsLimit    = 300
	MaxGateRunsLimit = 500
	gateRunsReply    = 1 << 20
	// maxRunHead bounds a record's run row, lane rows and total coverage
	// rows, encoded: what a gate-runs read returns of a run, so one run
	// always fits its reply.
	maxRunHead = 64 << 10
	// GateRunDir is the archive's folder of a run's gate records, each
	// named <run id>.jsonl, and maxArchivedGateBytes bounds the records one
	// upload's ingest reads, newest first, so an upload of many large
	// records cannot hold the store's writer long.
	GateRunDir           = "gate-runs/"
	maxArchivedGateBytes = 64 << 20
	// summaryWriter is a run built from a run summary's writer.
	summaryWriter = "engine serve"
)

// gateOrigin is where a record came from: how it arrived, and the task and
// attempt whose credential or archive brought it, when known.
type gateOrigin struct {
	arrival, task, attempt string
}

// ingestGate stores rec under repo and returns the stored run. A run the
// repository already has stays as it is, unless the run summary built it
// and rec is a record. A record an attempt brought also replaces the run
// the attempt's run summary built for the same start.
func (s Service) ingestGate(tx *Tx, repo Item, rec gate.Record, in gateOrigin) StoredGateRun {
	if old, ok := tx.GateRunOf(repo.ID, rec.Run.Run); ok && (old.Arrival != ArrivalSummary || in.arrival == ArrivalSummary) {
		return old
	}
	if in.attempt != "" && in.arrival != ArrivalSummary {
		tx.DeleteGateRun(repo.ID, summaryRunID(in.attempt, rec.Run.Started))
	}
	now := s.now()
	rec.Run.Started = rec.Run.Started.UTC()
	run := StoredGateRun{Run: rec.Run, RepoID: repo.ID, Arrival: in.arrival, Task: in.task, Attempt: in.attempt, Stored: now}
	tx.PutGateRun(run, rec, now.Add(gateRowRetention))

	s.sweepGateRows(tx)
	return run
}

// sweepGateRows deletes the test and file coverage rows past their
// retention, at most gateRowSweepLimit of them and gateBlockSweepLimit
// blocks.
func (s Service) sweepGateRows(tx *Tx) {
	tx.DeleteExpiredGateRows(s.now(), gateRowSweepLimit)
}

// submitGate is gate-submit: it stores the record in r.Body, returning the
// stored run, whose ID is the run's reference, judged by what the server
// knows now. It stores nothing for a
// record over gate.MaxSize (413), an invalid one (400, naming its line and
// field, or whose head is over maxRunHead), a repository the server does
// not know (404), or one the caller may not submit for (403).
func (s Service) submitGate(tx *Tx, a Actor, r Request) (Response, error) {
	if len(r.Body) > gate.MaxSize {
		return Response{}, problem(413, "a gate record is at most %d bytes; this one is %d", gate.MaxSize, len(r.Body))
	}
	rec, err := decodeGate([]byte(r.Body))
	if err != nil {
		return Response{}, problem(400, "invalid gate record: %v", err)
	}
	repo, in, err := submitter(tx, a, rec.Run.Repo)
	if err != nil {
		return Response{}, err
	}
	runs := []StoredGateRun{newGateJudge(tx).judged(s.ingestGate(tx, repo, rec, in))}
	tx.addOverlaps(runs)
	run := runs[0]
	return Response{Gate: &run}, nil
}

// submitter is the repository a gate-submit stores its record under, and
// where the record came from. The operator may submit for any registered
// repository; an execution only for its own task's, which, with its
// attempt, the stored run carries, whatever the request names.
func submitter(tx *Tx, a Actor, slug string) (Item, gateOrigin, error) {
	in := gateOrigin{arrival: ArrivalSubmitted}
	switch a.Role {
	case "operator":
		repo, ok := tx.RepoBySlug(slug)
		if !ok {
			return Item{}, in, problem(404, "no repository %s is registered", slug)
		}
		return repo, in, nil
	case "worker":
		at, _ := tx.Attempt(a.Attempt)
		task, _ := tx.Item(at.Item)
		repo, _ := tx.Item(task.Repo)
		if task.Kind != "task" || repo.Kind != "repo" || repo.Slug != slug {
			return Item{}, in, problem(403, "an execution may submit gate records only for its own task's repository")
		}
		in.task, in.attempt = task.ID, at.ID
		return repo, in, nil
	}
	return Item{}, in, problem(403, "gate-submit requires the operator or an execution")
}

// repoNamed is the registered repository with ref as its ID or slug.
func repoNamed(tx *Tx, ref string) (Item, error) {
	repo, ok := tx.Item(ref)
	if !ok || repo.Kind != "repo" {
		if repo, ok = tx.RepoBySlug(ref); !ok {
			return Item{}, problem(404, "no repository %s is registered", ref)
		}
	}
	return repo, nil
}

// readGateRuns is gate-runs, the operator's read of a repository's stored
// runs, newest first, each judged, with its lane rows and total coverage
// rows. The
// repository is named by its ID or its slug.
func (s Service) readGateRuns(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	repo, err := repoNamed(tx, r.ID)
	if err != nil {
		return Response{}, err
	}
	runs := tx.GateRunsOf(repo.ID, cmp.Or(r.Limit, GateRunsLimit))
	tx.addOverlaps(runs)
	ids := make([]string, len(runs))
	for i, run := range runs {
		ids[i] = run.Run.Run
	}
	totals := tx.GateTotalsOf(repo.ID, ids)
	out := Response{GateRuns: []StoredGateRun{}}
	size := 0
	judge := newGateJudge(tx)
	for _, run := range runs {
		run = judge.judged(run)
		if t := totals[run.Run.Run]; t != nil {
			run.Lanes, run.Coverage = t.Lanes, t.Coverage
		}
		size += len(Encode(run))
		if size > gateRunsReply && len(out.GateRuns) > 0 {
			out.GateRunsCut = true
			break
		}
		out.GateRuns = append(out.GateRuns, run)
	}
	return out, nil
}

// gateFields refuses a limit outside the gate reads, or a
// gate-runs limit out of range; reportQueryOf checks a gate-report's.
func gateFields(r Request) error {
	switch {
	case r.Limit != 0 && r.Op != "gate-runs" && r.Op != "gate-report" && r.Op != "gate-adoption":
		return problem(400, "only gate-runs, gate-report and gate-adoption take a limit")
	case r.Op == "gate-runs" && (r.Limit < 0 || r.Limit > MaxGateRunsLimit):
		return problem(400, "a gate-runs limit is 1–%d", MaxGateRunsLimit)
	}
	return nil
}

// gateFiles are the gate records an archive upload holds, each a file
// named GateRunDir<run id>.jsonl, newest run first: run IDs start with
// their time.
func gateFiles(files []ArchiveBlob) []ArchiveBlob {
	var out []ArchiveBlob
	for _, f := range files {
		run, ok := strings.CutPrefix(f.Name, GateRunDir)
		run, jsonl := strings.CutSuffix(run, ".jsonl")
		if ok && jsonl && run != "" && !strings.Contains(run, "/") {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b ArchiveBlob) int { return strings.Compare(b.Name, a.Name) })
	return out
}

// decodeGate decodes a record and refuses one whose head (its run row,
// lane rows and total coverage rows) encodes to over maxRunHead bytes.
func decodeGate(data []byte) (gate.Record, error) {
	rec, err := gate.Decode(data)
	if err != nil {
		return rec, err
	}
	head := []any{rec.Run, rec.Lanes}
	for _, c := range rec.Coverage {
		if c.Scope == gate.ScopeTotal {
			head = append(head, c)
		}
	}
	if n := len(Encode(head)); n > maxRunHead {
		return gate.Record{}, fmt.Errorf("its run row, lane rows and totals are %d bytes, over the %d a run's may be", n, maxRunHead)
	}
	return rec, nil
}

// decodeArchived is the record a gzipped archive file holds.
func decodeArchived(f ArchiveBlob) (gate.Record, error) {
	if f.Size > gate.MaxSize {
		return gate.Record{}, fmt.Errorf("%d bytes, over the %d a record may hold", f.Size, gate.MaxSize)
	}
	zr, err := gzip.NewReader(bytes.NewReader(f.Gzip))
	if err != nil {
		return gate.Record{}, err
	}
	data, err := io.ReadAll(io.LimitReader(zr, gate.MaxSize+1))
	if err != nil {
		return gate.Record{}, err
	}
	if len(data) > gate.MaxSize {
		return gate.Record{}, fmt.Errorf("over the %d bytes a record may hold", gate.MaxSize)
	}
	return decodeGate(data)
}

// ingestUpload stores the gate runs an attempt's archive upload brings:
// each record its archive holds, newest first, arrival archived, until
// they pass maxArchivedGateBytes; and the run its run summary names,
// unless the server has a record of a run with that start (summaryKnown).
// A record it cannot use is logged and skipped; the upload goes on.
func (s Service) ingestUpload(tx *Tx, at Attempt, files []ArchiveBlob, summary *gate.Summary) {
	task, _ := tx.Item(at.Item)
	repo, ok := tx.Item(task.Repo)
	if !ok || repo.Kind != "repo" {
		return
	}
	var starts []time.Time
	read := int64(0)
	for _, f := range gateFiles(files) {
		read += f.Size
		rec, err := archivedRecord(f, repo, read)
		if err != nil {
			s.logf("gate run %s of %s, attempt %s: skipped: %v", f.Name, task.ID, at.ID, err)
			continue
		}
		starts = append(starts, rec.Run.Started)
		s.ingestGate(tx, repo, rec, gateOrigin{arrival: ArrivalArchived, task: task.ID, attempt: at.ID})
	}
	if summary == nil || len(summary.Lanes) == 0 || summary.Started.IsZero() || summaryKnown(tx, repo, at, summary.Started, starts) {
		return
	}
	rec, err := summaryRecord(repo, at, *summary)
	if err != nil {
		s.logf("gate run of %s's run summary, attempt %s: skipped: %v", task.ID, at.ID, err)
		return
	}
	s.ingestGate(tx, repo, rec, gateOrigin{arrival: ArrivalSummary, task: task.ID, attempt: at.ID})
}

// archivedRecord is the record an archive's gate file holds, once the
// upload's records read so far, read bytes, are within their bound, and the
// record is of the run its name says and of repo.
func archivedRecord(f ArchiveBlob, repo Item, read int64) (gate.Record, error) {
	if read > maxArchivedGateBytes {
		return gate.Record{}, fmt.Errorf("past the %d bytes of records one upload's are read", maxArchivedGateBytes)
	}
	rec, err := decodeArchived(f)
	run := strings.TrimSuffix(strings.TrimPrefix(f.Name, GateRunDir), ".jsonl")
	switch {
	case err != nil:
		return rec, err
	case rec.Run.Run != run:
		return rec, fmt.Errorf("the record is of run %s", rec.Run.Run)
	case rec.Run.Repo != repo.Slug:
		return rec, fmt.Errorf("the record is of repository %s, not %s", rec.Run.Repo, repo.Slug)
	}
	return rec, nil
}

// summaryKnown reports whether the server has a record of the gate run an
// attempt's run summary names, which started at started: one the attempt
// brought, one its upload holds (starts), or one of the repository's on the
// attempt's host.
func summaryKnown(tx *Tx, repo Item, at Attempt, started time.Time, starts []time.Time) bool {
	if slices.ContainsFunc(starts, started.Equal) {
		return true
	}
	if _, ok := tx.GateRunOfAttempt(at.ID, started); ok {
		return true
	}
	return slices.ContainsFunc(tx.GateRunsStartedAt(repo.ID, started), func(r StoredGateRun) bool { return r.Run.Host == at.Host })
}

// summaryRecord is the record of the gate run a run summary names: its
// start, and each lane's result and seconds at level lane, on its
// attempt's host and branch, with the run's seconds and result as
// gate.Summary.Resolve settles them. It fails for a summary Resolve refuses.
func summaryRecord(repo Item, at Attempt, g gate.Summary) (gate.Record, error) {
	resolved, err := g.Resolve()
	if err != nil {
		return gate.Record{}, err
	}
	run := gate.Run{Kind: gate.KindRun, Format: gate.Format, Run: summaryRunID(at.ID, g.Started), Repo: repo.Slug, Host: at.Host,
		Branch: at.Branch, Started: g.Started.UTC(), Seconds: resolved.Seconds, Result: resolved.Result, Top: []gate.Process{}, Writer: summaryWriter}
	rec := gate.Record{Lanes: make([]gate.Lane, len(resolved.Lanes))}
	names := make([]string, len(resolved.Lanes))
	for i, l := range resolved.Lanes {
		rec.Lanes[i] = gate.Lane{Kind: gate.KindLane, Name: l.Lane, Seconds: l.Seconds, Result: gate.Pass, Level: gate.LevelLane}
		if !l.Passed {
			rec.Lanes[i].Result = gate.Fail
		}
		names[i] = l.Lane
	}
	run.Lanes = gate.LaneSet(names)
	rec.Run = run
	return rec, gate.Validate(rec)
}

// summaryRunID is the ID of the run an attempt's run summary built for a
// gate run that started at started, the same however often it is posted.
func summaryRunID(attempt string, started time.Time) string {
	return "summary-" + attempt + "-" + started.UTC().Format("20060102T150405.000000000Z")
}

// logf logs through the service's Logf, when it has one.
func (s Service) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}
