package hostops

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/dinoderek/engine/internal/session"
)

// ControlRequest carries run credentials over stdin, never through argv.
type ControlRequest struct {
	Spawn      SpawnRequest `json:"spawn"`
	URL        string       `json:"url"`
	Credential string       `json:"credential"`
	Attempt    string       `json:"attempt"`
	Remote     string       `json:"remote"`
	// TaskPlan enables server-owned branch selection for a plan's task.
	// Branch is the server's recorded branch, empty for first or legacy launches.
	TaskPlan int    `json:"task_plan,omitempty"`
	Branch   string `json:"branch,omitempty"`
	// BaseBranch and BaseTip, for a plan delivered through its integration
	// branch, are where a new task branch starts: that branch on origin and
	// its integrated tip, which must be on it. Both empty start from the
	// default branch. A resumed or moved task keeps its recorded branch.
	BaseBranch string `json:"base_branch,omitempty"`
	BaseTip    string `json:"base_tip,omitempty"`
	// Contains is a commit the task's worktree must contain before its
	// window opens, or the spawn is refused: for a session recovery
	// restarted or moved, the head its old session left.
	Contains string `json:"contains,omitempty"`
}

// ServerTokenFile and ServerSessionFile are where a server run's directory
// keeps its connection: the execution credential, and the server's URL
// with the attempt.
const (
	ServerTokenFile   = "server-token"
	ServerSessionFile = "server-session.json"
)

// ControlSpawn syncs with ordinary Git credentials and launches a server-owned run.
// A replay of a completed dispatch returns the recorded window.
func ControlSpawn(d Deps, r ControlRequest) (Spawned, error) {
	if r.URL == "" || r.Credential == "" || r.Attempt == "" || r.Remote == "" {
		return Spawned{}, refuse("control dispatch requires endpoint, credential, execution and remote")
	}
	if (r.BaseBranch == "") != (r.BaseTip == "") || r.BaseBranch != "" && r.TaskPlan < 1 {
		return Spawned{}, refuse("a task base needs a plan's task, its branch and its tip together")
	}
	runDir, err := session.RunDir(d.Home, r.Spawn.RunID)
	if err != nil {
		return Spawned{}, refuse("%v", err)
	}
	if err = os.MkdirAll(filepath.Dir(runDir), 0o700); err != nil {
		return Spawned{}, err
	}
	lock, err := os.OpenFile(runDir+".dispatch-lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return Spawned{}, err
	}
	defer func() { _ = lock.Close() }()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return Spawned{}, err
	}
	if record, err := session.ReadRecord(runDir); err == nil {
		token, err := os.ReadFile(filepath.Join(runDir, ServerTokenFile))
		if err != nil || strings.TrimSpace(string(token)) != r.Credential || record.RunID != r.Spawn.RunID || record.Repo != r.Spawn.Repo || record.Task != fmt.Sprintf("%s#%d", r.Spawn.Repo, r.Spawn.Task) {
			return Spawned{}, refuse("run identity differs")
		}
		if record.APIKeyName != r.Spawn.APIKeyName {
			return Spawned{}, refuse("run api key differs from the dispatch selector")
		}
		if windowID(record.Tmux) == "" {
			return Spawned{}, refuse("dispatch record is incomplete; retain the reserved execution for reconciliation")
		}
		key, _ := session.PanePublicKey(runDir) // a run spawned before pane keys has none
		return Spawned{Name: record.Name, Window: windowID(record.Tmux), RunDir: runDir, Worktree: record.Worktree, Branch: record.Branch, PaneKey: key}, nil
	}
	repo, err := session.ParseRepo(r.Spawn.Repo)
	if err != nil {
		return Spawned{}, refuse("%v", err)
	}
	repos := session.Repos{Run: d.Run, Probe: d.Probe, Home: d.Home, Control: true, RemoteURL: r.Remote}
	if _, err = repos.Sync(repo); err != nil {
		return Spawned{}, err
	}
	req := r.Spawn
	req.control = &r
	return Spawn(d, req)
}

func windowID(target string) string {
	for i, c := range target {
		if c == ':' {
			return target[i+1:]
		}
	}
	return target
}

func readControl(in io.Reader) (ControlRequest, error) {
	var r ControlRequest
	dec := json.NewDecoder(io.LimitReader(in, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, refuse("control dispatch JSON: %v", err)
	}
	return r, nil
}

func writeControl(path string, r ControlRequest) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(path, ServerTokenFile), []byte(r.Credential+"\n"), 0o600); err != nil {
		return fmt.Errorf("write execution credential: %w", err)
	}
	data, err := json.Marshal(struct{ URL, Attempt string }{r.URL, r.Attempt})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(path, ServerSessionFile), data, 0o600)
}
