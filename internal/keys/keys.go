// Package keys is engine key: enrolling, rotating, checking and trying a
// named API key, declared under hosts.toml's [api_keys], on this host.
//
// It stays harness-agnostic: the harness's adapter (harness.APIKeyed) names
// the key home and writes, reads and tries the login in it, while this
// package refuses a key this host may not hold before reading any input,
// checks every path's type, mode and owner, and swaps a rotated login in
// only once it is staged and checked. A failed enrollment leaves the login
// already there as it was. Nothing here prints, logs or keeps the key.
package keys

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
)

// Limits on the harness's commands: a local status read; an enrollment,
// which may wait on a secret manager piping the key in; and the smoke's one
// real request.
const (
	localLimit  = time.Minute
	enrollLimit = 5 * time.Minute
	smokeLimit  = 3 * time.Minute
)

// Deps is what engine key reads and runs.
type Deps struct {
	// Home is the user's home: hosts.toml and the host file are under it.
	Home      string
	Harnesses harness.Adapters
	// UID is the account that must own every path.
	UID      int
	In       io.Reader
	Out, Err io.Writer
}

// target is one declared key, for one harness, on this host.
type target struct {
	name, harness string
	adapter       harness.APIKeyed
	bin           string
	at            place
}

// local is this host's config.
type local struct {
	cfg  *hosts.Config
	host hosts.Host
}

func open(d Deps) (local, error) {
	cfg, host, err := hosts.Open(hosts.ConfigDir(d.Home))
	return local{cfg, host}, err
}

// resolve finds the key called name for the harness called want, or for the
// one harness the declaration lists and this host runs when want is empty.
// It refuses a name that is not declared, a key not declared for this host,
// and a harness this host does not run or that cannot hold a key.
func (l local) resolve(d Deps, name, want string) (target, error) {
	if !hosts.ValidAPIKeyName(name) {
		return target{}, fmt.Errorf("%q is not a key name: letters, digits, - and _", name)
	}
	key, ok := l.cfg.APIKeys[name]
	switch {
	case !ok:
		return target{}, fmt.Errorf("api key %q is not declared under [api_keys] in hosts.toml", name)
	case !slices.Contains(key.Hosts, l.host.Name):
		return target{}, fmt.Errorf("api key %q is not declared for this host, %s: its hosts are %s", name, l.host.Name, strings.Join(key.Hosts, ", "))
	}
	h, err := l.pick(name, key, want)
	if err != nil {
		return target{}, err
	}
	adapter, ok := harness.Keyed(d.Harnesses, h)
	if !ok {
		return target{}, fmt.Errorf("api key %q: harness %q cannot run on a named API key", name, h)
	}
	bin, err := l.host.BinPath(h, d.Home)
	if err != nil {
		return target{}, err
	}
	return target{name: name, harness: h, adapter: adapter, bin: bin, at: place{home: adapter.KeyHome(name), file: adapter.KeyFile()}}, nil
}

// pick is the harness to hold the key: want, else the only one of the key's
// harnesses that this host runs.
func (l local) pick(name string, key hosts.APIKey, want string) (string, error) {
	if want != "" {
		if err := l.cfg.CheckAPIKey(name, want); err != nil {
			return "", err
		}
		if !l.host.Runs(want) {
			return "", fmt.Errorf("this host, %s, does not run harness %q", l.host.Name, want)
		}
		return want, nil
	}
	var here []string
	for _, h := range key.Harnesses {
		if l.host.Runs(h) {
			here = append(here, h)
		}
	}
	switch len(here) {
	case 0:
		return "", fmt.Errorf("this host, %s, runs none of api key %q's harnesses: %s", l.host.Name, name, strings.Join(key.Harnesses, ", "))
	case 1:
		return here[0], nil
	}
	return "", fmt.Errorf("api key %q is declared for %s, which this host runs: pass --harness", name, strings.Join(here, " and "))
}

