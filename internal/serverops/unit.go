package serverops

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// Unit is the server's unit as its host's systemd shows it, with the
// maintenance mark `engine upgrade` keeps while it holds the server stopped.
type Unit struct {
	Host string `json:"host"`
	Name string `json:"unit"`
	// Active, Sub and Result are systemd's ActiveState, SubState and
	// Result.
	Active string `json:"active"`
	Sub    string `json:"sub"`
	Result string `json:"result"`
	// Maintenance is the mark's content, when it was set; empty when there
	// is no mark.
	Maintenance string `json:"maintenance,omitempty"`
	Marked      bool   `json:"marked,omitempty"`
}

// Failed reports positive evidence that the unit failed: systemd holds it
// failed, or stopped with a result other than success.
func (u Unit) Failed() bool {
	return u.Active == "failed" || (u.Active == "inactive" && u.Result != "success")
}

// Stopped reports a unit stopped on purpose: inactive with a clean result.
func (u Unit) Stopped() bool { return u.Active == "inactive" && u.Result == "success" }

// String is the unit's state in one line.
func (u Unit) String() string {
	s := fmt.Sprintf("%s on %s: %s (%s), result %s", u.Name, u.Host, u.Active, u.Sub, u.Result)
	if u.Marked {
		s += "; maintenance mark set " + u.Maintenance
	}
	return s
}

// Control reaches the server's unit from this host, as `engine server`
// does, for the watcher: it reads the unit and starts it.
type Control struct {
	Home string
	// Exec runs ssh, or sh on the server's own host.
	Exec remote.Exec
}

// unitProperties are the properties Read asks systemd for.
var unitProperties = []string{"ActiveState", "SubState", "Result"}

// readLine is the one command line Read runs: the unit's properties, then
// the maintenance mark's line when there is one.
func readLine(unit string) string {
	mark := `"$HOME/` + hosts.MaintenanceMark + `"`
	return fmt.Sprintf("systemctl --user show --property=%s %s && { [ ! -e %s ] || printf 'Maintenance=%%s\\n' \"$(head -c 100 %s)\"; }",
		strings.Join(unitProperties, ","), hosts.ShellWord(unit), mark, mark)
}

// Read reads the unit's state and the maintenance mark through the
// server's host. An error is a host that could not be reached or read.
func (c Control) Read() (Unit, error) {
	s, err := locate(c.Home, c.Exec)
	if err != nil {
		return Unit{}, err
	}
	u := Unit{Host: s.host.Name, Name: s.host.Services.Server}
	res, err := s.sh.Sh(readLine(u.Name), "")
	if err != nil || res.Code != 0 {
		return u, fmt.Errorf("read %s on %s: %s", u.Name, u.Host, why(res, err))
	}
	for _, line := range res.Lines() {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "ActiveState":
			u.Active = value
		case "SubState":
			u.Sub = value
		case "Result":
			u.Result = value
		case "Maintenance":
			u.Maintenance, u.Marked = strings.TrimSpace(value), true
		}
	}
	if u.Active == "" || u.Result == "" {
		return u, fmt.Errorf("read %s on %s: systemctl said %q", u.Name, u.Host, strings.Join(res.Lines(), "; "))
	}
	return u, nil
}

// ErrMarked is Start's refusal: the maintenance mark is set.
var ErrMarked = errors.New("the maintenance mark is set")

// markedCode is the exit code of startLine's guard when the mark is set.
const markedCode = 75

// startLine is `systemctl --user start` on the unit, the path `engine
// upgrade` takes, guarded in the same command by the maintenance mark, so a
// mark set after the watcher's last read still stops it.
func startLine(start string) string {
	return fmt.Sprintf(`if [ -e "$HOME/%s" ]; then exit %d; fi; %s`, hosts.MaintenanceMark, markedCode, start)
}

// Start starts the unit unless the maintenance mark is set (ErrMarked). It
// does not wait for the server to answer.
func (c Control) Start() error {
	s, err := locate(c.Home, c.Exec)
	if err != nil {
		return err
	}
	line, err := s.host.ServerShellLine(hosts.ServerStart)
	if err != nil {
		return err
	}
	res, err := s.sh.Sh(startLine(line), "")
	switch {
	case err == nil && res.Code == markedCode:
		return ErrMarked
	case err != nil || res.Code != 0:
		return fmt.Errorf("start %s on %s: %s", s.host.Services.Server, s.host.Name, why(res, err))
	}
	return nil
}
