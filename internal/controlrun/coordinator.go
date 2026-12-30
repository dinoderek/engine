// Package controlrun is the server's coordinator: each pass reads server
// records and host observations into a reconcile View, and applies the
// actions reconcile.Decide returns.
package controlrun

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// Coordinator has one loop across all requested plans, so dispatches share fleet capacity.
type Coordinator struct {
	Service control.Service
	URL     string
	Home    string
	Client  func(hosts.Host) remote.Client
	// DiagnosisClient reaches a host for a recovery diagnosis or an agent
	// decider, its calls bounded by DiagnosisLimit; Client when nil.
	DiagnosisClient func(hosts.Host) remote.Client
	Logf            func(string, ...any)
	// Config is injected by tests; production loads hosts.toml on every pass.
	Config *hosts.Config
	Host   hosts.Host
	// Resume types continue into a session at a usage limit, or sends the
	// text already left unsent there, passing what it submits to logged
	// before it sends it.
	Resume func(s reconcile.Session, logged func(text string) error) error
	Wake   func(reconcile.Session, string) error
	// Rewake is Wake after one whose outcome is unknown: it first reads the
	// window, sends text left unsent there instead of typing it again, and
	// fails with session.ErrUnsent, touching nothing, when the box holds other
	// text. It calls logged before it sends. Nil types it again.
	Rewake func(s reconcile.Session, text string, logged func(text string) error) error
	// Observer, when set, keeps each pass's host reads for the session view.
	Observer *Observer
	// Board, when set, keeps each pass's fleet for the host-status op.
	Board *HostBoard
	// Ready, when set, probes each host's readiness for each coordinated
	// repo; placement then skips a host until its probe passes.
	Ready *Readiness
	// allowed selects the tasks in the current priority turn.
	allowed map[string]bool
	// notesDue is true until this pass has posted its readiness notes, and
	// limitsDue until it has settled its limit and refused-launch questions.
	notesDue  bool
	limitsDue bool
	// outage is a server outage whose wake is not yet done; keepOutage is
	// set by a pass that could not wake every session it should.
	outage *outage
	// gap is whether no pass ran for a while before this one.
	gap        bool
	keepOutage bool
	// waiting are the ready tasks this pass has not started, in start order,
	// heldBack those it kept from placement (reconcile.HeldBack), seen the hosts as its latest turn read them, and capacity how that turn
	// charged them.
	waiting  []reconcile.Waiting
	heldBack []reconcile.Waiting
	seen     *reconcile.Fleet
	capacity control.PassCapacity
	// raised are what this pass's host calls found to leave an item stuck,
	// by plan, until the plan's own pass records them (decideAndApply).
	raised map[string][]control.Cause
	// sampled are the hosts whose load sample this pass has stored.
	sampled map[string]bool
	// recovery is the effective recovery policy, reloaded with hosts.toml.
	recovery recoveryPolicy
	// Recovery are the incident classes registered for the recovery loop,
	// and loop its state in this process.
	Recovery []RecoveryClass
	loop     *recoveryLoop
	// deciders are the agent decider's runs in this process.
	deciders *deciderLoop
}

