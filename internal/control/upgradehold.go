package control

import (
	"errors"
	"strings"
	"time"
)

// UpgradeHold is an `engine upgrade` run's hold on a host: placement starts
// nothing new there, and a dispatch is refused, until the run's setup of the
// host passes. It is the upgrade's own, apart from the operator's and
// recovery's pause, which it never sets or lifts. Run names the upgrade and
// Commit the engine it brings the host to.
type UpgradeHold struct {
	Run    string    `json:"run"`
	Commit string    `json:"commit"`
	Since  time.Time `json:"since"`
}

// UpgradeRequest is an upgrade op's hold or release: the run, the commit,
// and for a hold the hosts it holds. A release names its run or its commit.
// On a start or an end it is instead what the run changes (UpgradeRun):
// Before, Commit as its After, Titles and Changes, each optional.
type UpgradeRequest struct {
	Run    string   `json:"run,omitempty"`
	Commit string   `json:"commit,omitempty"`
	Hosts  []string `json:"hosts,omitempty"`

	Before  string   `json:"before,omitempty"`
	Titles  []string `json:"titles,omitempty"`
	Changes int      `json:"changes,omitempty"`
}

// UpgradeRelease is the upgrade op's stage that lifts a host's hold.
const UpgradeRelease = "release"

// HoldForUpgrade holds each of hosts for run, which upgrades them to
// commit, in one transaction. The new engine writes it while the server is
// stopped, before its first pass can place work on a host it has not set
// up. A hold of an earlier run is replaced, so a rerun reconciles what an
// interrupted one left; a repeat of the same run keeps its time. Each hold
// moves the host's readiness generation on.
func (s Service) HoldForUpgrade(run, commit string, hosts []string) error {
	if run == "" || commit == "" || len(hosts) == 0 {
		return errors.New("an upgrade hold names its run, its commit and the hosts it holds")
	}
	return s.write(func(tx *Tx) error {
		for _, host := range hosts {
			rec := tx.Host(host)
			since := s.now()
			if rec.Upgrade != nil && rec.Upgrade.Run == run {
				since = rec.Upgrade.Since
			}
			rec.Upgrade, rec.ReadyGen = &UpgradeHold{Run: run, Commit: commit, Since: since}, rec.ReadyGen+1
			tx.PutHost(host, rec)
		}
		return nil
	})
}

// minCommit is the shortest commit prefix a release by commit names: an
// engine built by go install knows only its pseudo-version's 12.
const minCommit = 7

// releaseUpgrade lifts host's hold when it is the run's, or the commit's (a
// prefix of at least minCommit), as setup asks once the host's required
// steps pass. Any other hold stays, and
// so do the operator's and recovery's pauses. A lifted hold moves the host's
// readiness generation on: every answer asked before it, cached on the host
// or still in flight, no longer places work there.
func (s Service) releaseUpgrade(tx *Tx, r Request) (Response, error) {
	u := r.Upgrade
	if r.ID == "" || u == nil || (u.Run == "") == (u.Commit == "") || len(u.Hosts) > 0 {
		return Response{}, problem(400, "an upgrade release names one host and either its run or its commit")
	}
	rec := tx.Host(r.ID)
	change := HostChange{Name: r.ID}
	if h := rec.Upgrade; h != nil && (u.Run != "" && h.Run == u.Run || len(u.Commit) >= minCommit && strings.HasPrefix(h.Commit, u.Commit)) {
		change.Released = h
		rec.Upgrade, rec.ReadyGen = nil, rec.ReadyGen+1
		tx.PutHost(r.ID, rec)
	}
	change.Paused, change.PausedAt, change.Upgrade = rec.Paused, rec.PausedAt, rec.Upgrade
	return Response{Host: &change}, nil
}

// liftUpgrade is the operator's resume lifting an upgrade's hold too: the
// override for a host whose setup cannot pass.
func liftUpgrade(tx *Tx, host string) {
	if rec := tx.Host(host); rec.Upgrade != nil {
		rec.Upgrade, rec.ReadyGen = nil, rec.ReadyGen+1
		tx.PutHost(host, rec)
	}
}

// upgradeField refuses an upgrade request on any operation but upgrade, and
// on it one with another stage's fields.
func upgradeField(r Request) error {
	switch u := r.Upgrade; {
	case u == nil:
		return nil
	case r.Op != "upgrade":
		return problem(400, "only the upgrade op takes an upgrade request")
	case r.State != UpgradeRelease:
		return u.markable()
	case u.Before != "" || len(u.Titles) > 0 || u.Changes != 0:
		return problem(400, "an upgrade release takes no changes")
	}
	return nil
}
