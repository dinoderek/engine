# Operator setup

> **Owns:** what an operator does by hand: the one-time setup (GitHub access, notifications, harnesses, remote access), upgrading the fleet and watching a run. **Not here:** how the coordinator reaches hosts (`coordinator.md`), host config (`hosts-and-sessions.md`).

## GitHub access

Each host needs `gh` access to engine and its target repositories, Git
authentication and commit identity. Check with `gh api user` and `gh repo view <owner/repo>`.

On a Mac, keep gh's token out of the login keychain, which the `engine` tmux
server, started over ssh after a reboot, cannot read: its sessions' gh calls
would fail with a 401 (`engine start --check` from a Terminal passes until then). In a Terminal, after `gh auth login -h github.com`, run

```
gh auth token | gh auth login -h github.com --with-token --insecure-storage
```

storing it in plaintext in `~/.config/gh/hosts.yml`.

## Notifications

For Telegram alerts and pairing, load `telegram.md`.

1. **Hard stops and notices** reach the operator inbox (`engine inbox
   --operator`, or the dashboard: `dashboard.md`).
2. **Pull requests and CI:** GitHub Mobile, signed in as you, watching each
   target repo (Custom → Pull requests).

## Each host

**The Mac, by hand.** Install `go`, `tmux`, `gh`, `git` and `claude` (and
`sqlite3` only for Codex hosts), and put
`~/.local/bin` on `PATH`. Write `~/.config/engine/host` (the host's logical
name: `hosts-and-sessions.md`, "Hosts") and `~/.config/engine/hosts.toml` (the same on every host). Install engine
with `GOBIN=~/.local/bin go install ./cmd/engine` from a checkout, and your
Claude plugin with `claude plugin marketplace add dinoderek/engine` and
`claude plugin install engine@engine --scope user`. Sign in to Claude Code
with your claude.ai account (`/login`): Remote Control rejects API keys and
`setup-token`. Sign in to Codex (`codex login`). Setup copies the Mac's
engine commit and Claude plugin version to the other hosts: update both here
first. It installs and updates the Codex plugin, through `codex plugin`, in
engine's Codex home and yours (embedded sessions that cannot join engine's daemon use yours).

**After every plugin install or update**, including `engine upgrade`, check hook trust on each Codex host before dispatch. In a trusted checkout, start fresh sessions with `codex` and with `CODEX_HOME="$HOME/.local/share/engine/codex" codex`. In each, open `/hooks`, review the Engine commands and trust the expected changes. Repeat for any named key home in use. Verify in a fresh session that a tool call runs without a hook approval warning. An existing window can show no pending approvals while calls still fail.

**Every other host: `engine setup --host <name>`**, run from the Mac and safe
to rerun. It brings the host to the Mac's pushed engine commit, plugin and
config, and ends with `engine start --check --host <name>`, a suggested
`path` for any mise, asdf or nvm shims missing from the host's `path`, and a
fresh readiness probe of every repo engine has cloned there
(`readiness.md`). It builds with that commit's go.mod
`toolchain`. Setup changes only engine's own files
(`~/.config/engine/`, `~/.local/bin/engine`, `~/.local/share/engine/`, the Mac
watcher's agent in `~/Library/LaunchAgents/`), the harness plugins (in
`~/.codex` only through `codex plugin`), and engine's Codex daemon. For anything else (`~/.bashrc`, `sudo`, `/login`) it prints one
exact command, exiting 1 while any item is open. With
no `--host` it checks this host. A host gets only its listed harnesses' steps.

**Codex, on a host that lists it** (the Mac too). Setup checks the pinned
Codex runs and is signed in, then builds engine's own Codex home. Engine's
daemon turns on remote control, which connects to OpenAI for the ChatGPT and
Codex apps. Sign in yourself: setup prints `codex login`, or on
another host `ssh -t <address> codex login --device-auth`. After a reboot
rerun setup to start the daemon. Setup restarts an idle daemon it did not start (after
a Codex self-update, say). While use continues or is unreadable, the step
stays open: finish sessions, run the printed command.

**Claude's one-time prompts.** No one answers them in an engine window: when
the preflight finds one, run `claude --permission-mode auto --remote-control`
once on that host, in a trusted folder, answering every prompt.
Rerun `engine setup` after updating Claude Code, the plugin or `engine`.