// Run reconciles immediately and then periodically until shutdown.
func (c *Coordinator) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := c.Pass(ctx); err != nil {
			c.log("coordinator: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Coordinator) log(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

// Pass reconciles persisted intent; host outages leave executions reserved.
// It first saves its start, so a pass that follows a server outage knows.
func (c *Coordinator) Pass(ctx context.Context) error {
	if err := c.startPass(); err != nil {
		return err
	}
	err := c.reconcilePass(ctx)
	c.cleanUpDropped()
	c.decideQuestions(ctx)
	c.endPass(err)
	return err
}

func (c *Coordinator) reconcilePass(ctx context.Context) error {
	// A plan whose waits are all done starts here, so this pass runs it.
	started, err := c.Service.StartWaiting()
	if err != nil {
		return err
	}
	for _, id := range started {
		c.log("coordinator: started %s: everything it waited on is done", id)
	}
	c.settleDroppedLaunches()
	// No host call is in flight here, so what a drop waited for has ended, or
	// has an outcome a later read finds.
	dropped, err := c.Service.ApplyDrops()
	if err != nil {
		return err
	}
	for _, id := range dropped {
		c.log("coordinator: dropped %s: the merge or launch it waited for has ended", id)
	}
	if err = c.endRefusedDispatches(); err != nil {
		return err
	}
	c.releaseUncoordinated()
	// GitHub times are fetched whether or not anything is coordinated:
	// the last task of a plan merges as its coordination ends.
	c.githubTimes()
	c.archiveSweep()
	c.sealGateRuns()
	ids, repos, err := c.coordinated()
	if err != nil {
		return err
	}
	c.beginRecovery()
	c.raised = map[string][]control.Cause{}
	if len(ids) == 0 {
		// Nothing is coordinated, so nothing is observed.
		c.sawSlots(nil)
		c.sweepTurns()
		c.recover(nil)
		return nil
	}
	cfg, local, err := c.configuration()
	if err != nil {
		c.sweepTurns()
		return c.unconfigured(ids, err)
	}
	c.reloadPolicy(cfg, local.Name)
	c.sweepTurns()
	if c.Ready != nil {
		var records map[string]control.HostRecord
		if err = c.Service.Store.Read(context.Background(), func(tx *control.Tx) error { records = tx.HostRecords(); return nil }); err != nil {
			return err
		}
		c.Ready.Ask(cfg, repos, records)
		c.notesDue = true
	}
	if err = c.checkFinalCI(cfg); err != nil {
		return err
	}
	if err = c.queues(cfg); err != nil {
		return err
	}
	if err = c.integrations(cfg, local); err != nil {
		return err
	}
	if err = c.deliveries(cfg, local); err != nil {
		return err
	}
	c.limitsDue = true
	for _, t := range ids {
		c.allowed = t.allowed
		if t.later {
			err = c.laterTurn(ctx, t, cfg, local)
		} else {
			err = c.passItem(ctx, t.plan, cfg, local)
		}
		if err != nil {
			return err
		}
	}
	if c.seen != nil {
		c.sawSlots(reconcile.SlotUses(*c.seen, c.waiting))
	}
	c.recover(cfg)
	return nil
}

// releaseUncoordinated releases the windows left by moved, stopped or waiting
// attempts that no plan's pass visits (control.Tx.UncoordinatedLeft), as a
// coordinated plan's pass does its own (reconcile.Releases): else the window
// would keep its host's slot. It reads only those attempts' hosts, and a failed
// release is tried again on the next pass.
func (c *Coordinator) releaseUncoordinated() {
	var left []control.Attempt
	if err := read(c.Service.Store, func(tx *control.Tx) error { left = tx.UncoordinatedLeft(); return nil }); err != nil {
		c.log("uncoordinated releases: %v", err)
		return
	}
	if len(left) == 0 {
		return
	}
	cfg, local, err := c.configuration()
	if err != nil {
		c.log("uncoordinated releases: %v", err)
		return
	}
	var names, tasks []string
	for _, at := range left {
		if _, configured := cfg.Hosts[at.Host]; configured {
			names, tasks = append(names, at.Host), append(tasks, at.Item)
		}
	}
	if len(names) == 0 {
		return
	}
	slices.Sort(names)
	fleet := c.readHosts(cfg, local, slices.Compact(names))
	slices.Sort(tasks)
	if err = read(c.Service.Store, func(tx *control.Tx) error {
		v := reconcile.View{Fleet: fleet}
		for _, id := range slices.Compact(tasks) {
			item, _ := tx.Item(id)
			v.Tasks = append(v.Tasks, withSession(tx, item, fleet))
		}
		if err := tx.Err(); err != nil {
			return err
		}
		for _, act := range reconcile.Releases(v) {
			if err := c.apply(tx, act, cfg); err != nil {
				c.log("%s %s: %v", act.Kind, act.Item, err)
			}
		}
		return nil
	}); err != nil {
		c.log("uncoordinated releases: %v", err)
	}
}

// sweepTurns releases the finalisation turns that lapsed, even while no
// plan is coordinated: a held turn holds its repository's merge queue. It
// runs after the policy's reload, so a turn recovery handles is kept from
// the first pass after a restart.
func (c *Coordinator) sweepTurns() {
	if err := c.Service.SweepDecisions(); err != nil {
		c.log("decisions: %v", err)
	}
	if err := c.Service.SweepFinalTurns(c.keepTurn); err != nil {
		c.log("finalisation turns: %v", err)
	}
}

// coordinated are dispatch turns in priority order,
// and their repositories in root number order.
func (c *Coordinator) coordinated() (ids []turn, repos []control.Item, err error) {
	err = read(c.Service.Store, func(tx *control.Tx) error {
		roots := tx.CoordinatedItems()
		ids = schedule(tx, roots)
		seen := map[string]bool{}
		for _, root := range roots {
			if repo, _ := tx.Item(root.Repo); repo.ID != "" && !seen[repo.ID] {
				seen[repo.ID] = true
				repos = append(repos, repo)
			}
		}
		return nil
	})
	return ids, repos, err
}

func (c *Coordinator) passItem(ctx context.Context, id string, cfg *hosts.Config, local hosts.Host) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Each plan sees launches from the previous plan.
	if err := c.reconcileDispatches(id, c.fleet(cfg, local), cfg); err != nil {
		return err
	}
	// Recovery may have launched or adopted a session after the first observation.
	fleet := c.fleet(cfg, local)
	if c.notesDue {
		c.postNotes(fleet)
		c.notesDue = false
	}
	if c.limitsDue {
		c.sawLimits(fleet)
		c.sawRefusals(fleet)
		c.limitsDue = false
	}
	if err := c.settleTurns(fleet); err != nil {
		return err
	}
	// The pass decides and applies on one view of the records, as of after
	// the merge queue ran; each write inside it commits on its own.
	return read(c.Service.Store, func(tx *control.Tx) error { return c.decideAndApply(ctx, tx, id, fleet, cfg) })
}

// decideAndApply decides root id's actions on tx and applies them.
func (c *Coordinator) decideAndApply(ctx context.Context, tx *control.Tx, id string, fleet reconcile.Fleet, cfg *hosts.Config) error {
	// A failed read leaves zero values: never record or decide on them.
	root, _ := tx.Item(id)
	if err := tx.Err(); err != nil {
		return err
	}
	mergeCapacity(tx, &fleet)
	if err := tx.Err(); err != nil {
		return err
	}
	c.Observer.Record(tx, fleet)
	c.Board.Record(tx, fleet, c.Ready)
	if !root.Coordinating {
		return nil
	}
	v := c.view(tx, id, fleet)
	if err := tx.Err(); err != nil {
		return err
	}
	v.Allowed = c.allowed
	c.sawWaits(tx, v, false)
	handled := c.observeRecovery(tx, v)
	acts := reconcile.Suppress(reconcile.Decide(v), handled)
	if err := c.keepObservations(v); err != nil {
		return err
	}
	if err := c.wakeMessages(tx, v, cfg); err != nil {
		c.log("wake messages: %v", err)
	}
	if err := c.wakeOutage(v, cfg); err != nil {
		c.keepOutage = true
		c.log("wake after outage: %v", err)
	}
	released := true
	for _, act := range acts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A stop never abandons a window it failed to release.
		if act.Kind == reconcile.Stop && !released {
			continue
		}
		act.Seen = fleet.Now
		if err := c.apply(tx, act, cfg); err != nil {
			c.log("%s %s: %v", act.Kind, act.Item, err)
			released = released && act.Kind != reconcile.Release
		}
	}
	if err := c.raiseTurns(root); err != nil {
		return err
	}
	return c.Service.SawCauses(id, append(reconcile.Causes(v, handled, tx.Causes(id)), c.raised[id]...))
}

