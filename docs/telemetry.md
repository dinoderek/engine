# Telemetry

> **Owns:** what is recorded about each engine session run, and where on the host it is kept. **Not here:** how sessions are started (`session-start.md`).

## Run record

Each run has a directory on its host, `~/.local/share/engine/runs/<run-id>/`.
The host reads it. Coordinator `status` receives recent pane tails for ordinary
runs. Keyed status carries typed authentication results.

`run.json` is the run's index, written by `spawn`
with the caller's identity, the session name, tmux target, branch, worktree,
pane log path, spawn time and any API key's name (never the key nor its path); `Record` in `internal/session/record.go` holds
the field names. Run IDs are `<repo>-<task>-<UTC launch yyyymmddThhmmssZ>`. A preflight check's directory, `check-<time>`, stays, with no
`run.json`.
A hook without `ENGINE_RUN_DIR` scans these directories for the
`run.json` whose worktree holds the event's `cwd`.

Ordinary runs also record raw window output in `pane.log`. Running gates are
observed in the worktree (`test-stages.md`).
`permissions.jsonl` holds one line per request the hook denied or, in
Codex, left to auto-review, and per action auto mode refused (`Entry` in
`internal/hook/permission.go`).

`harness-state.json` is the state hook's latest state, and `quota.json` the
newest quota reading a harness's hooks record. Each adapter may keep its own
files there, named in its package under `internal/harness/`; the prompt
hook's in `pane-input.md`.

Before release, a run's files reach the server's run archive, best effort, with a summary for its task's timeline; for which files and when, load `run-archive.md`.

The coordinator logs each resume with the task, timestamp and
`resumed-for=<resets_at>`, and its notes retain the attempt and limit-alert
times per reset and session. For recovery, load `session-signals.md`,
"Limit recovery".
