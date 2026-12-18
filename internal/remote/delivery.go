package remote

import (
	"errors"
	"fmt"

	"github.com/dinoderek/engine/internal/hostops"
)

// OutdatedError is a host whose engine predates an op. As with a host on
// another protocol, the caller tells the operator to run engine setup there.
type OutdatedError struct{ Host, Op string }

func (e *OutdatedError) Error() string {
	return fmt.Sprintf("host %s's engine predates the %s op; run: engine setup --host %s", e.Host, e.Op, e.Host)
}

// PlanBranch has the host create a plan's integration branch on origin, or
// read its tip without a base (the plan-branch op).
func PlanBranch(client Client, r hostops.PlanBranchRequest) (hostops.Branched, error) {
	switch c := client.(type) {
	case Local:
		return hostops.PlanBranch(c.Deps, r)
	case SSH:
		args := withFlag(withFlag([]string{"--repo", r.Repo, "--branch", r.Branch}, "--base", r.Base), "--remote", r.Remote)
		var reply hostops.Branched
		return reply, c.callOp("plan-branch", args, &reply)
	default:
		if c, ok := client.(interface {
			PlanBranch(hostops.PlanBranchRequest) (hostops.Branched, error)
		}); ok {
			return c.PlanBranch(r)
		}
		return hostops.Branched{}, fmt.Errorf("host client does not support plan branches")
	}
}

// Integrate has the host fast-forward a plan's integration branch on origin
// to a candidate (the integrate op).
func Integrate(client Client, r hostops.IntegrateRequest) (hostops.Integrated, error) {
	switch c := client.(type) {
	case Local:
		return hostops.Integrate(c.Deps, r)
	case SSH:
		args := withFlag([]string{"--repo", r.Repo, "--branch", r.Branch, "--expected-tip", r.ExpectedTip,
			"--head", r.Head, "--form", r.Form}, "--remote", r.Remote)
		var reply hostops.Integrated
		return reply, c.callOp("integrate", args, &reply)
	default:
		if c, ok := client.(interface {
			Integrate(hostops.IntegrateRequest) (hostops.Integrated, error)
		}); ok {
			return c.Integrate(r)
		}
		return hostops.Integrated{}, fmt.Errorf("host client does not support integration")
	}
}

// withFlag adds the flag and its value when the value is set.
func withFlag(args []string, flag, value string) []string {
	if value == "" {
		return args
	}
	return append(args, flag, value)
}

// callOp is call for an op an older engine may not define: its refusal of
// an unknown op is an *OutdatedError.
func (s SSH) callOp(op string, args []string, reply any) error {
	err := s.call(op, args, "", reply)
	var refused *hostops.RefusedError
	if errors.As(err, &refused) && refused.Reason == hostops.UnknownOp(op) {
		return &OutdatedError{Host: s.Name, Op: op}
	}
	return err
}