// fleet is readFleet, keeping what it saw of each host.
func (c *Coordinator) fleet(cfg *hosts.Config, local hosts.Host) reconcile.Fleet {
	f := c.readFleet(cfg, local)
	c.sawTmux(f)
	c.sawReach(f)
	c.sawLoad(f)
	return f
}

// readFleet is readHosts of every host.
func (c *Coordinator) readFleet(cfg *hosts.Config, local hosts.Host) reconcile.Fleet {
	return c.readHosts(cfg, local, cfg.HostNames())
}

// readHosts reads each named host's status, one call per host, all at once.
func (c *Coordinator) readHosts(cfg *hosts.Config, local hosts.Host, names []string) reconcile.Fleet {
	f := reconcile.Fleet{Now: c.now(), Local: local.Name, DefaultHarness: cfg.DefaultHarness, HarnessRatio: cfg.HarnessRatio, QuotaThresholds: cfg.QuotaThresholds, Heavy: cfg.HeavyCapabilities, CheckKeyHost: cfg.CheckAPIKeyHost}
	if c.Service.Store != nil {
		if err := read(c.Service.Store, func(tx *control.Tx) error { f.BeforePoll = tx.NewestUpdate(); return tx.Err() }); err != nil {
			f.BeforePoll = 0
		}
	}
	f.Caps, f.Hosts = harnessCaps(cfg), loadHosts(cfg, names, c.Client)
	for i := range f.Hosts {
		if c.Ready != nil {
			f.Hosts[i].Ready = c.Ready.For(f.Hosts[i].Name)
		}
	}
	return f
}

