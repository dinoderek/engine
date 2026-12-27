package remote

import (
	"encoding/json"
	"fmt"

	"github.com/dinoderek/engine/internal/hostops"
)

// SessionKeeper is a Client that runs the kept session ops itself, in
// process.
type SessionKeeper interface {
	OpenSession(hostops.OpenSessionRequest) (hostops.OpenedSession, error)
	ReadSession(hostops.ReadSessionRequest) (hostops.SessionReport, error)
	TypeSession(hostops.TypeSessionRequest) (hostops.TypedSession, error)
	MoveSession(hostops.MoveSessionRequest) (hostops.MovedSession, error)
	CloseSession(hostops.CloseSessionRequest) (hostops.ClosedSession, error)
}

var _ SessionKeeper = Local{}

func (l Local) OpenSession(r hostops.OpenSessionRequest) (hostops.OpenedSession, error) {
	return hostops.OpenSession(l.Deps, r)
}

func (l Local) ReadSession(r hostops.ReadSessionRequest) (hostops.SessionReport, error) {
	return hostops.ReadSession(l.Deps, r)
}

func (l Local) TypeSession(r hostops.TypeSessionRequest) (hostops.TypedSession, error) {
	return hostops.TypeSession(l.Deps, r)
}

func (l Local) MoveSession(r hostops.MoveSessionRequest) (hostops.MovedSession, error) {
	return hostops.MoveSession(l.Deps, r)
}

func (l Local) CloseSession(r hostops.CloseSessionRequest) (hostops.ClosedSession, error) {
	return hostops.CloseSession(l.Deps, r)
}

var _ SessionKeeper = SSH{}

func (s SSH) OpenSession(r hostops.OpenSessionRequest) (reply hostops.OpenedSession, err error) {
	return reply, s.sendRequest("session-open", r, &reply)
}

func (s SSH) ReadSession(r hostops.ReadSessionRequest) (reply hostops.SessionReport, err error) {
	return reply, s.sendRequest("session-read", r, &reply)
}

func (s SSH) TypeSession(r hostops.TypeSessionRequest) (reply hostops.TypedSession, err error) {
	return reply, s.sendRequest("session-type", r, &reply)
}

func (s SSH) MoveSession(r hostops.MoveSessionRequest) (reply hostops.MovedSession, err error) {
	return reply, s.sendRequest("session-move", r, &reply)
}

func (s SSH) CloseSession(r hostops.CloseSessionRequest) (reply hostops.ClosedSession, err error) {
	return reply, s.sendRequest("session-close", r, &reply)
}

// sendRequest runs an op whose request is a JSON object on its standard
// input. A host whose engine predates the op is an *OutdatedError.
func (s SSH) sendRequest(op string, r, reply any) error {
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.callNewer(op, nil, string(body), reply, newer{older: func(reason string) bool { return reason == hostops.UnknownOp(op) }})
}

// KeptSessions is client's kept session ops, or an error when it has none.
func KeptSessions(client Client) (SessionKeeper, error) {
	k, ok := client.(SessionKeeper)
	if !ok {
		return nil, fmt.Errorf("host client does not keep sessions")
	}
	return k, nil
}
