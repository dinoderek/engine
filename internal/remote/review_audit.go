package remote

import (
	"fmt"
	"strconv"

	"github.com/dinoderek/engine/internal/hostops"
)

// ReviewAudit asks the host to read the delivered commits.
func ReviewAudit(client Client, r hostops.ReviewAuditRequest) (hostops.ReviewAuditReply, error) {
	switch c := client.(type) {
	case Local:
		return hostops.ReviewAudit(c.Deps, r)
	case SSH:
		args := []string{"--repo", r.Repo, "--remote", r.Remote, "--pr", strconv.Itoa(r.PR),
			"--head", r.Head, "--landed", r.Landed, "--reviewed", r.Reviewed, "--base", r.Base}
		if r.Sync {
			args = append(args, "--sync")
		}
		var reply hostops.ReviewAuditReply
		return reply, c.callOp("review-audit", args, &reply)
	default:
		if c, ok := client.(interface {
			ReviewAudit(hostops.ReviewAuditRequest) (hostops.ReviewAuditReply, error)
		}); ok {
			return c.ReviewAudit(r)
		}
		return hostops.ReviewAuditReply{}, fmt.Errorf("host client does not read review audits")
	}
}
