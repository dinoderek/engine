// Package ui is `engine ui`: a local dashboard over the control server. The
// browser talks only to this process, which holds the operator credential and
// forwards a fixed set of reads and writes.
package ui

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"syscall"
	"time"
)

// DefaultListen is the dashboard's loopback address; the control server uses 7331.
const DefaultListen = "127.0.0.1:7332"

// Usage is the command's synopsis.
const Usage = "usage: engine ui [--listen " + DefaultListen + "] [--host <name>] [--local]\n"

// hostName is a DNS name: labels of letters, digits and hyphens, no port.
var hostName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

// Env is the command boundary. Connect builds the control client from the
// CLI's server configuration and credential.
type Env struct {
	Out, Err io.Writer
	Context  context.Context
	Connect  func() (Caller, error)
	Now      func() time.Time
	// Tailnet finds this machine on its Tailscale network; nil asks
	// `tailscale status --json`, never the interfaces.
	Tailnet func() Tailnet
}

// Main runs the dashboard until the context ends or the process is signalled.
// It listens on the loopback address and, unless --local, on the same port
// of each of the machine's Tailscale addresses.
func Main(args []string, e Env) int {
	fs := flag.NewFlagSet("engine ui", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	listen := fs.String("listen", DefaultListen, "")
	host := fs.String("host", "", "")
	local := fs.Bool("local", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(e.Err, Usage)
		return 2
	}
	if !LoopbackHost(*listen) {
		fmt.Fprintf(e.Err, "engine ui: --listen must be a loopback address, such as %s\n", DefaultListen)
		return 2
	}
	if *host != "" && !hostName.MatchString(*host) {
		fmt.Fprintln(e.Err, "engine ui: --host must be a host name, such as devbox.tailnet.ts.net")
		return 2
	}
	client, err := e.Connect()
	if err != nil {
		fmt.Fprintln(e.Err, "engine ui:", err)
		return 1
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintln(e.Err, "engine ui:", err)
		return 1
	}
	lns, names, urls := []net.Listener{ln}, []string{}, []string{ln.Addr().String()}
	if *host != "" {
		names = append(names, *host)
	}
	if !*local {
		more, admitted, at := listenTailnet(e, ln.Addr())
		lns, names, urls = append(lns, more...), append(names, admitted...), append(urls, at...)
	}
	for _, u := range urls {
		fmt.Fprintf(e.Out, "engine ui: serving http://%s/\n", u)
	}
	return run(e, client, lns, names)
}

// listenTailnet listens on each Tailscale address at the loopback
// listener's port. It returns the listeners, the names, addresses included,
// that requests through them may give as their Host, and where to browse
// them. An address it cannot listen on is reported and skipped.
func listenTailnet(e Env, loop net.Addr) (lns []net.Listener, names, urls []string) {
	find := e.Tailnet
	if find == nil {
		find = findTailnet
	}
	t := find()
	if len(t.Addrs) == 0 {
		fmt.Fprintf(e.Err, "engine ui: %s; serving loopback only\n", cmp.Or(t.Why, "no Tailscale address"))
		return nil, nil, nil
	}
	port := strconv.Itoa(loop.(*net.TCPAddr).Port)
	for _, addr := range t.Addrs {
		ln, err := net.Listen("tcp", net.JoinHostPort(addr.String(), port))
		if err != nil {
			fmt.Fprintln(e.Err, "engine ui:", err)
			continue
		}
		lns = append(lns, ln)
		names = append(names, addr.String())
		urls = append(urls, ln.Addr().String())
	}
	if len(lns) == 0 {
		return nil, nil, nil
	}
	for _, name := range t.Names {
		urls = append(urls, net.JoinHostPort(name, port))
	}
	return lns, append(names, t.Names...), urls
}

// run serves the listeners until the context ends or the process is signalled.
func run(e Env, client Caller, lns []net.Listener, names []string) int {
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	now := e.Now
	if now == nil {
		now = time.Now
	}
	logf := func(format string, args ...any) { fmt.Fprintf(e.Err, "engine ui: "+format+"\n", args...) }
	if err := serve(ctx, lns, handler(newUpstream(client, now, logf), names)); err != nil {
		fmt.Fprintln(e.Err, "engine ui:", err)
		return 1
	}
	return 0
}

// serve runs HTTP on every listener until ctx ends or one fails, then drains
// open requests.
func serve(ctx context.Context, lns []net.Listener, h http.Handler) error {
	server := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	errs := make(chan error, len(lns))
	for _, ln := range lns {
		go func() { errs <- server.Serve(ln) }()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e := server.Shutdown(shutdown); e != nil && err == nil {
		err = e
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
