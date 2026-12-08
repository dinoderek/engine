package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/dinoderek/engine/internal/harness"
)

// A keyed session runs its hooks outside the sandbox, in the key home, so
// it gets no --dangerously-bypass-hook-trust, which would run every hook,
// the repo's too. Its profile instead trusts engine's own plugin hooks, by
// the hashes the key home's Codex gives them (hooks/list), and Codex runs
// no other: an untrusted hook never runs, and an unattended session would
// stop at Codex's review of it. So Isolated refuses a key home with any
// other hook, and a folder with any of its own (folderCodex). Codex lists a folder's
// hooks only once the folder is trusted in config.toml, which no profile
// sets, so the folder's are listed from an empty home that trusts it alone.

// codexHook is one hook as hooks/list reports it.
type codexHook struct {
	Key         string `json:"key"`
	Source      string `json:"source"`
	PluginID    string `json:"pluginId"`
	SourcePath  string `json:"sourcePath"`
	CurrentHash string `json:"currentHash"`
	TrustStatus string `json:"trustStatus"`
	Enabled     bool   `json:"enabled"`
}

// listHooks is every hook Codex in home would run for a session in dir.
func listHooks(ctx context.Context, bin, home, dir string) ([]codexHook, error) {
	replies, err := appServerCalls(ctx, bin, home, hooksCall(dir))
	if err != nil {
		return nil, fmt.Errorf("codex hooks/list in %s: %w", home, err)
	}
	return readHookList(replies[0], dir)
}

// appCall is one app-server request.
type appCall struct {
	method string
	params any
}

func hooksCall(dir string) appCall {
	return appCall{"hooks/list", map[string]any{"cwds": []string{dir}}}
}

// appServerCalls makes calls, in order, of one app-server in home, and
// returns each reply's result.
func appServerCalls(ctx context.Context, bin, home string, calls ...appCall) ([]json.RawMessage, error) {
	var replies []json.RawMessage
	err := codexAppServer(ctx, bin, home, func(in io.Writer, out io.Reader) error {
		scan, err := initializeCodex(in, out)
		if err != nil {
			return err
		}
		for i, c := range calls {
			req, _ := json.Marshal(map[string]any{"id": i + 2, "method": c.method, "params": c.params})
			if _, err := in.Write(append(req, '\n')); err != nil {
				return err
			}
			data, err := codexReply(scan, i+2)
			if err != nil {
				return fmt.Errorf("%s: %w", c.method, err)
			}
			replies = append(replies, data)
		}
		return nil
	})
	return replies, ranErr(ctx, err)
}

// readHookList is dir's enabled hooks from a hooks/list reply; a hook
// Codex could not read is an error, since it might run.
func readHookList(data json.RawMessage, dir string) ([]codexHook, error) {
	var reply struct {
		Data []struct {
			Cwd    string            `json:"cwd"`
			Hooks  []codexHook       `json:"hooks"`
			Errors []json.RawMessage `json:"errors"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, err
	}
	if len(reply.Data) != 1 {
		return nil, fmt.Errorf("%d hook lists for one folder", len(reply.Data))
	}
	if errs := reply.Data[0].Errors; len(errs) > 0 {
		return nil, fmt.Errorf("codex could not read a hook: %s", errs[0])
	}
	var hooks []codexHook
	for _, h := range reply.Data[0].Hooks {
		if h.Enabled {
			hooks = append(hooks, h)
		}
	}
	return hooks, nil
}

// engineHookTrust is the profile's trust for engine's plugin hooks in the
// key home, or an error naming a hook that is not engine's.
func engineHookTrust(hooks []codexHook) (string, error) {
	var b strings.Builder
	for _, h := range hooks {
		if h.Source != "plugin" || h.PluginID != harness.PluginID {
			return "", fmt.Errorf("the key home has a Codex hook that is not engine's, %s from %s: a session on an API key runs engine's alone", h.Key, h.SourcePath)
		}
		trust, err := hookTrust(h)
		if err != nil {
			return "", err
		}
		b.WriteString(trust)
	}
	return b.String(), nil
}

// hookTrust is the config that trusts h as it is now: its currentHash is
// the hook's hash, then, after a slash, its file's.
func hookTrust(h codexHook) (string, error) {
	hash, content, _ := strings.Cut(h.CurrentHash, "/")
	if !strings.HasPrefix(hash, "sha256:") {
		return "", fmt.Errorf("codex gave hook %s no hash", h.Key)
	}
	trust := fmt.Sprintf("\n[hooks.state.%s]\ntrusted_hash = %s\n", TOMLString(h.Key), TOMLString(hash))
	if content != "" {
		trust += fmt.Sprintf("trusted_content_hash = %s\n", TOMLString(content))
	}
	return trust, nil
}

// folderCodex refuses a folder with Codex config or hooks of its own, as
// Codex reads them from an empty home that trusts the folder. A folder's
// config could start a server outside the sandbox (an MCP server) or undo
// the profile's approval policy, so any of it refuses, whatever it holds.
func folderCodex(ctx context.Context, bin, dir string) error {
	home, err := os.MkdirTemp("", "engine-codex-hooks-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(home) }()
	trust := fmt.Sprintf("[projects.%s]\ntrust_level = \"trusted\"\n", TOMLString(dir))
	if err := os.WriteFile(home+"/config.toml", []byte(trust), 0o600); err != nil {
		return err
	}
	replies, err := appServerCalls(ctx, bin, home, appCall{"config/read", map[string]any{"cwd": dir, "includeLayers": true}}, hooksCall(dir))
	if err != nil {
		return fmt.Errorf("codex config/read and hooks/list for %s: %w", dir, err)
	}
	if folder, err := projectLayer(replies[0]); err != nil || folder != "" {
		return cmp.Or(err, fmt.Errorf("the repo has Codex config (%s): a session on an API key runs none of a repo's", folder))
	}
	hooks, err := readHookList(replies[1], dir)
	if err != nil {
		return err
	}
	if len(hooks) > 0 {
		return fmt.Errorf("the repo has Codex hooks (%s): a session on an API key runs engine's alone", hooks[0].SourcePath)
	}
	return nil
}

// projectLayer is the .codex folder of the first project layer in a
// config/read reply, or "".
func projectLayer(data json.RawMessage) (string, error) {
	var reply struct {
		Layers *[]struct {
			Name struct {
				Type   string `json:"type"`
				Folder string `json:"dotCodexFolder"`
			} `json:"name"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return "", err
	}
	if reply.Layers == nil {
		return "", errors.New("codex config/read gave no layers")
	}
	for _, l := range *reply.Layers {
		if l.Name.Type == "project" {
			return cmp.Or(l.Name.Folder, "a project layer"), nil
		}
	}
	return "", nil
}

// trustEngineHooks appends the trust for engine's plugin hooks to the
// session's profile in the key home.
func (l keyLauncher) trustEngineHooks(ctx context.Context, bin, dir string) error {
	hooks, err := listHooks(ctx, bin, l.keyHome(), dir)
	if err != nil {
		return err
	}
	if len(hooks) == 0 {
		return errors.New("codex lists none of engine's hooks in the key home: rerun engine setup on this host")
	}
	trust, err := engineHookTrust(hooks)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(ProfilePath(l.keyHome(), l.profile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, trust)
	return errors.Join(err, f.Close())
}