**The plugin in a target repo.** A repo enables the `engine` plugin in its
`.claude/settings.json`, as this repo does. Update the user's copy with
`claude plugin update engine@engine --scope user`; without `--scope`, a
checkout that enables it updates the project's copy instead.

**SSH, every session's route:**

- every host on the phone's Tailscale tailnet;
- plain OpenSSH, never Tailscale SSH: its check mode asks for a browser
  approval no unattended coordinator can give. The keys of the
  coordinator's host and the phone's SSH app go in every other machine's
  `authorized_keys`;
- on macOS, Remote Login on.

## A remote devbox

A Linux machine on the tailnet. Do these by hand once, then run
`engine setup --host devbox` from the Mac.

1. **Authorize keys.** On the devbox, append to `~/.ssh/authorized_keys` the
   Mac's `~/.ssh/id_ed25519.pub` and the phone SSH app's key.
2. **Switch to OpenSSH.** First make sure you can reach the devbox's
   console, the only way back if key auth fails. On the devbox,
   run `sudo apt install openssh-server`, then this, which turns Tailscale SSH
   off only once sshd listens:

   ```bash
   sudo systemctl enable --now ssh && ss -ltn | grep -q ":22 " && { ! sudo ufw status | grep -q "Status: active" || sudo ufw allow in on tailscale0 to any port 22 proto tcp; } && sudo tailscale set --ssh=false
   ```

   To undo it from that console: `sudo tailscale set --ssh`.
3. **Check from the Mac.** On first contact, accept the devbox's host key
   (`-o StrictHostKeyChecking=accept-new`); if sshd's takeover from Tailscale
   changed it, check the fingerprint on the devbox, then
   `ssh-keygen -R <tailscale name>`. Then
   `ssh -o BatchMode=yes <user>@<tailscale name> true` must pass with no
   prompt: that string is the devbox's `address` (`hosts-and-sessions.md`,
   "Names and addresses"), which goes in `hosts.toml` on the Mac.
4. **Install the tools** `go`, `tmux`, `gh`, `git` and `lsof`, plus
   `claude` if it runs Claude and `sqlite3` if it runs Codex. Setup checks
   neither `lsof` nor `sqlite3`, and prints the `PATH` line and the `sudo systemctl
   mask` line that stops suspending. Sign in once over SSH:
   `ssh -t <address> claude /login`.

## A named API key

Each host a key in `hosts.toml` lists (`hosts-and-sessions.md`, "API keys")
stores it by hand, under engine's account:

- **Enroll or rotate:** pipe it from a secret manager or `read -s` to
  `engine key provision <name> --stdin` (`--harness` picks among several). It
  stages, checks and swaps the login into the key's private
  home (Codex: `~/.local/share/engine/codex-keys/<name>/auth.json`); a failed
  rotation keeps the old.
- **Check:** `engine key status`, local only, exits 1 until all ready.
- **Smoke:** `engine key smoke <name>`: one minimal paid request.

Rollout: upgrade every host, add the declaration on the Mac, rerun
`engine setup` on every host, the server's too (it installs engine's plugin
in each key home), then enroll and smoke each listed host.

## Upgrading

`engine upgrade`, from any host in `hosts.toml`, brings every host to the
head of `main`, mid-plan too. While the server answers, it builds that
commit with `go.mod`'s toolchain into `~/.local/bin/.engine-stage` on every
host and checks it; a failed staging here or on the server's host stops the
run before the outage. The outage only stops the server's unit, backs up the
database with the old binary, moves the staged binary in, holds every
host's dispatch and starts it. Plugins and setups follow.
The server restarts after a failed or interrupted step once stop was tried.
`--dry-run` runs the read-only preflight and prints the steps.

**Dispatch after an upgrade.** A held host takes no new work. Its `engine setup --upgrade <run>` lifts the hold once its other
items pass, and the coordinator probes it again (`readiness.md`). The
report's `dispatch` column says `released`, `held` or `not held` (none
written); `server offline` is the outage, `upgrade command` the whole run.
A held host's open item is `engine setup`, lifting its own commit's hold; `engine host resume` lifts one at once, with any pause.

Upgrade and setup print `begin` lines as operations start and `end` lines
with `elapsed` and `outcome`. In a redirected log, match the operation,
host, repo and profile to find the active wait. Key profiles use stable
redacted identifiers. Setup's readiness probe shows Git fetch, default
branch lookup and doctor separately. For `outcome=timeout`, read the named
step's report and run its suggested command. An SSH connection failure is
reported separately from a command deadline. Check the server unit's log
if it fails to start or answer.

Busy tasks carry on; a session that dies meanwhile is an engine bug
(`session-signals.md`, "Upgrade"; old plugin versions: `harnesses.md`).

It refuses, changing nothing, when this host's `config.toml` sets no
`[server] host`, or the server's host records no `services`, does not
answer, or has an inactive unit. An unreachable or open host stops
no others and stays held: run the report's commands, then rerun it. It restarts
a recorded dashboard unit (below), else restart `engine ui` yourself. A Mac server host has no unit: upgrade it by hand,
in the order above (to back up, `control-server.md`, "Start"),
with `engine setup [--host <name>]` for the setups.

**The server's unit.** Write it once, by hand, on the server's host, as
`~/.config/systemd/user/engine-server.service`. It runs `~/.local/bin/engine`,
the binary setup replaces; keep no copy elsewhere.

```ini
[Service]
Environment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin:/bin
ExecStart=%h/.local/bin/engine serve --foreground --listen <tailscale IP>:7331 --advertise http://<tailscale name>:7331
Restart=on-failure

[Install]
WantedBy=default.target
```

A user unit reads no shell rc, so its `PATH` must find `tmux`, `ssh`,
`gh`, `git` and the harness CLIs, and ssh to other hosts must work without an
interactive agent (a usable key, or `SSH_AUTH_SOCK` in the unit). Run `systemctl --user daemon-reload`,
`systemctl --user enable --now engine-server.service` and
`loginctl enable-linger <user>` (so it outlives your login), and record it in
`hosts.toml` as `[host.<name>.services]` with
`manager = "systemd"` and `server = "engine-server.service"`.

On a Linux server host, setup's `server unit` step only reads the unit, and
stays open for each fault or unreadable state: the unit is not `enabled`
(`systemctl --user enable`); `Restart` is `no` (`systemctl --user edit`, set
`Restart=on-failure`); linger is off (`loginctl enable-linger <user>`); or
host status reports `tmux_unit`, a session tmux inside the unit that a stop
would end (move it out, ending nothing: `recovery.md`, "2. The server is
upgraded or restarted"). A server host recording no `services` gets a
note: its server won't return after a reboot.

**The dashboard's unit.** Run `engine ui` as a unit like the
server's (`ExecStart=%h/.local/bin/engine ui --host <tailscale name>`),
enabled, and recorded as `ui = "engine-ui.service"` in `services`.
Setup checks it is enabled and restarts; `engine upgrade` restarts it.

## Watching a run

- `engine summary [--json]` shows alerts, active sessions by plan,
  then pending plans and waits.
- `engine ps` lists tasks and waiting plans. `engine attach` opens a window.
- `engine inbox --operator`: hard stops, notices and rulings. Reply with
  `engine reply <sequence> <text>`. Settle with `engine resolve` to restore
  task state. `engine tell <task> <text>` wakes a waiting task (on a plan,
  each waiting task).
- `engine updates <plan|task>`, from your read cursor
  (`--after <sequence>`).
- `engine task stop <task>` ends a session, holding the task in `todo`
  with its worktree and branch (`control-server.md`).
- **A server that does not answer:** the Mac's watcher, from
  `engine setup`, says so on Telegram (load `telegram.md`). From any
  host, `engine server status` shows its unit, API, database, disk and last 50
  log lines, and `engine server restart` restarts it; both take
  `--json`. The database check is unknown without `sqlite3` on the server.

A task with many `review` rulings had a weak card (`execution-protocol.md`,
"Rulings and hard stops"): raise it at the next Prepare.

**Engine bugs.** When the coordinator misses a stall, a merge or a wrong state,
file an issue on `dinoderek/engine` with the task's `engine updates`, what
`engine ps` showed and when, and what you did instead. Work around it only
through `engine` commands; never restart a server that answers to clear it.
