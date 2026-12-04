package ui

import (
	"context"
	"encoding/json"
	"net"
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
}

// tailnetPrefixes are the ranges Tailscale assigns node addresses from.
var tailnetPrefixes = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// tailnetTimeout bounds the `tailscale status` call at start.
const tailnetTimeout = 5 * time.Second

// findTailnet reads the machine's Tailscale addresses from its interfaces
// and its MagicDNS name from `tailscale status`. Either may be empty: a
// machine off the tailnet serves loopback only.
func findTailnet() Tailnet {
	addrs, _ := net.InterfaceAddrs()
	t := Tailnet{Addrs: tailnetAddrs(addrs)}
	if len(t.Addrs) == 0 {
		return t
	}
	ctx, cancel := context.WithTimeout(context.Background(), tailnetTimeout)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "tailscale", "status", "--json").Output(); err == nil {
		t.Names = tailnetNames(out)
	}
	return t
}

// tailnetAddrs are the Tailscale node addresses among an interface list.
func tailnetAddrs(addrs []net.Addr) []netip.Addr {
	var out []netip.Addr
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		for _, p := range tailnetPrefixes {
			if p.Contains(ip) {
				out = append(out, ip)
			}
		}
	}
	return out
}

// tailnetNames are the machine's MagicDNS name from `tailscale status
// --json`, in full and as its first label, which MagicDNS also resolves.
func tailnetNames(status []byte) []string {
	var s struct {
		Self struct{ DNSName string }
	}
	if json.Unmarshal(status, &s) != nil {
		return nil
	}
	full := strings.TrimSuffix(s.Self.DNSName, ".")
	if !hostName.MatchString(full) {
		return nil
	}
	short, _, _ := strings.Cut(full, ".")
	if short == full {
		return []string{full}
	}
	return []string{full, short}
}
