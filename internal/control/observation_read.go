package control

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// OpObservationRead reads back the observations kept of one gate run
// (docs/gate-observations.md): its ID names the repository, by ID or slug, and
// its Body the run.
const OpObservationRead = "gate-observations-get"

const (
	// maxObservationReply bounds its reply, which only Client.Observations
	// reads: the payload in base64, and the run's facts.
	maxObservationReply = maxObservationBody
	// maxObservationReads is how many the server checks and sends at once.
	maxObservationReads = 2
)

// Why a run that is stored has no observations to give: none are kept or
// they cannot be read, what is kept is not a whole payload of the run, or
// this server or its client does not know their version.
const (
	ReasonObservationsUnavailable = "observations-unavailable"
	ReasonObservationsInvalid     = "observations-invalid"
	ReasonObservationsUnsupported = "observations-unsupported"
)

var (
	errObservationsNone = &Problem{Status: 404, Reason: ReasonObservationsUnavailable,
		Message: "the server holds no observations of this run, which does not mean that no test ran or none failed"}
	errObservationsForeign = &Problem{Status: 404, Reason: ReasonObservationsUnavailable,
		Message: "no execution submitted this run, and only such a run can have observations"}
	errObservationsExpired = &Problem{Status: 404, Reason: ReasonObservationsUnavailable,
		Message: "the run was stored over 14 days ago, and no observations are kept for longer"}
	errObservationsUnread = &Problem{Status: 503, Reason: ReasonObservationsUnavailable,
		Message: "the server cannot read its stored observations"}
	errObservationsInvalid = &Problem{Status: 500, Reason: ReasonObservationsInvalid,
		Message: "what the server holds is not the run's whole observations"}
	errObservationsUnsupported = &Problem{Status: 501, Reason: ReasonObservationsUnsupported,
		Message: "the server does not know the version of the observations it holds"}
	errObservationsOldServer = &Problem{Status: 501, Reason: ReasonObservationsUnsupported,
		Message: "the server is older than this command; upgrade it"}
)

// ObservedRun is a gate-observations-get's reply: the run's facts from its
// stored record, and its payload as kept. Cache is nil when the server could
// not look its cache over.
type ObservedRun struct {
	Repo    string            `json:"repo"`
	Run     string            `json:"run"`
	Task    string            `json:"task"`
	Attempt string            `json:"attempt"`
	Host    string            `json:"host"`
	Commit  string            `json:"commit"`
	Dirty   bool              `json:"dirty"`
	Started time.Time         `json:"started"`
	Seconds float64           `json:"seconds"`
	Result  string            `json:"result"`
	Stored  time.Time         `json:"stored"`
	Expires time.Time         `json:"expires"`
	Payload []byte            `json:"payload"`
	Cache   *ObservationUsage `json:"cache,omitempty"`
}

// ObservationUsage is what the observation cache held at one moment, in
// charged bytes, with its limits: over all repositories, and of the run's
// own. Partial says that it holds more than one look counts.
type ObservationUsage struct {
	Files     int       `json:"files"`
	Bytes     int64     `json:"bytes"`
	Limit     int64     `json:"limit"`
	RepoBytes int64     `json:"repo_bytes"`
	RepoLimit int64     `json:"repo_limit"`
	Oldest    time.Time `json:"oldest,omitzero"`
	Partial   bool      `json:"partial,omitempty"`
}

