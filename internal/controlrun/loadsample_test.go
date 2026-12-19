package controlrun

import (
	"context"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// sampling is a host whose every status read takes a new load sample, a
// second after the last, as a real host's does; a nil sample is a host
// whose engine predates it.
type sampling struct {
	*host
	sample *hostops.LoadSample
	reads  int
}

func (s *sampling) Status() (hostops.Status, error) {
	st, err := s.host.Status()
	s.reads++
	if s.sample != nil {
		next := *s.sample
		next.At = next.At.Add(time.Duration(s.reads) * time.Second)
		st.Load = &next
	}
	return st, err
}

func storedSamples(t *testing.T, c *Coordinator, name string) []control.LoadSample {
	t.Helper()
	var out []control.LoadSample
	from, to := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := c.Service.Store.Read(context.Background(), func(tx *control.Tx) error {
		out = tx.LoadSamples(name, from, to)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// A pass reads each host more than once, and stores one sample a host that
// replied with one: none for a host of an older engine, or one unreachable.
func TestAPassStoresOneLoadSampleAHost(t *testing.T) {
	t.Parallel()
	c, devbox, _, _, _ := setup(t)
	at := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	full := func() *host {
		return &host{status: hostops.Status{TmuxKnown: true, TmuxStart: 1000}, launches: map[string]hostops.ControlRequest{}}
	}
	fleet := map[string]*sampling{
		"devbox": {host: devbox, sample: &hostops.LoadSample{At: at, Load1: 1, CPUs: 4}},
		"mac": {host: full(), sample: &hostops.LoadSample{At: at, Load1: 30, CPUs: 8,
			Top: []hostops.Process{{CPU: 99, PID: 12, Command: "go"}}}},
		"old":  {host: full()},
		"gone": {host: &host{outage: true}, sample: &hostops.LoadSample{At: at, Load1: 1, CPUs: 1}},
	}
	for _, name := range []string{"mac", "old", "gone"} {
		c.Config.Hosts[name] = hosts.Host{Name: name, Harnesses: []string{"claude"}, MaxSessions: 1}
	}
	c.Client = func(h hosts.Host) remote.Client { return fleet[h.Name] }
	pass(t, c)
	if fleet["mac"].reads < 2 {
		t.Fatalf("a pass read mac %d times: the test proves nothing", fleet["mac"].reads)
	}
	if got := storedSamples(t, c, "devbox"); len(got) != 1 || got[0].Load1 != 1 || got[0].CPUs != 4 || len(got[0].Top) != 0 {
		t.Errorf("devbox: %+v", got)
	}
	mac := storedSamples(t, c, "mac")
	if len(mac) != 1 || mac[0].Load1 != 30 || len(mac[0].Top) != 1 || mac[0].Top[0] != (control.LoadProcess{CPU: 99, PID: 12, Command: "go"}) {
		t.Errorf("mac: %+v", mac)
	}
	for _, name := range []string{"old", "gone"} {
		if got := storedSamples(t, c, name); len(got) != 0 {
			t.Errorf("%s stored %+v", name, got)
		}
	}
	// The next pass stores the next sample.
	pass(t, c)
	if got := storedSamples(t, c, "mac"); len(got) != 2 || !got[1].At.After(mac[0].At) {
		t.Errorf("mac after two passes: %+v", got)
	}
}
