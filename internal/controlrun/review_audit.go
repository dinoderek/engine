package controlrun

import (
	"context"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/remote"
)

const reviewAuditsPerBatch = 3

// RunReviewAudits drains a bounded batch each cycle, independently of
// reconciliation, so a slow host cannot hold up delivery or dispatch.
func (c *Coordinator) RunReviewAudits(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		c.ReviewAudits(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ReviewAudits processes one batch of outstanding deliveries, including
// those whose plans stopped coordinating or whose sessions have been
// released.
func (c *Coordinator) ReviewAudits(ctx context.Context) {
	var due []control.ReviewAudit
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		due = tx.ReviewAuditsDue(c.now(), reviewAuditsPerBatch)
		return tx.Err()
	}); err != nil || len(due) == 0 {
		return
	}
	for _, a := range due {
		if ctx.Err() != nil {
			return
		}
		e, err := c.readReviewAudit(a)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			c.log("review audit %s request %d: %v", a.Task, a.Request, err)
		}
		if err := c.Service.RecordReviewAudit(a, e, err != nil); err != nil {
			c.log("record review audit %s request %d: %v", a.Task, a.Request, err)
		}
	}
}

func (c *Coordinator) readReviewAudit(a control.ReviewAudit) (control.AuditEvidence, error) {
	req := hostops.ReviewAuditRequest{PR: control.PRNumber(a.PR), Head: a.DeliveredHead, Landed: a.LandedCommit,
		Reviewed: a.ReviewedHead, Base: a.Base, Sync: a.Sync}
	if req.Head != "" && (req.Head == req.Reviewed || req.Reviewed == "") {
		return control.AuditEvidence{Head: req.Head, Landed: req.Landed}, nil
	}
	var name string
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		repo, _ := tx.Item(a.Repo)
		req.Repo, req.Remote = repo.Slug, repo.Remote
		at, _ := tx.Attempt(a.Attempt)
		name = at.Host
		return tx.Err()
	}); err != nil {
		return control.AuditEvidence{}, err
	}
	cfg, local, err := c.configuration()
	if err != nil {
		return control.AuditEvidence{}, err
	}
	host, ok := cfg.Hosts[name]
	if !ok {
		host = local
	}
	got, err := remote.ReviewAudit(c.Client(host), req)
	return control.AuditEvidence{Head: got.Head, Landed: got.Landed, Commits: got.Commits}, err
}
