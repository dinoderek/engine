package control

import (
	"maps"
	"slices"
	"time"
)

// SlotUse is how a host's slots were used from At until its next record. The
// coordinator stores one whenever it changes.
type SlotUse struct {
	Host string    `json:"host"`
	At   time.Time `json:"at"`
	// Slots and HeavySlots are the host's, and Busy and HeavyBusy how many
	// held a session. A session waiting to merge holds none.
	Slots      int  `json:"slots"`
	Busy       int  `json:"busy"`
	HeavySlots int  `json:"heavy_slots"`
	HeavyBusy  int  `json:"heavy_busy"`
	Paused     bool `json:"paused,omitempty"`
	// Unreachable is a host the pass could not read, and Unread one no pass
	// reads, as while nothing is coordinated: how many slots are busy is
	// unknown for both, and Slots and HeavySlots are the last known.
	Unreachable bool `json:"unreachable,omitempty"`
	Unread      bool `json:"unread,omitempty"`
	// Limited are the host's harnesses at a usage limit.
	Limited []string `json:"limited,omitempty"`
	// Idle is why a free slot is not used; nil when none is free.
	Idle *SlotIdle `json:"idle,omitempty"`
}

// SlotIdle is why a host's free slot is not used: one of the codes below, and
// what it is about.
type SlotIdle struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// The reasons a free slot is not used.
const (
	IdleNothingReady = "nothing-ready"
	IdleNoHeavySlot  = "no-heavy-slot"
	IdleUsageLimit   = "usage-limit"
	IdlePaused       = "paused"
	IdleUnreachable  = "unreachable"
	IdleOther        = "other"
)

// slotUseSchema creates the slot history's table when absent: one row a host
// and change, its at column in timeLayout so text order is time order. The at
// index serves the retention sweep.
const slotUseSchema = `CREATE TABLE IF NOT EXISTS slot_use (
 host TEXT NOT NULL, at TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(host, at)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS slot_use_at ON slot_use(at);
`

// SawSlots records how one coordinator pass found every host's slots, storing
// those that changed, and sweeps the expired records. With nothing
// coordinated no host is read, and each is stored as unread; a host missing
// from a pass that read others has left hosts.toml, and gets one last such
// record.
func (s Service) SawSlots(uses []SlotUse) error {
	return s.write(func(tx *Tx) error {
		current := tx.SlotsNow()
		changed, gone := false, len(uses) > 0 // gone: what no pass read has left
		unread := &SlotIdle{Code: IdleNothingReady, Detail: "nothing is coordinated"}
		if gone {
			unread = &SlotIdle{Code: IdleOther, Detail: "the host is not in hosts.toml"}
		}
		read := map[string]bool{}
		for _, u := range uses {
			read[u.Host] = true
		}
		for _, host := range slices.Sorted(maps.Keys(current)) {
			if !read[host] {
				uses = append(slices.Clip(uses), SlotUse{Host: host, Unread: true, Idle: unread})
			}
		}
		for _, u := range uses {
			last, known := current[u.Host]
			if u.Unreachable || u.Unread {
				u.Slots, u.HeavySlots = last.Slots, last.HeavySlots
			}
			if u.At = last.At; known && fingerprint(u) == fingerprint(last) {
				continue
			}
			u.At, changed = s.now(), true
			current[u.Host] = u
			tx.exec("INSERT OR REPLACE INTO slot_use(host,at,data) VALUES(?,?,?)", u.Host, u.At.Format(timeLayout), tx.encode(u))
		}
		if gone {
			maps.DeleteFunc(current, func(host string, _ SlotUse) bool { return !read[host] })
		}
		if changed {
			tx.exec("INSERT OR REPLACE INTO marks(name,data) VALUES('slots',?)", tx.encode(current))
		}
		s.sweepSlotUse(tx)
		return tx.Err()
	})
}

// SlotsNow is each host's newest slot record, by host, less those that left
// hosts.toml.
func (t *Tx) SlotsNow() map[string]SlotUse {
	if out, ok := fetch[map[string]SlotUse](t, "SELECT data FROM marks WHERE name='slots'"); ok {
		return out
	}
	return map[string]SlotUse{}
}

// SlotUses are host's slot records in force from from to to, oldest first:
// the one that held at from, if it is kept, then each change until to.
func (t *Tx) SlotUses(host string, from, to time.Time) []SlotUse {
	start := from.UTC().Format(timeLayout)
	return fetchAll[SlotUse](t, "SELECT data FROM slot_use WHERE host=?1 AND at<=?3"+
		" AND at>=COALESCE((SELECT at FROM slot_use WHERE host=?1 AND at<=?2 ORDER BY at DESC LIMIT 1), ?2) ORDER BY at",
		host, start, to.UTC().Format(timeLayout))
}

// deleteExpiredSlotUse deletes the oldest records that a later one of their
// host replaced before the cutoff, its first argument, up to its second: the
// record still in force at the cutoff stays, however old.
const deleteExpiredSlotUse = `DELETE FROM slot_use WHERE (host, at) IN (
 SELECT u.host, u.at FROM slot_use u WHERE u.at<?1
  AND EXISTS (SELECT 1 FROM slot_use n WHERE n.host=u.host AND n.at>u.at AND n.at<=?1)
 ORDER BY u.at LIMIT ?2)`

// sweepSlotUse deletes the slot records out of force for longer than
// slotUseRetention, at most slotUseSweepLimit of them.
func (s Service) sweepSlotUse(tx *Tx) {
	tx.mustWrite()
	tx.exec(deleteExpiredSlotUse, s.now().Add(-slotUseRetention).Format(timeLayout), slotUseSweepLimit)
}
