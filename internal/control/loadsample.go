package control

import "time"

// LoadSample is how busy a host was at At, by the host's own clock: its
// 1-minute load average, its CPU count and, on a busy host, its busiest
// processes. The coordinator stores one per host per pass.
type LoadSample struct {
	Host  string        `json:"host"`
	At    time.Time     `json:"at"`
	Load1 float64       `json:"load1"`
	CPUs  int           `json:"cpus"`
	Top   []LoadProcess `json:"top,omitempty"`
}

// LoadProcess is one of a busy sample's processes: its share of one CPU, in
// percent, its ID and its command.
type LoadProcess struct {
	CPU     float64 `json:"cpu"`
	PID     int     `json:"pid"`
	Command string  `json:"command"`
}

// loadSampleSchema creates the load samples' table when absent: one row a
// host and time, its at column in timeLayout so text order is time order.
// The at index serves the retention sweep.
const loadSampleSchema = `CREATE TABLE IF NOT EXISTS load_samples (
 host TEXT NOT NULL, at TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(host, at)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS load_samples_at ON load_samples(at);
`

// PutLoadSample stores s, replacing a sample of the same host and time.
func (t *Tx) PutLoadSample(s LoadSample) {
	t.mustWrite()
	s.At = s.At.UTC()
	t.exec("INSERT OR REPLACE INTO load_samples(host,at,data) VALUES(?,?,?)", s.Host, s.At.Format(timeLayout), t.encode(s))
}

// LoadSamples are host's samples taken from from to to, both included,
// oldest first.
func (t *Tx) LoadSamples(host string, from, to time.Time) []LoadSample {
	return fetchAll[LoadSample](t, "SELECT data FROM load_samples WHERE host=? AND at>=? AND at<=? ORDER BY at",
		host, from.UTC().Format(timeLayout), to.UTC().Format(timeLayout))
}

// DeleteLoadSamplesBefore deletes up to limit samples taken before cutoff,
// oldest first, and returns how many it deleted.
func (t *Tx) DeleteLoadSamplesBefore(cutoff time.Time, limit int) int {
	t.mustWrite()
	if t.err != nil {
		return 0
	}
	res, err := t.q.ExecContext(t.ctx, "DELETE FROM load_samples WHERE (host, at) IN (SELECT host, at FROM load_samples WHERE at<? ORDER BY at LIMIT ?)",
		cutoff.UTC().Format(timeLayout), limit)
	t.fail(err)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return int(n)
}

// SawLoad stores the samples one coordinator pass read, one a host, and
// sweeps the expired ones, as every write op does.
func (s Service) SawLoad(samples []LoadSample) error {
	return s.write(func(tx *Tx) error {
		for _, sample := range samples {
			tx.PutLoadSample(sample)
		}
		s.sweepLoadSamples(tx)
		return tx.Err()
	})
}
