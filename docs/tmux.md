# tmux

> **Owns:** how engine drives tmux on a host: its session and windows, typing into them, the server's working directory and scope, window creation and each window's scope. **Not here:** what a pass reads from a window (`session-signals.md`), how a session starts (`session-start.md`).

Engine applies options only to session `engine` and its windows, and
targets windows by ID (`@3`). Usage-limit recovery sends only Enter when
the input line already holds text.

**Working directory.** Every tmux command runs from `$HOME`, so no server
engine starts lives in a worktree later removed. Host status reports one as
`tmux_cwd_gone`, with its restart command; placement skips the host. Engine
never kills a server with sessions.

**Creation.** A per-server lock serialises window creation. Each window
carries its run's ID before launch, so status matches panes to records.

**Scope.** A starter inside a systemd service starts a session in
`systemd-run --user --scope`, so its server outlives the service.
Elsewhere, and if that fails, tmux starts plainly; host status reports a
server inside a service as `tmux_unit`.

**Window scope.** On Linux with systemd, every bash a session's harness
starts in its window raises its OOM score above the harness's, through
`BASH_ENV`. A session window under the user's manager runs in
`engine-<run id>.scope` with `OOMPolicy=continue`, so an OOM kill of a gate
leaves the harness to read the failure. A kept session's window has a scope
of its own too, and no run ID. Other windows run unchanged.

tmux survives a closed terminal, not a sleeping host: macOS holds off sleep
per window on power, except a kept session's; a Linux host must not suspend.
