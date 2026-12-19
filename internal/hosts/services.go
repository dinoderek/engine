package hosts

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// ManagerSystemd is the one service manager a host may record: the server
// runs as a `systemctl --user` unit.
const ManagerSystemd = "systemd"

// Services is a host's optional [host.<name>.services] table: how the host
// runs the control server, and optionally the dashboard. The zero value
// records nothing.
type Services struct {
	Manager string
	// Server is the server's user unit, such as engine-server.service.
	Server string
	// UI is the dashboard's user unit, such as engine-ui.service; "" when
	// the host runs no `engine ui` unit.
	UI string
}

// Recorded reports whether the host records how it runs the server.
func (s Services) Recorded() bool { return s.Manager != "" }

// unitName is a systemd service unit name: the characters systemd allows
// (letters, digits and :-_.\@), starting with a letter, digit or underscore so
// it can never read as a systemctl option, and ending in .service.
var unitName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9:_.\\@-]*\.service$`)

// ServerOp is what a systemctl command line does to the server's unit.
type ServerOp string

// The operations ServerCommand builds.
const (
	ServerStart    ServerOp = "start"
	ServerStop     ServerOp = "stop"
	ServerRestart  ServerOp = "restart"
	ServerIsActive ServerOp = "is-active"
)

// MaintenanceMark is the file, relative to the server host's home, that
// `engine upgrade` keeps while it holds the server stopped, holding when it
// was set: the watcher never starts the server while it is there.
const MaintenanceMark = ".local/share/engine/server/maintenance"

// MarkMaintenanceLine is the shell line that sets the maintenance mark on
// the server's host.
func MarkMaintenanceLine() string {
	return `mkdir -p "$HOME/` + path.Dir(MaintenanceMark) + `" && date -u +%Y-%m-%dT%H:%M:%SZ > "$HOME/` + MaintenanceMark + `"`
}

// ClearMaintenanceLine is the shell line that clears the maintenance mark.
func ClearMaintenanceLine() string { return `rm -f "$HOME/` + MaintenanceMark + `"` }

// ServerCommand returns the argv that runs op on the server's unit on host h:
// `systemctl --user <op> <unit>`. It runs nothing; the caller runs it, locally
// or over ssh (ServerShellLine).
func (h Host) ServerCommand(op ServerOp) ([]string, error) {
	return h.unitCommand(h.Services.Server, op)
}

// ServerShellLine is ServerCommand as one shell command line, each word quoted
// unless it is plain, for running over ssh.
func (h Host) ServerShellLine(op ServerOp) (string, error) {
	return shellLine(h.ServerCommand(op))
}

// UIShellLine is the shell command line that runs op on the dashboard's
// unit on host h; an error when the host records none.
func (h Host) UIShellLine(op ServerOp) (string, error) {
	if h.Services.UI == "" {
		return "", fmt.Errorf("host %s records no ui unit in its [services] table", h.Name)
	}
	return shellLine(h.unitCommand(h.Services.UI, op))
}

// unitCommand is `systemctl --user <op> <unit>`.
func (h Host) unitCommand(unit string, op ServerOp) ([]string, error) {
	switch op {
	case ServerStart, ServerStop, ServerRestart, ServerIsActive:
	default:
		return nil, fmt.Errorf("unknown server operation %q", op)
	}
	if !h.Services.Recorded() {
		return nil, fmt.Errorf("host %s records no [services] table", h.Name)
	}
	return []string{"systemctl", "--user", string(op), unit}, nil
}

// shellLine joins argv into one shell line, each word quoted unless plain.
func shellLine(argv []string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	words := make([]string, len(argv))
	for i, w := range argv {
		words[i] = ShellWord(w)
	}
	return strings.Join(words, " "), nil
}

// hostServices reads the host's optional services table.
func (v *validator) hostServices(r *reader, h *Host) {
	n := r.table("services", false)
	if n == nil {
		return
	}
	sr := v.reader(n, r.where+".services")
	before := len(v.errs)
	manager, managerAt := sr.text("manager", false)
	server, serverAt := sr.text("server", false)
	ui, uiAt := sr.text("ui", false)
	sr.finish()
	switch {
	case len(v.errs) > before: // a key that does not read is already reported
	case managerAt != nil && manager != ManagerSystemd:
		v.fail(managerAt.pos, "%s: manager %q is not supported; want %q", sr.where, manager, ManagerSystemd)
	case managerAt != nil && serverAt == nil:
		v.fail(managerAt.pos, "%s: manager needs server, the unit that runs the control server", sr.where)
	case managerAt == nil && serverAt != nil:
		v.fail(serverAt.pos, "%s: server needs manager = %q", sr.where, ManagerSystemd)
	case serverAt != nil && !unitName.MatchString(server):
		v.fail(serverAt.pos, "%s: server %q is not a systemd user unit name: letters, digits and :-_.\\@, ending in .service", sr.where, server)
	case uiAt != nil && managerAt == nil:
		v.fail(uiAt.pos, "%s: ui needs manager = %q and server", sr.where, ManagerSystemd)
	case uiAt != nil && !unitName.MatchString(ui):
		v.fail(uiAt.pos, "%s: ui %q is not a systemd user unit name: letters, digits and :-_.\\@, ending in .service", sr.where, ui)
	case uiAt != nil && ui == server:
		v.fail(uiAt.pos, "%s: ui %q is the server's unit; name the unit that runs engine ui", sr.where, ui)
	case serverAt != nil:
		h.Services = Services{Manager: manager, Server: server, UI: ui}
	}
}

// ErrNoServerHost is ServerHost's error when no host records services.
var ErrNoServerHost = errors.New("no host in hosts.toml records a [host.<name>.services] table, so there is no server host to reach")

// ServerHost is the one host that records how it runs the control server.
// None, or more than one, is an error that says so.
func (c *Config) ServerHost() (Host, error) {
	var found []Host
	for _, name := range c.HostNames() {
		if h := c.Hosts[name]; h.Services.Recorded() {
			found = append(found, h)
		}
	}
	switch len(found) {
	case 0:
		return Host{}, ErrNoServerHost
	case 1:
		return found[0], nil
	}
	names := make([]string, len(found))
	for i, h := range found {
		names[i] = h.Name
	}
	return Host{}, fmt.Errorf("hosts %s each record a [services] table; only the server's host may", strings.Join(names, " and "))
}
