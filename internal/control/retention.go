package control

import "time"

const (
	// receiptRetention is how long a request key's stored response replays.
	receiptRetention = 7 * 24 * time.Hour
	// receiptSweepLimit caps the receipts one write deletes, so a backlog
	// drains across writes and none runs long.
	receiptSweepLimit = 100
	// loadSampleRetention is how long a host's load sample is kept, and
	// loadSampleSweepLimit caps the samples one write deletes.
	loadSampleRetention  = 14 * 24 * time.Hour
	loadSampleSweepLimit = 500
	// slotUseRetention is how long a slot record out of force is kept, and
	// slotUseSweepLimit caps the records one write deletes.
	slotUseRetention  = 90 * 24 * time.Hour
	slotUseSweepLimit = 500
)

type receipt struct {
	Digest   string   `json:"digest"`
	Response Response `json:"response"`
}

// deleteExpiredReceipts deletes the oldest receipts written before its first
// argument, up to its second, keeping a dispatch receipt of an unended attempt.
const deleteExpiredReceipts = `DELETE FROM receipts WHERE key IN (
 SELECT r.key FROM receipts r WHERE r.created<? AND (r.attempt='' OR NOT EXISTS (
  SELECT 1 FROM attempts a WHERE a.id=r.attempt AND a.state<>'ended'))
 ORDER BY r.created LIMIT ?)`

// DeleteExpiredReceipts deletes up to limit receipts written before cutoff,
// oldest first, and returns how many it deleted. A dispatch receipt whose
// attempt has not ended stays, since an interrupted dispatch recovers from
// its token. It reads the created index from its oldest end, never every
// receipt.
func (t *Tx) DeleteExpiredReceipts(cutoff time.Time, limit int) int {
	t.mustWrite()
	if t.err != nil {
		return 0
	}
	res, err := t.q.ExecContext(t.ctx, deleteExpiredReceipts, cutoff.UTC().Format(createdLayout), limit)
	t.fail(err)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return int(n)
}

// sweep is the retention every write op runs before it looks up its
// request key, so a key whose receipt has expired is a new request. It also
// deletes expired load samples, slot records and gate rows.
func (s Service) sweep(tx *Tx) {
	tx.DeleteExpiredReceipts(s.now().Add(-receiptRetention), receiptSweepLimit)
	s.sweepLoadSamples(tx)
	s.sweepSlotUse(tx)
	s.sweepGateRows(tx)
	tx.sweepFileParts(s.now().Add(-filePartLifetime))
}

// sweepLoadSamples deletes the load samples older than loadSampleRetention,
// oldest first, at most loadSampleSweepLimit of them.
func (s Service) sweepLoadSamples(tx *Tx) {
	tx.DeleteLoadSamplesBefore(s.now().Add(-loadSampleRetention), loadSampleSweepLimit)
}
