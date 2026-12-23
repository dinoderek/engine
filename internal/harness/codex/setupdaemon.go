package codex

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
)

// daemonInstanceCommand identifies one remote-control daemon by PID and start
// time. A saved environment receipt cannot validate a replacement process.
// It takes the process a spawn joins: run from the home's packages with a
// --remote-control argument. Codex's daemon updater, `app-server daemon
// pid-update-loop` from the same packages, lives beside it and is not it.
func daemonInstanceCommand(home string) string {
	return fmt.Sprintf(`ps -ww -eo pid=,lstart=,args= | awk -v p=%s 'index($7, p) == 1 { for (i = 8; i <= NF; i++) if ($i == "--remote-control") { count++; instance = $1 " " $2 " " $3 " " $4 " " $5 " " $6; break } } END { if (count == 1) print instance }'`, hosts.ShellWord(home+"/packages/"))
}

func (r *setupRun) daemonInstance() (string, error) {
	res, err := r.t.Sh(daemonInstanceCommand(r.engineHome()), "")
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		return "", nil
	}
	return strings.TrimSpace(res.Out), nil
}

func (r *setupRun) daemonEnvironmentReady() (bool, error) {
	instance, err := r.daemonInstance()
	if err != nil || instance == "" {
		return false, err
	}
	res, err := r.t.Sh("cat "+shellPath(r.engineHome(), "daemon-environment"), "")
	return err == nil && res.Code == 0 && strings.TrimSpace(res.Out) == instance, err
}

// updaterChildCommand prints updater when Codex's daemon updater launched
// process pid, else own. The updater relaunches the daemon as its own child,
// in its own environment, which may be an older setup's or a session's.
func updaterChildCommand(pid string) string {
	return fmt.Sprintf(`ps -ww -eo pid=,ppid=,args= | awk -v d=%s '$1 == d { parent = $2 } / app-server daemon pid-update-loop( |$)/ { updater[$1] = 1 } END { if (parent != "") print (parent in updater) ? "updater" : "own" }'`, hosts.ShellWord(pid))
}

// wsText is the shell command that prints payload, under 126 bytes, as one
// WebSocket text frame. A client's frame carries a mask; zeros leave the text
// as it is.
func wsText(payload string) string {
	return fmt.Sprintf(`printf '\201\%o\0\0\0\0%%s' %s`, 128+len(payload), hosts.ShellWord(payload))
}

// loadedThreadsCommand asks the daemon behind proxy, a `codex app-server
// proxy` command, for the threads it has loaded, and prints all it replied.
// The daemon drops frames sent before its upgrade reply, so each send waits
// for the reply before it, in tries of 0.2 seconds.
// A proxy whose daemon hangs outlives its input, so it is killed at the end; fd 3
// carries its input, as a background command's own is /dev/null.
func loadedThreadsCommand(proxy string, tries int) string {
	return `o=$(mktemp) || exit 1; trap 'rm -f "$o"' EXIT; ` +
		`await() { n=0; until grep -aq "$1" "$o"; do [ $n -lt ` + strconv.Itoa(tries) + ` ] || return 1; n=$((n+1)); sleep 0.2; done; }; ` +
		`{ printf 'GET /rpc HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: ZW5naW5lLXNldHVwLWtleQ==\r\n\r\n'; ` +
		`await '^HTTP/1.1 101 ' && { ` +
		wsText(`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"engine","version":"1"}}}`) + "; " +
		wsText(`{"method":"initialized"}`) + "; " +
		wsText(loadedRequest) + `; await '` + loadedReply + `.*}'; }; } | { exec 3<&0; ` + proxy + ` <&3 > "$o" & p=$!; await '` + loadedReply + `.*}'; kill $p 2>/dev/null; wait $p 2>/dev/null; }; cat "$o"`
}

const (
	loadedTries   = 50
	loadedRequest = `{"id":2,"method":"thread/loaded/list","params":{}}`
	loadedReply   = `{"id":2,` // opens the reply to loadedRequest
)

// loadedThreads counts the threads in what loadedThreadsCommand printed.
// Known is false when it holds no whole reply.
func loadedThreads(out string) (n int, known bool) {
	at := strings.Index(out, loadedReply)
	if at < 0 {
		return 0, false
	}
	var reply struct {
		Result struct {
			Data *[]string `json:"data"`
		} `json:"result"`
	}
	if json.NewDecoder(strings.NewReader(out[at:])).Decode(&reply) != nil || reply.Result.Data == nil {
		return 0, false
	}
	return len(*reply.Result.Data), true
}