func harnessCaps(cfg *hosts.Config) map[string]int {
	caps := map[string]int{}
	for name, h := range cfg.Harnesses {
		caps[name] = h.MaxSessions
	}
	return caps
}

// loadHosts reads each named host's status, one call per host, all at once.
func loadHosts(cfg *hosts.Config, names []string, client func(hosts.Host) remote.Client) []reconcile.HostLoad {
	loads := make([]reconcile.HostLoad, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			h := cfg.Hosts[name]
			st, err := client(h).Status()
			loads[i] = reconcile.Load(h.Name, h.Harnesses, h.Capabilities, st, err)
		})
	}
	wg.Wait()
	return loads
}

func (c *Coordinator) configuration() (*hosts.Config, hosts.Host, error) {
	if c.Config != nil {
		return c.Config, c.Host, nil
	}
	return hosts.Open(hosts.ConfigDir(c.Home))
}

// notice tells the operator p, once per item and key: its parts, whose join
// is the update's body.
func (c *Coordinator) notice(id, key string, p control.Parts) error {
	return c.say(id, key, p, control.Request{Recipient: "operator"})
}

// hostNotice is a notice about host, for that host's log; id is a repository
// it concerns, or empty.
func (c *Coordinator) hostNotice(host, id, key string, p control.Parts) error {
	return c.say(id, key, p, control.Request{Recipient: "operator", Host: host})
}

// thread records p on the item's thread under key, addressed to no one.
func (c *Coordinator) thread(id, key string, p control.Parts) error {
	return c.say(id, key, p, control.Request{})
}

// say sends p as to, a request that names whom it is addressed to.
func (c *Coordinator) say(id, key string, p control.Parts, to control.Request) error {
	to.Op, to.ID, to.Key, to.Parts = "say", id, "notice/"+id+"/"+key, p
	_, err := c.Service.Execute(control.Actor{Name: "coordinator", Role: "coordinator"}, to)
	return err
}

func (c *Coordinator) change(id, state string) error {
	out, err := c.Service.Execute(control.Actor{Name: "coordinator", Role: "coordinator"}, control.Request{Op: "get", ID: id})
	if err != nil {
		return err
	}
	if out.Item.State == state {
		return nil
	}
	_, err = c.Service.Execute(control.Actor{Name: "coordinator", Role: "coordinator"}, control.Request{
		Op: "state", ID: id, State: state, Version: out.Item.Version, Key: fmt.Sprintf("state/%s/%d/%s", id, out.Item.Version, state)})
	return err
}
