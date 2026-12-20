package controlrun

import (
	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
)

// sawLoad stores the load sample of each host f read that has not had one
// stored this pass: a pass reads the fleet more than once, and keeps one
// sample a host. A host that was unreachable, or whose reply has no sample,
// stores none.
func (c *Coordinator) sawLoad(f reconcile.Fleet) {
	var samples []control.LoadSample
	for _, h := range f.Hosts {
		if h.Unreachable != "" || h.Status.Load == nil || c.sampled[h.Name] {
			continue
		}
		samples = append(samples, loadSample(h.Name, *h.Status.Load))
	}
	if len(samples) == 0 {
		return
	}
	if err := c.Service.SawLoad(samples); err != nil {
		c.log("load samples: %v", err)
		return
	}
	if c.sampled == nil {
		c.sampled = map[string]bool{}
	}
	for _, s := range samples {
		c.sampled[s.Host] = true
	}
}

// loadSample is host's sample as the server stores it.
func loadSample(host string, s hostops.LoadSample) control.LoadSample {
	out := control.LoadSample{Host: host, At: s.At, Load1: s.Load1, CPUs: s.CPUs}
	for _, p := range s.Top {
		out.Top = append(out.Top, control.LoadProcess{CPU: p.CPU, PID: p.PID, Command: p.Command})
	}
	return out
}

// sealGateRuns seals the gate runs that ended more than five minutes ago,
// whether or not anything is coordinated.
func (c *Coordinator) sealGateRuns() {
	if _, err := c.Service.SealGateRuns(); err != nil {
		c.log("gate runs: %v", err)
	}
}
