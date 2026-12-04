package ui

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestTailnetAddrsKeepOnlyTailscaleRanges(t *testing.T) {
	cidr := func(s string) net.Addr {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		ip, _, _ := net.ParseCIDR(s)
		n.IP = ip
		return n
	}
	got := tailnetAddrs([]net.Addr{cidr("127.0.0.1/8"), cidr("192.168.1.4/24"), cidr("100.100.44.60/32"), cidr("100.128.0.1/32"),
		cidr("fd7a:115c:a1e0::303a:2c3c/48"), cidr("fe80::1/64"), &net.TCPAddr{}})
	want := []netip.Addr{netip.MustParseAddr("100.100.44.60"), netip.MustParseAddr("fd7a:115c:a1e0::303a:2c3c")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tailnet addresses = %v, want %v", got, want)
	}
}

func TestTailnetNamesFromStatus(t *testing.T) {
	for status, want := range map[string][]string{
		`{"Self":{"DNSName":"devbox.tail1234.ts.net."}}`: {"devbox.tail1234.ts.net", "devbox"},
		`{"Self":{"DNSName":"devbox"}}`:                  {"devbox"},
		`{"Self":{"DNSName":""}}`:                        nil,
		`{"Self":{"DNSName":"bad name.ts.net."}}`:        nil,
		`not json`: nil,
	} {
		if got := tailnetNames([]byte(status)); !reflect.DeepEqual(got, want) {
			t.Errorf("tailnetNames(%s) = %v, want %v", status, got, want)
		}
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
	tn := Tailnet{Addrs: []netip.Addr{netip.MustParseAddr("::1")}, Names: []string{"devbox.tail1.ts.net", "devbox"}}
	served, _ := startUI(t, []string{"--listen", "127.0.0.1:0"}, tn, 4)
	if len(served) != 4 {
		t.Fatalf("served %v, want loopback, the address and both names", served)
	}
	_, port, _ := net.SplitHostPort(served[0])
	if want := []string{"[::1]:" + port, "devbox.tail1.ts.net:" + port, "devbox:" + port}; !reflect.DeepEqual(served[1:], want) {
		t.Fatalf("served %v, want %v on the loopback port", served[1:], want)
	}
	tailnet := served[1]
	for host, want := range map[string]int{tailnet: 200, "devbox.tail1.ts.net:" + port: 200, "DEVBOX:" + port: 200, "100.64.0.9:" + port: 421, "evil.example:" + port: 421} {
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
	served, stderr := startUI(t, []string{"--listen", "127.0.0.1:0"}, Tailnet{}, 1)
	if len(served) != 1 || get(t, served[0], "devbox", "/api/plans") != 421 || !strings.Contains(stderr.String(), "no Tailscale address") {
		t.Fatalf("off the tailnet served %v, said %q", served, stderr.String())
	}
}
