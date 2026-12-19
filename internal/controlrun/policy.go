package controlrun

import (
	"fmt"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
)

// recoveryPolicy is the coordinator's effective recovery policy and what its
// reads of hosts.toml's [recovery] table said. Until a read, it is
// recovery.Off. The pass loop owns it.
type recoveryPolicy struct {
	policy recovery.Policy
	// good is set once a read found a valid table.
	good bool
	// failing is the current error, empty while the table is valid; since
	// is when the current run of errors began, which keys its alerts.
	failing string
	since   time.Time
	// alerted holds the alert keys sent in the current run of errors.
	alerted map[string]bool
}

// RecoveryPolicy is the effective recovery policy: the last valid
// [recovery] table read, or recovery.Off before one. Only the pass loop
// reads it.
func (c *Coordinator) RecoveryPolicy() recovery.Policy {
	if !c.recovery.good {
		return recovery.Off()
	}
	return c.recovery.policy
}

// reloadPolicy takes the policy a successful read of hosts.toml states. An
// invalid [recovery] table keeps the last good policy, or recovery.Off before
// one, and tells the operator once per distinct error in each run of
// errors: fixing the table ends the run, so breaking it again alerts again.
func (c *Coordinator) reloadPolicy(cfg *hosts.Config) {
	p := &c.recovery
	if cfg.RecoveryErr == nil {
		if !p.good || p.policy.Revision != cfg.Recovery.Revision || p.failing != "" {
			c.log("recovery policy: revision %s, mode %s", cfg.Recovery.Revision, cfg.Recovery.Mode)
		}
		p.policy, p.good, p.failing, p.alerted = cfg.Recovery, true, "", nil
		return
	}
	why := cfg.RecoveryErr.Error()
	if p.failing == "" {
		p.since, p.alerted = c.now(), map[string]bool{}
	}
	p.failing = why
	key := fmt.Sprintf("recovery-policy/%d/%s", p.since.UnixNano(), digest(why))
	if p.alerted[key] {
		return
	}
	if err := c.notice("", key, policyNote(why, p.good, p.policy.Revision)); err != nil && !keyUsed(err) {
		c.log("recovery policy note: %v", err)
		return
	}
	p.alerted[key] = true
}

// policyNote tells the operator the [recovery] table is invalid and which
// policy the coordinator runs instead.
func policyNote(why string, good bool, revision string) control.Parts {
	lead := "The [recovery] table in hosts.toml is invalid, so recovery stays legacy: no autonomous action until it is fixed."
	if good {
		lead = fmt.Sprintf("The [recovery] table in hosts.toml is invalid, so the coordinator keeps its last good recovery policy, revision %s.", revision)
	}
	return control.NoticeOf(control.NoticeHost, lead,
		control.Paragraphs(why, "Coordination carries on. Fix the table; the coordinator rereads hosts.toml on its next pass that coordinates work."), "")
}
