package control

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// scaled are the real limits divided by 64, but for the free space, for
// payloads divided alike.
var scaled = observationLimits{bytes: defaultObservationLimits.bytes / 64, repo: defaultObservationLimits.repo / 64,
	files: defaultObservationLimits.files, free: defaultObservationLimits.free}

// A full run's payload over 64, and an impacted run's, whose charge is all
// blocks and metadata: at this scale it counts for far more than its share,
// so there are few. 2.5 MiB allows for 63,000 cases less regular than any
// measured.
const (
	scaledFull     = 5 << 19 / 64
	scaledImpacted = 1 << 10
)

// month drives one cache day by day, checking its bounds at every admission.
type month struct {
	t    *testing.T
	c    *observationCache
	now  time.Time
	runs int
	free uint64
}

// day admits full runs and impacted ones of repo over 24 hours, and returns
// how many the cache refused for space.
func (m *month) day(full, impacted int, repos ...string) (refused int) {
	m.t.Helper()
	n := full + impacted
	for i := range n {
		m.now = m.now.Add(24 * time.Hour / time.Duration(n))
		for _, repo := range repos {
			size := scaledFull
			if i%n >= full {
				size = scaledImpacted
			}
			m.runs++
			data := bytes.Repeat([]byte{byte(m.runs)}, size)
			entry, _ := cachedRunOf(repo, fmt.Sprint("run-", m.runs), m.now, size)
			err := m.c.keep(admission{run: entry, payload: data, now: m.now, lim: scaled, owned: func() error { return nil },
				space: func(string) (uint64, error) { return m.free, nil }})
			switch {
			case errors.Is(err, errObservationSpace):
				refused++
			case err != nil:
				m.t.Fatal(err)
			}
			for _, repo := range repos {
				if u := m.usage(repo); u.Bytes > scaled.bytes || u.RepoBytes > scaled.repo || u.Files > scaled.files {
					m.t.Fatalf("over its limits: %+v", u)
				}
			}
		}
	}
	return refused
}

func (m *month) usage(repo string) ObservationUsage {
	m.t.Helper()
	u, err := m.c.usage(repo, scaled)
	if err != nil {
		m.t.Fatal(err)
	}
	return u
}

// window is how far back repo's oldest kept run was stored.
func (m *month) window(repo string) time.Duration {
	m.t.Helper()
	root, err := m.c.open(false)
	if err != nil {
		m.t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	runs, _, _, err := list(root)
	at := slices.IndexFunc(runs, func(r cachedRun) bool { return r.repo == repo })
	if err != nil || at < 0 {
		m.t.Fatalf("%s holds nothing: %v", repo, err)
	}
	return m.now.Sub(runs[at].stored)
}

// Ten full runs and five impacted ones a day settle at 14 days' worth, well
// under the repository's share, and stay there. A second repository that
// writes far more fills its own share and sheds its own runs, never the
// first's. A disk short of space keeps what is there and refuses the rest;
// a new process carries on from the directory; and an idle cache empties.
func TestTheCacheSettlesUnderAMonthOfGates(t *testing.T) {
	t.Parallel()
	m := &month{t: t, c: newCache(t), now: cacheNow, free: 1 << 40}
	for range 15 {
		m.day(10, 5, "r1")
	}
	steady, window := m.usage("r1"), m.window("r1")
	if window < 13*day || window >= 14*day || steady.RepoBytes > scaled.repo*9/10 {
		t.Fatalf("a window of %s in %+v", window, steady)
	}
	t.Logf("steady: %d files, %d of %d bytes", steady.Files, steady.RepoBytes, steady.RepoLimit)
	m.day(10, 5, "r1")
	if u := m.usage("r1"); u.RepoBytes != steady.RepoBytes || u.Files != steady.Files {
		t.Errorf("a day later %+v, want %+v", u, steady)
	}

	m.day(100, 0, "r2")
	m.day(100, 0, "r2")
	m.day(10, 5, "r1")
	if u, w := m.usage("r1"), m.window("r1"); w < 13*day || u.RepoBytes > steady.RepoBytes {
		t.Errorf("beside a busy repository the first has %s in %+v", w, u)
	}
	if w := m.window("r2"); w > 3*day {
		t.Errorf("the busy repository keeps %s", w)
	}

	before := m.usage("r1").Files
	m.free = scaled.free
	if refused := m.day(1, 1, "r1"); refused != 2 || m.usage("r1").Files > before {
		t.Errorf("a disk at its floor took %d of 2", 2-refused)
	}
	m.free = 1 << 40
	m.c = &observationCache{dir: m.c.dir}
	if refused := m.day(1, 1, "r1"); refused != 0 {
		t.Errorf("with space again and after a restart %d refused", refused)
	}

	m.now = m.now.Add(14 * day)
	if err := m.c.sweep(m.now, scaled); err != nil {
		t.Fatal(err)
	}
	if u := m.usage("r1"); u.Files != 0 || u.Bytes != 0 {
		t.Errorf("idle for 14 days it holds %+v", u)
	}
}
