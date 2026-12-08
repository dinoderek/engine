# tmux

> **Owns:** how engine drives tmux on a host: its session and windows, typing into them, the server's working directory and scope, and window creation. **Not here:** what a pass reads from a window (`session-signals.md`), how a session starts (`session-start.md`).

Engine applies options only to session `engine` and its windows. It
targets windows by ID (`@3`) because tmux uses `.` as a separator.
Windows stay after commands exit (`remain-on-exit`). Typing sends
`send-keys -l` and then Enter after a short delay. Usage-limit recovery
checks the input line first and sends only Enter when text is already there.

**Working directory.** Every tmux command runs from `$HOME`, so no server
engine starts lives in a worktree later removed, failing every later
window. Host status reports one as `tmux_cwd_gone`, with its restart
command; placement skips the host. Engine never kills a server with sessions.

**Creation.** A per-server lock, `tmux-<socket>.lock` in
`~/.local/share/engine`, serialises window creation. Engine marks each run’s window with its ID
before launch so status can match panes to their records after restarts.

**Scope.** A starter inside a systemd service, such as the engine server,
starts a session in `systemd-run --user --scope`, so its server outlives the
service. Elsewhere, and if that fails, tmux starts plainly; host status
reports a server inside a service as `tmux_unit`.

tmux survives a closed terminal, not a sleeping host: macOS holds off sleep
per window on power; a Linux host must not suspend.
