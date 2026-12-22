package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// OpObservationSubmit attaches a gate run's test observations to the run its
// execution has just submitted (docs/gate-observations.md).
const OpObservationSubmit = "gate-observations-submit"

const (
	// observationWindow is how long after a run was stored its observations
	// may arrive.
	observationWindow = 10 * time.Minute
	// observationSweepEvery is how often an idle server sweeps the cache.
	observationSweepEvery = time.Hour
	// maxObservationName bounds each name an upload gives.
	maxObservationName = 200
	// maxObservationBody bounds a gate-observations-submit request: its
	// payload in base64, and its names.
	maxObservationBody = gate.MaxObservationCompressed/3*4 + 64<<10
	// maxObservationUploads is how many of them the server reads and checks
	// at once; the next is refused before its body is read.
	maxObservationUploads = 2
)

// ObservationUpload is a gate-observations-submit: the payload, and the run
// it belongs to as the server must already have it.
type ObservationUpload struct {
	Repo    string    `json:"repo"`
	Run     string    `json:"run"`
	Attempt string    `json:"attempt"`
	Host    string    `json:"host"`
	Started time.Time `json:"started"`
	Payload []byte    `json:"payload"`
}

// ObservationsKept is its reply, the same for the same upload sent again.
type ObservationsKept struct {
	Run     string    `json:"run"`
	Cases   int       `json:"cases"`
	Bytes   int       `json:"bytes"`
	Expires time.Time `json:"expires"`
}

// observationField refuses an upload in any other operation.
func observationField(r Request) error {
	if r.Observations != nil {
		return problem(400, "only %s takes observations", OpObservationSubmit)
	}
	return nil
}

// keepObservations is gate-observations-submit. It runs outside Execute's
// transactions: it only reads the store, so it leaves no receipt or record
// there, and the payload is checked while no transaction is open.
func (s Service) keepObservations(a Actor, r Request) (Response, error) {
	up := r.Observations
	if up == nil || !reflect.DeepEqual(r, Request{Op: r.Op, Key: r.Key, Observations: up}) {
		return Response{}, problem(400, "%s takes observations and nothing else", r.Op)
	}
	if len(up.Payload) > gate.MaxObservationCompressed {
		return Response{}, problem(413, "observations are at most %d bytes", gate.MaxObservationCompressed)
	}
	if max(len(r.Key), len(up.Repo), len(up.Run), len(up.Attempt), len(up.Host)) > maxObservationName {
		return Response{}, problem(400, "a name is over %d bytes", maxObservationName)
	}
	run, lanes, err := s.observedRun(a, *up)
	if err != nil {
		return Response{}, err
	}
	set, err := gate.DecodeObservations(up.Payload, nil)
	if err != nil {
		return Response{}, problem(400, "refused observations: %v", err)
	}
	if set.Run != run.Run.Run || observationLanes(set) != lanes {
		return Response{}, problem(400, "the observations are not of the stored run")
	}
	entry, ok := cachedRunOf(run.RepoID, run.Run.Run, run.Stored, len(up.Payload))
	if !ok {
		return Response{}, errObservationStorage
	}
	in := admission{run: entry, payload: up.Payload, now: s.now(), lim: s.observationLimits(), space: s.FreeSpace, owned: func() error {
		again, _, err := s.observedRun(a, *up)
		if err == nil && !again.Stored.Equal(run.Stored) {
			err = errObservationConflict
		}
		return err
	}}
	if in.space == nil {
		in.space = diskSpace
	}
	if err = s.Store.observations.keep(in); err != nil {
		if _, refused := errors.AsType[*Problem](err); !refused {
			s.logf("observations of gate run %s: %v", run.Run.Run, err)
			err = errObservationStorage
		}
		return Response{}, err
	}
	return Response{Observations: &ObservationsKept{Run: run.Run.Run, Cases: set.Cases, Bytes: len(up.Payload),
		Expires: run.Stored.Add(observationRetention)}}, nil
}

// observedRun is the stored run up claims, and its lanes, if a may attach
// observations to it now: an active execution, to the run it submitted
// itself within observationWindow, named exactly as stored.
func (s Service) observedRun(a Actor, up ObservationUpload) (StoredGateRun, string, error) {
	var run StoredGateRun
	var lanes string
	err := s.Store.Read(context.Background(), func(tx *Tx) error {
		if a.Role != "worker" {
			return problem(403, "%s requires an execution", OpObservationSubmit)
		}
		if err := authorizeExecution(tx, a); err != nil {
			return err
		}
		repo, in, err := submitter(tx, a, up.Repo)
		if err != nil {
			return err
		}
		var ok bool
		if run, ok = tx.GateRunOf(repo.ID, up.Run); !ok {
			return problem(404, "no such gate run is stored")
		}
		if run.Arrival != ArrivalSubmitted || run.Attempt != in.attempt || run.Task != in.task || up.Attempt != in.attempt ||
			run.Run.Host != up.Host || !run.Run.Started.Equal(up.Started) {
			return problem(403, "the gate run is not one this execution submitted")
		}
		if age := s.now().Sub(run.Stored); age < 0 || age > observationWindow {
			return problem(410, "the gate run was not stored in the last %s", observationWindow)
		}
		lanes = observedLanes(tx, repo.ID, up.Run)
		return tx.Err()
	})
	return run, lanes, err
}

