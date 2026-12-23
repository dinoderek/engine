package control

import "fmt"

// Problem carries a stable HTTP status without exposing storage errors.
// Reason, when set, is a stable code a caller can tell the refusal by; the
// response carries it beside the message.
type Problem struct {
	Status  int
	Message string
	Reason  string
}

// ReasonReconcileRefused is attempt reconcile's refusal: the host read did
// not confirm the execution's session gone.
const ReasonReconcileRefused = "reconcile-refused"

// ReasonMoveUnconfirmed is a task move's refusal while the latest pass could
// not read the task's host: the operator must confirm it.
const ReasonMoveUnconfirmed = "move-unconfirmed"

func (e *Problem) Error() string {
	if e.Reason != "" {
		return e.Reason + ": " + e.Message
	}
	return e.Message
}
func problem(status int, format string, args ...any) error {
	return &Problem{Status: status, Message: fmt.Sprintf(format, args...)}
}
