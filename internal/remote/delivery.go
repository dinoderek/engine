package remote

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dinoderek/engine/internal/hostops"
)

// OutdatedError is a host whose engine predates an op, or the Feature of
// one that a request uses. As with a host on another protocol, the caller
// tells the operator to run engine setup there.
type OutdatedError struct{ Host, Op, Feature string }

func (e *OutdatedError) Error() string {
	what := "the " + e.Op + " op"
	if e.Feature != "" {
		what += "'s " + e.Feature
	}
	return fmt.Sprintf("host %s's engine predates %s; run: engine setup --host %s", e.Host, what, e.Host)
}

// PlanBranch has the host create a plan's integration branch on origin,
// delete it, or read its tip without a base (the plan-branch op).
func PlanBranch(client Client, r hostops.PlanBranchRequest) (hostops.Branched, error) {
	switch c := client.(type) {
	case Local:
		return hostops.PlanBranch(c.Deps, r)
	case SSH:
		args := withFlag(withFlag([]string{"--repo", r.Repo, "--branch", r.Branch}, "--base", r.Base), "--remote", r.Remote)
		var reply hostops.Branched
		if !r.Delete {
			return reply, c.callOp("plan-branch", args, &reply)
		}
		// An engine that predates deletion refuses its flag.
		args = append(args, "--delete", "--expected-tip", r.ExpectedTip)
		return reply, c.callNewer("plan-branch", args, "", &reply, newer{"branch deletion", func(reason string) bool {
			return reason == hostops.UnknownOp("plan-branch") || strings.Contains(reason, "flag provided but not defined: -delete")
		}})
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
		if r.Form != hostops.FormRefresh && r.Form != hostops.FormEdit {
			return reply, c.callOp("integrate", args, &reply)
		}
		args = append(withFlag(args, "--refresh-base", r.RefreshBase), "--tree", r.Tree, "--prior-tree", r.PriorTree)
		if r.DocsOnly {
			args = append(args, "--docs-only")
		}
		if r.VerifyOnly {
			args = append(args, "--verify-only")
		}
		return reply, c.callNewer("integrate", args, "", &reply, newer{"focused or documentation-only evidence", func(reason string) bool {
			return reason == hostops.UnknownOp("integrate") || strings.Contains(reason, "flag provided but not defined: -") ||
				strings.Contains(reason, "the form task, sync or acceptance-refresh")
		}})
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
	return s.callNewer(op, args, "", reply, newer{older: func(reason string) bool { return reason == hostops.UnknownOp(op) }})
}

// newer is a feature of an op an older engine lacks, and how to recognize
// that engine's refusal of it.
type newer struct {
	feature string
	older   func(reason string) bool
}

// callNewer is call for a request an older engine may refuse: a refusal
// n recognizes as that engine's is an *OutdatedError naming the feature.
func (s SSH) callNewer(op string, args []string, stdin string, reply any, n newer) error {
	err := s.call(op, args, stdin, reply)
	var refused *hostops.RefusedError
	if errors.As(err, &refused) && n.older(refused.Reason) {
		return &OutdatedError{Host: s.Name, Op: op, Feature: n.feature}
	}
	return err
}

// WorkChecker is a Client that checks a run's work itself, in process.
type WorkChecker interface {
	CheckWork(runID, branch string) (hostops.Work, error)
}

// CheckWork asks the run's own host for its checkout and publication state.
func CheckWork(client Client, runID, branch string) (hostops.Work, error) {
	switch c := client.(type) {
	case Local:
		return hostops.CheckWork(c.Deps, runID, branch)
	case SSH:
		var reply hostops.Work
		return reply, c.callOp("check-work", []string{"--run-id", runID, "--branch", branch}, &reply)
	case WorkChecker:
		return c.CheckWork(runID, branch)
	default:
		return hostops.Work{}, fmt.Errorf("host cannot check work")
	}
}