// Readiness is one declared key's state on this host, for one harness.
type Readiness struct {
	Name, Harness string
	// Err is why a session could not start on the key here, or nil.
	Err error
}

// Status reads, without the network, whether each key declared for this
// host is ready for each of its harnesses that this host runs, in name
// order. It never makes a request on a key.
func Status(ctx context.Context, d Deps) ([]Readiness, error) {
	l, err := open(d)
	if err != nil {
		return nil, err
	}
	return l.status(ctx, d, false), nil
}

// HostStatus reads each declared key on the configured host. It includes
// unready entries for declared harnesses that the host does not run.
func HostStatus(ctx context.Context, d Deps, cfg *hosts.Config, host hosts.Host) []Readiness {
	return (local{cfg: cfg, host: host}).status(ctx, d, true)
}

func (l local) status(ctx context.Context, d Deps, fleet bool) []Readiness {
	var out []Readiness
	for _, name := range slices.Sorted(maps.Keys(l.cfg.APIKeys)) {
		key := l.cfg.APIKeys[name]
		if !slices.Contains(key.Hosts, l.host.Name) {
			continue
		}
		for _, h := range key.Harnesses {
			if !fleet && !l.host.Runs(h) {
				continue
			}
			r := Readiness{Name: name, Harness: h}
			if t, err := l.resolve(d, name, h); err != nil {
				r.Err = err
			} else {
				r.Err = t.ready(ctx, d.UID)
			}
			out = append(out, r)
		}
	}
	return out
}

// Ready reads, without the network, whether the key called name can run a
// session of the harness called h on this host: the key is declared for
// this host and h, h's adapter runs on named keys, and the key home's paths
// and login pass. A host spawn checks it before opening a window.
func Ready(ctx context.Context, d Deps, name, h string) error {
	l, err := open(d)
	if err != nil {
		return err
	}
	t, err := l.resolve(d, name, h)
	if err != nil {
		return err
	}
	return t.ready(ctx, d.UID)
}

// ready checks the key home's paths, then the adapter's local read of its
// login.
func (t target) ready(ctx context.Context, uid int) error {
	if err := t.at.check(uid); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, localLimit)
	defer cancel()
	return t.adapter.KeyReady(ctx, t.bin, t.at.home)
}

// enroll writes the key read from key as the target's login: the adapter's
// login runs in a stage beside the key home, the staged file is checked,
// then renamed over the home's. Any failure removes the stage and leaves the
// home as it was. rotated is true when a login was there before.
func (t target) enroll(ctx context.Context, uid int, key io.Reader) (rotated bool, err error) {
	if err := t.at.prepare(uid); err != nil {
		return false, err
	}
	_, err = os.Lstat(t.at.login())
	rotated = err == nil
	if err := t.at.clearStages(); err != nil {
		return rotated, err
	}
	stage, err := os.MkdirTemp(t.at.parent(), stagePrefix(t.name))
	if err != nil {
		return rotated, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	ctx, cancel := context.WithTimeout(ctx, enrollLimit)
	defer cancel()
	staged := place{home: stage, file: t.at.file}
	if err := t.adapter.EnrollKey(ctx, t.bin, stage, key); err != nil {
		return rotated, err
	}
	if err := checkPath(staged.login(), false, fileMode, uid); err != nil {
		return rotated, fmt.Errorf("the new login: %w", err)
	}
	if err := t.adapter.KeyReady(ctx, t.bin, stage); err != nil {
		return rotated, fmt.Errorf("the new login: %w", err)
	}
	return rotated, t.at.swapIn(staged.login())
}

// smoke tries the key with one real request, once it is ready.
func (t target) smoke(ctx context.Context, uid int) (ready, passed error) {
	if err := t.ready(ctx, uid); err != nil {
		return err, nil
	}
	ctx, cancel := context.WithTimeout(ctx, smokeLimit)
	defer cancel()
	return nil, t.adapter.SmokeKey(ctx, t.bin, t.at.home)
}