// readObservations is gate-observations-get. Like the submit it runs outside
// Execute's transactions: the file is read and checked while none is open.
func (s Service) readObservations(a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if r.ID == "" || r.Body == "" || !reflect.DeepEqual(r, Request{Op: r.Op, Key: r.Key, ID: r.ID, Body: r.Body}) {
		return Response{}, problem(400, "%s takes a repository, a run and nothing else", r.Op)
	}
	if max(len(r.Key), len(r.ID), len(r.Body)) > maxObservationName {
		return Response{}, problem(400, "a name is over %d bytes", maxObservationName)
	}
	var run StoredGateRun
	var lanes string
	err := s.Store.Read(context.Background(), func(tx *Tx) error {
		repo, err := repoNamed(tx, r.ID)
		if err != nil {
			return err
		}
		var ok bool
		if run, ok = tx.GateRunOf(repo.ID, r.Body); !ok {
			return cmp.Or(tx.Err(), problem(404, "no such gate run of %s is stored", repo.ID))
		}
		lanes = observedLanes(tx, repo.ID, r.Body)
		return tx.Err()
	})
	if err != nil {
		return Response{}, err
	}
	payload, err := s.keptObservations(run, lanes)
	if err != nil {
		return Response{}, err
	}
	out := ObservedRun{Repo: run.RepoID, Run: run.Run.Run, Task: run.Task, Attempt: run.Attempt, Host: run.Run.Host,
		Commit: run.Run.Commit, Dirty: run.Run.Dirty, Started: run.Run.Started, Seconds: run.Run.Seconds, Result: run.Run.Result,
		Stored: run.Stored, Expires: run.Stored.Add(observationRetention), Payload: payload}
	usage, err := s.Store.observations.usage(run.RepoID, s.observationLimits())
	if err != nil {
		s.logf("look over the observation cache: %v", err)
	} else {
		out.Cache = &usage
	}
	return Response{Observed: &out}, nil
}

// keptObservations is the payload kept of run, whole and of its lanes. It
// gives a reason for a missing file only when the run's record shows one.
func (s Service) keptObservations(run StoredGateRun, lanes string) ([]byte, error) {
	if s.now().Sub(run.Stored) >= observationRetention { // though no sweep has run since
		return nil, errObservationsExpired
	}
	entry, _ := cachedRunOf(run.RepoID, run.Run.Run, run.Stored, 0)
	payload, err := s.Store.observations.read(entry)
	switch {
	case errors.Is(err, fs.ErrNotExist) && (run.Arrival != ArrivalSubmitted || run.Attempt == ""):
		return nil, errObservationsForeign
	case errors.Is(err, fs.ErrNotExist):
		return nil, errObservationsNone
	case err != nil:
		s.logf("read observations of gate run %s: %v", run.Run.Run, err)
		return nil, errObservationsUnread
	}
	set, err := gate.DecodeObservations(payload, nil)
	switch {
	case errors.Is(err, gate.ObservationsUnsupported):
		return nil, errObservationsUnsupported
	case err != nil || set.Run != run.Run.Run || observationLanes(set) != lanes:
		s.logf("observations of gate run %s are not its own or not whole: %v", run.Run.Run, err)
		return nil, errObservationsInvalid
	}
	return payload, nil
}

// usage looks the cache over once, changing nothing. It takes no lock, so a
// file that comes or goes meanwhile may be counted or not.
func (c *observationCache) usage(repo string, lim observationLimits) (ObservationUsage, error) {
	u := ObservationUsage{Limit: lim.bytes, RepoLimit: lim.repo}
	root, err := c.open(false)
	if err != nil {
		return u, err
	}
	defer func() { _ = root.Close() }()
	runs, staged, whole, err := list(root)
	if err != nil {
		return u, err
	}
	u.Files, u.Partial = len(runs)+len(staged), !whole
	for _, r := range append(staged, runs...) {
		u.Bytes += r.bytes
		if r.repo == repo {
			u.RepoBytes += r.bytes
		}
	}
	if len(runs) > 0 {
		u.Oldest = runs[0].stored.UTC()
	}
	return u, nil
}

// Observations reads what the server keeps of repo's run, by a repository's
// ID or slug, once. It alone accepts a reply of over maxBody bytes. The
// caller must still decode the payload.
func (c Client) Observations(ctx context.Context, repo, run string) (ObservedRun, error) {
	if _, err := Endpoint(c.URL); err != nil {
		return ObservedRun{}, err
	}
	// A server without the operation takes it for a write, which needs a key.
	body, err := json.Marshal(Request{Op: OpObservationRead, Key: Secret(), ID: repo, Body: run})
	if err != nil {
		return ObservedRun{}, err
	}
	out, _, err := c.post(ctx, body, maxObservationReply)
	if p, ok := errors.AsType[*Problem](err); ok && p.Status == 400 && strings.HasPrefix(p.Message, unknownOperation) {
		return ObservedRun{}, errObservationsOldServer
	}
	if err != nil {
		return ObservedRun{}, err
	}
	if out.Observed == nil {
		return ObservedRun{}, errors.New("the server's reply holds no observations")
	}
	return *out.Observed, nil
}
