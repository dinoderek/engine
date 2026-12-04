package ui

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestParseTailnetTakesTheNodesOwnAddressesAndFullName(t *testing.T) {
	addrs := func(s ...string) []netip.Addr {
		var out []netip.Addr
		for _, a := range s {
			out = append(out, netip.MustParseAddr(a))
		}
		return out
	}
	for status, want := range map[string]Tailnet{
		`{"BackendState":"Running","Self":{"DNSName":"devbox.tail1234.ts.net.","TailscaleIPs":["100.100.44.60","fd7a:115c:a1e0::303a:2c3c"]}}`: {
			Addrs: addrs("100.100.44.60", "fd7a:115c:a1e0::303a:2c3c"), Names: []string{"devbox.tail1234.ts.net"}},
		`{"BackendState":"Running","Self":{"DNSName":"devbox.","TailscaleIPs":["100.100.44.60"]}}`:                            {Addrs: addrs("100.100.44.60")},
		`{"BackendState":"Running","Self":{"DNSName":"bad name.ts.net.","TailscaleIPs":["100.100.44.60","192.168.1.4","x"]}}`: {Addrs: addrs("100.100.44.60")},
		`{"BackendState":"Running","Self":{"DNSName":"devbox.tail1234.ts.net.","TailscaleIPs":["10.0.0.1"]}}`:                 {Why: "Tailscale reports no address"},
		`{"BackendState":"Stopped","Self":{"DNSName":"devbox.tail1234.ts.net.","TailscaleIPs":["100.100.44.60"]}}`:            {Why: "Tailscale is not connected"},
		`not json`: {Why: "tailscale status is unreadable"},
	} {
		if got := parseTailnet([]byte(status)); !reflect.DeepEqual(got, want) {
			t.Errorf("parseTailnet(%s) = %+v, want %+v", status, got, want)
		}
	}
}

func TestFindTailnetRunsTheFirstCLIItFinds(t *testing.T) {
	dir := t.TempDir()
	script := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ok := script("ok", `echo '{"BackendState":"Running","Self":{"DNSName":"devbox.tail1.ts.net.","TailscaleIPs":["100.100.44.60"]}}'`)
	broken := script("broken", "exit 1")
	missing := filepath.Join(dir, "missing")
	if got := findTailnetWith([]string{missing, ok}); len(got.Addrs) != 1 || !reflect.DeepEqual(got.Names, []string{"devbox.tail1.ts.net"}) {
		t.Errorf("found %+v, want the second CLI's node", got)
	}
	if got := findTailnetWith([]string{broken, ok}); len(got.Addrs) != 0 || !strings.HasPrefix(got.Why, "tailscale status failed") {
		t.Errorf("a failing CLI gave %+v", got)
	}
	if got := findTailnetWith([]string{missing}); got.Why != "no tailscale CLI found" {
		t.Errorf("no CLI gave %+v", got)
	}
}

// get asks the dashboard at addr for path, giving host as the Host header.
func get(t *testing.T, addr, host, path string) int {
	t.Helper()
	req, err := http.NewRequest("GET", "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	return res.StatusCode
}

// startUI runs Main with a fake tailnet and returns the addresses it says
// it serves, once it has said want of them.
func startUI(t *testing.T, args []string, tn Tailnet, want int) (served []string, stderr *syncBuffer) {
	t.Helper()
	fc := newFakeControl(t)
	ctx, cancel := context.WithCancel(context.Background())
	stdout, stderr := &syncBuffer{}, &syncBuffer{}
	done := make(chan int, 1)
	go func() {
		done <- Main(args, Env{Out: stdout, Err: stderr, Context: ctx, Connect: func() (Caller, error) { return fc.client(), nil },
			Tailnet: func() Tailnet { return tn }})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	serving := regexp.MustCompile(`engine ui: serving http://([^/]+)/\n`)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if got := serving.FindAllStringSubmatch(stdout.String(), -1); len(got) >= want {
			for _, m := range got {
				served = append(served, m[1])
			}
			return served, stderr
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Main did not start: %q %q", stdout.String(), stderr.String())
	return nil, nil
}

func TestMainAlsoServesTheTailnetOnTheSamePort(t *testing.T) {
	probe, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback to stand in for a Tailscale address")
	}
	_ = probe.Close()
	tn := Tailnet{Addrs: []netip.Addr{netip.MustParseAddr("::1")}, Names: []string{"devbox.tail1.ts.net"}}
	served, _ := startUI(t, []string{"--listen", "127.0.0.1:0"}, tn, 3)
	if len(served) != 3 {
		t.Fatalf("served %v, want loopback, the address and the name", served)
	}
	_, port, _ := net.SplitHostPort(served[0])
	if want := []string{"[::1]:" + port, "devbox.tail1.ts.net:" + port}; !reflect.DeepEqual(served[1:], want) {
		t.Fatalf("served %v, want %v on the loopback port", served[1:], want)
	}
	tailnet := served[1]
	for host, want := range map[string]int{tailnet: 200, "devbox.tail1.ts.net:" + port: 200, "DEVBOX.TAIL1.TS.NET:" + port: 200, "devbox:" + port: 421, "100.64.0.9:" + port: 421, "evil.example:" + port: 421} {
		if got := get(t, tailnet, host, "/api/plans"); got != want {
			t.Errorf("GET with Host %s = %d, want %d", host, got, want)
		}
	}
}

func TestMainServesLoopbackOnlyWhenLocalOrOffTheTailnet(t *testing.T) {
	tn := Tailnet{Addrs: []netip.Addr{netip.MustParseAddr("::1")}, Names: []string{"devbox"}}
	served, _ := startUI(t, []string{"--listen", "127.0.0.1:0", "--local"}, tn, 1)
	if len(served) != 1 || get(t, served[0], "devbox", "/api/plans") != 421 {
		t.Fatalf("--local served %v, or admitted the Tailscale name", served)
	}
	served, stderr := startUI(t, []string{"--listen", "127.0.0.1:0"}, Tailnet{Why: "Tailscale is not connected"}, 1)
	if len(served) != 1 || get(t, served[0], "devbox", "/api/plans") != 421 || !strings.Contains(stderr.String(), "Tailscale is not connected; serving loopback only") {
		t.Fatalf("off the tailnet served %v, said %q", served, stderr.String())
	}
}
