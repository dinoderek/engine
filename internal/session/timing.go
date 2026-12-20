package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// Timing prints progress using operation names and identifiers supplied by
// the caller. Commands, environments and subprocess output stay out of it.
type Timing struct {
	Out        io.Writer
	Now        func() time.Time
	Host, Repo string
}

// Begin reports an operation before it runs and returns its outcome reporter.
func (t Timing) Begin(operation, profile string) func(string, error) {
	if t.Out == nil {
		return func(string, error) {}
	}
	name := fmt.Sprintf("%q", operation)
	for _, field := range []struct{ key, value string }{
		{"host", t.Host}, {"repo", t.Repo}, {"profile", profile},
	} {
		if field.value != "" {
			name += fmt.Sprintf(" %s=%q", field.key, field.value)
		}
	}
	now := t.Now
	if now == nil {
		now = time.Now
	}
	fmt.Fprintf(t.Out, "begin %s\n", name)
	started := now()
	return func(outcome string, err error) {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			outcome = "timeout"
		case errors.Is(err, context.Canceled):
			outcome = "interrupted"
		case err != nil:
			outcome = "failed"
		}
		fmt.Fprintf(t.Out, "end %s elapsed=%s outcome=%s\n", name, now().Sub(started).Round(time.Millisecond), outcome)
	}
}

type operationError struct {
	operation string
	cause     error
}

func (e *operationError) Error() string {
	if errors.Is(e.cause, context.DeadlineExceeded) {
		return e.operation + " timed out"
	}
	return e.operation + " interrupted"
}

func (e *operationError) Unwrap() error { return e.cause }

// TimedError labels a canceled operation without printing the command it ran.
// When a nested operation was named, retain its more specific failure.
func TimedError(operation string, err error) error {
	var named *operationError
	if errors.As(err, &named) {
		return err
	}
	for _, cause := range []error{context.DeadlineExceeded, context.Canceled} {
		if errors.Is(err, cause) {
			return &operationError{operation, cause}
		}
	}
	return err
}

// ExitOutcome is the result of a command that reports its exit code separately.
func ExitOutcome(code int) string {
	if code == 0 {
		return "ok"
	}
	return "failed"
}