// stopUnrecorded stops a daemon whose environment setup did not record, if it
// has no thread loaded: every session that uses the daemon, from a window or
// the apps, has one, and an ended session's stays a while. The outcome is the
// open item when it was not stopped.
func (r *setupRun) stopUnrecorded() (item harness.Outcome, stopped bool, err error) {
	stop := r.inEngine("app-server daemon stop")
	open := func(why string) (harness.Outcome, bool, error) {
		return harness.Open("engine's daemon must restart to inherit the host environment, but "+why+"; finish its sessions, then stop it and rerun setup",
			r.t.OnHost(stop, false)+" && "+r.t.Rerun()), false, nil
	}
	res, err := r.profileCommand("daemon threads", "engine", loadedThreadsCommand(r.inEngine("app-server proxy"), loadedTries))
	if err != nil {
		return harness.Outcome{}, false, err
	}
	n, known := loadedThreads(res.Out)
	switch {
	case !known:
		return open("whether a session uses it cannot be read")
	case n > 0:
		return open(fmt.Sprintf("it has sessions loaded (%d; an ended one clears in about a minute)", n))
	}
	if res, err = r.profileCommand("daemon stop", "engine", stop); err != nil {
		return harness.Outcome{}, false, err
	}
	// A daemon still up would pass for the one the start below launches.
	up, _, err := r.daemonState()
	if err != nil {
		return harness.Outcome{}, false, err
	}
	if up {
		return open("it still runs after a stop (" + res.Why() + ")")
	}
	return harness.Outcome{}, true, nil
}

// daemonPassed is the outcome for the recorded daemon with remote control on.
func (r *setupRun) daemonPassed() (harness.Outcome, error) {
	instance, err := r.daemonInstance()
	if err != nil {
		return harness.Outcome{}, err
	}
	conn, err := r.remoteConnection(instance)
	if err != nil {
		return harness.Outcome{}, err
	}
	return harness.Passed("running; remote control on, " + conn), nil
}

// recordDaemonEnvironment records the daemon setup just started; did says how.
func (r *setupRun) recordDaemonEnvironment(did string) (harness.Outcome, error) {
	instance, err := r.daemonInstance()
	if err != nil {
		return harness.Outcome{}, err
	}
	if instance == "" {
		return harness.Open("could not identify engine's daemon", r.t.Rerun()), nil
	}
	// The updater may have launched one between the stop and the start.
	pid, _, _ := strings.Cut(instance, " ")
	parent, err := r.t.Sh(updaterChildCommand(pid), "")
	if err != nil {
		return harness.Outcome{}, err
	}
	if parent.FirstLine() != "own" {
		return harness.Open("engine's daemon may be one Codex's updater launched, without the host environment", r.t.Rerun()), nil
	}
	path := shellPath(r.engineHome(), "daemon-environment")
	cmd := daemonReceiptCommand(path, instance)
	res, err := r.t.Sh(cmd, "")
	if err != nil {
		return harness.Outcome{}, err
	}
	if res.Code != 0 {
		return harness.Open("could not record the daemon environment: "+res.Why(), r.t.Rerun()), nil
	}
	conn, err := r.remoteConnection(instance)
	if err != nil {
		return harness.Outcome{}, err
	}
	return harness.Changed(did + "; remote control on, " + conn), nil
}

// remoteConnection is how the daemon of instance (its PID and start)
// stands with the apps, from its own log in engine's Codex home: connected,
// not connected and why, or unknown when the log cannot be read (sqlite3
// missing, say). The --remote-control argument only says remote control was
// asked for. A daemon just started may not have connected yet.
func (r *setupRun) remoteConnection(instance string) (string, error) {
	pid, _, _ := strings.Cut(instance, " ")
	n, err := strconv.Atoi(pid)
	if err != nil {
		return "connection unknown (its PID cannot be read)", nil
	}
	res, err := r.t.Sh("ps -o etime= -p "+pid, "")
	if err != nil {
		return "", err
	}
	elapsed, perr := parseElapsed(res.Out)
	if res.Code != 0 || perr != nil {
		return "connection unknown (its start cannot be read)", nil
	}
	if res, err = r.t.Sh(remoteConnectionCommand(r.engineHome(), n, elapsed), ""); err != nil {
		return "", err
	}
	if res.Code != 0 {
		return "connection unknown (its log cannot be read: " + res.Why() + ")", nil
	}
	why, known := disconnectedWhy(res.Out)
	switch {
	case !known:
		return "connection unknown (" + why + ")", nil
	case why != "":
		return "not connected (" + why + ")", nil
	}
	return "connected", nil
}

// remoteConnectionCommand reads the newest remote-control record of the
// daemon, process pid, from engine's Codex home's log.
func remoteConnectionCommand(engineHome string, pid, elapsed int) string {
	return "sqlite3 -readonly -json " + shellPath(engineHome, logsDB) + " " + hosts.ShellWord(RemoteSQL(pid, elapsed))
}

func daemonReceiptCommand(path, instance string) string {
	return fmt.Sprintf(`umask 077 && printf '%%s\n' %s > %s.tmp && mv %s.tmp %s`, hosts.ShellWord(instance), path, path, path)
}
