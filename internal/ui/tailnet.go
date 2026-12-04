package ui

import (
	"context"
	"encoding/json"
	"net/netip"
	"os/exec"
	"strings"
	"time"
)

// Tailnet is this machine on its Tailscale network: the addresses the
// dashboard also listens on, and the names it also answers to.
type Tailnet struct {
	Addrs []netip.Addr
	Names []string
	// Why says, when there is no address, what kept the machine off it.
	Why string
}

// tailscaleCLIs are where the Tailscale CLI is looked for: on PATH, then
// inside the macOS app, which does not put it on PATH.
var tailscaleCLIs = []string{"tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"}

// tailnetPrefixes are the ranges Tailscale assigns node addresses from.
var tailnetPrefixes = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// tailnetTimeout bounds the `tailscale status` call at start.
const tailnetTimeout = 5 * time.Second

// findTailnet asks `tailscale status --json` for the machine's Tailscale
// addresses and MagicDNS name. A machine without the CLI, or not connected,
// serves loopback only.
func findTailnet() Tailnet {
	return findTailnetWith(tailscaleCLIs)
}

func findTailnetWith(clis []string) Tailnet {
	for _, cli := range clis {
		path, err := exec.LookPath(cli)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), tailnetTimeout)
		out, err := exec.CommandContext(ctx, path, "status", "--json").Output()
		cancel()
		if err != nil && len(out) == 0 {
			return Tailnet{Why: "tailscale status failed: " + err.Error()}
		}
		return parseTailnet(out)
	}
	return Tailnet{Why: "no tailscale CLI found"}
}

// parseTailnet reads `tailscale status --json`: the node's own addresses,
// kept only inside the ranges Tailscale assigns, and its MagicDNS name in
// full. Only a running node counts. The interfaces are never scanned: a
// carrier or VPN may hand out addresses in 100.64.0.0/10 too.
func parseTailnet(status []byte) Tailnet {
	var s struct {
		BackendState string
		Self         struct {
			DNSName      string
			TailscaleIPs []string
		}
	}
	if json.Unmarshal(status, &s) != nil {
		return Tailnet{Why: "tailscale status is unreadable"}
	}
	if s.BackendState != "Running" {
		return Tailnet{Why: "Tailscale is not connected"}
	}
	var t Tailnet
	for _, a := range s.Self.TailscaleIPs {
		ip, err := netip.ParseAddr(a)
		if err != nil {
			continue
		}
		ip = ip.Unmap()
		for _, p := range tailnetPrefixes {
			if p.Contains(ip) {
				t.Addrs = append(t.Addrs, ip)
			}
		}
	}
	if len(t.Addrs) == 0 {
		t.Why = "Tailscale reports no address"
	}
	// A bare first label is left out: a resolver other than MagicDNS could
	// point it anywhere.
	if name := strings.TrimSuffix(s.Self.DNSName, "."); len(t.Addrs) > 0 && strings.Contains(name, ".") && hostName.MatchString(name) {
		t.Names = []string{name}
	}
	return t
}