// observedLanes are the lanes of the stored run, for which its payload must
// account (observationLanes).
func observedLanes(tx *Tx, repo, run string) string {
	var names []string
	if rows := tx.GateTotalsOf(repo, []string{run})[run]; rows != nil {
		for _, l := range rows.Lanes {
			names = append(names, l.Name)
		}
	}
	return laneNames(names)
}

// observationLanes are the lanes a payload accounts for: those it observed,
// and those it names as left out.
func observationLanes(set gate.ObservationSet) string {
	var names []string
	for _, l := range set.Lanes {
		names = append(names, l.Name)
	}
	for _, l := range set.Limits {
		if l.Limit != gate.LimitSuiteFailure { // an observed lane's
			names = append(names, l.Lane)
		}
	}
	return laneNames(names)
}

func (s Service) observationLimits() observationLimits {
	if s.observationCaps != nil {
		return *s.observationCaps
	}
	return defaultObservationLimits
}

// RunObservationSweep sweeps the observation cache at once and then every
// observationSweepEvery until ctx ends, so what expired goes even while no
// gate runs. It logs a failure once, until it changes.
func (s Service) RunObservationSweep(ctx context.Context) {
	tick := time.NewTicker(observationSweepEvery)
	defer tick.Stop()
	for last := ""; ; {
		said := ""
		if err := s.Store.observations.sweep(s.now(), s.observationLimits()); err != nil {
			said = err.Error()
		}
		if said != "" && said != last {
			s.logf("sweep the observation cache: %s", said)
		}
		last = said
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// SubmitObservations sends up once: unlike Call, it never sends again.
func (c Client) SubmitObservations(ctx context.Context, up ObservationUpload) (ObservationsKept, error) {
	if _, err := Endpoint(c.URL); err != nil {
		return ObservationsKept{}, err
	}
	body, err := json.Marshal(Request{Op: OpObservationSubmit, Observations: &up})
	if err != nil {
		return ObservationsKept{}, err
	}
	out, _, err := c.once(ctx, body)
	if err != nil {
		return ObservationsKept{}, err
	}
	if out.Observations == nil {
		return ObservationsKept{}, errors.New("the server did not say it kept the observations")
	}
	return *out.Observations, nil
}

// observationPrefix is how a request over maxBody must open to be read as a
// gate-observations-submit, as Client writes one: the server then knows,
// before it reads the body, what it is and how long it may be.
const observationPrefix = `{"op":"` + OpObservationSubmit + `"`

// places admits as many requests at a time as it has room for.
type places chan struct{}

// enter takes a place until leave is called, or refuses at once.
func (p places) enter() (leave func(), err error) {
	select {
	case p <- struct{}{}:
		return func() { <-p }, nil
	default:
		return nil, problem(http.StatusServiceUnavailable, "the server is busy with other observations")
	}
}

// decode reads r's request, first taking a place for an upload: before its
// body when it opens as one, else once its operation is known, when it is no
// longer than any other request. leave gives the place back.
func (p places) decode(w http.ResponseWriter, r *http.Request) (req Request, leave func(), err error) {
	body, upload := opensUpload(r.Body)
	r.Body = body
	leave = func() {}
	if upload {
		if leave, err = p.enter(); err != nil {
			return req, func() {}, err
		}
	}
	req, err = decodeRequest(w, r, upload)
	if err != nil || upload || req.Op != OpObservationSubmit {
		return req, leave, err
	}
	if leave, err = p.enter(); err != nil {
		leave = func() {}
	}
	return req, leave, err
}

// opensUpload reports whether body opens as an upload, and returns the body
// whole again.
func opensUpload(body io.ReadCloser) (io.ReadCloser, bool) {
	head := make([]byte, len(observationPrefix))
	n, err := io.ReadFull(body, head)
	rest := io.Reader(body)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		rest = failing{err}
	}
	whole := struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head[:n]), rest), body}
	return whole, string(head[:n]) == observationPrefix
}

// failing is a reader that only fails.
type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }
