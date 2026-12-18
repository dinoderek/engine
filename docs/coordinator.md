# Coordinator

> **Owns:** the coordinator's pass: what triggers it, dispatch, recovery, the merge queue and how it reaches hosts. **Not here:** the records, API, credentials and inbox it reads and writes (`control-server.md`, `operator-inbox.md`), host config and session access (`hosts-and-sessions.md`), session signals, stalls, vanishes and limit recovery (`session-signals.md`), the protocol it drives (`execution-protocol.md`).

## Shape

- **Stateless.** Each pass derives everything from the server's records and each host's tmux sessions, observations, run directories and readiness.
- **One pass** runs every 30 seconds and once at start, first starting waiting plans, then reading every host's `status` (`internal/reconcile`). Passes run the queues first; the session view reuses those reads (`dashboard.md`). Stopping coordination leaves sessions running.

Load `hosts-and-sessions.md` ("Placement") for harness scoring and host eligibility; `session-signals.md` for liveness, stalls and limits.

## Dispatch and recovery

Dispatch ranks ready work P0 first through P2 across plans. Tasks inherit their plan's priority unless overridden. Waiting never raises priority. Unfinished prerequisites temporarily share the highest priority they unblock, including through `--after`. Stored priorities stay fixed. Ties go to the oldest plan by creation ID, then most downstream tasks, deeper tier and task number. Priority leaves merge order unchanged. Dispatch records the host, harness, key name and worker credential before launch. A restart adopts or replays that identity. Retry, resume and move keep a keyed attempt’s key and harness. For branch selection, load `session-start.md`. Before launch, the coordinator releases an ended session there once its window is gone. Updates give the placement rule.

**A refused dispatch** is recorded, and a stop or move ends it unlaunched (`control-server.md`). A `transient` refusal or a planner's retries each pass. At 30 minutes of refusals the operator gets one notice per attempt with the latest reason, and retries continue. A task’s `config` refusal ends it `refused` and returns it to `todo`. Replay requires keyed readiness. An uncertain launch stays reserved, with its wait shown in reads and one notice per distinct error.

The host serializes dispatches by run ID, returning the run on replay. Failed launches run the repo's release under the clone lock when the tip still matches and the original checkout is the branch's only checkout. Otherwise guarded local cleanup reports leftovers, including provisioned resources. A run directory lacking both a `run.json` and a window is reused. Spawn uses the host's Git credentials and identity in clones under `~/.local/share/engine/control-repos`.

A task the operator moved (`control-server.md`) waits until its old run's `release --moved` succeeds (window open or gone), and while its old host is unread, unless it was moved blind; a wait on an unread host tells the operator once. Releasing work `origin` lacks tells the operator, unless the move stayed on that host. A blind move's old run is released when its host answers, as is a done plan's. Until then, each kickoff warns the old session may still push: before each push, the new session fetches and asks the operator if `origin`'s branch has commits it lacks.

Operator-only `engine attempt reconcile <id> <evidence>` applies the vanish and early-death rules once a successful host read shows a started attempt's window gone with its run recorded, or a `dispatching` attempt's with no window of its name and no run record (ending it vanished, its task back in `todo`). Otherwise, a planner's dispatch included, it refuses (`control-server.md`); unknown dispatch outcomes stay reserved. A spawn still in flight shows neither and may open an orphan window, blocking the next dispatch until removed.

## Merge queue

Each repository makes one merge call per pass across plans, on the task host with its GitHub credential. Only coordinated, in-review tasks without an open question qualify. Fresh `merge-ready` requests for reviewed, gated commits go in request order. Pending checks, unknown mergeability and host failures yield immediately. Retries become eligible `CheckEvery` after the last call, even across restarts. The earliest eligible time wins, with request order breaking ties.

A behind, conflicting or moved head gets `merge-turn`. Others can merge throughout refresh. When the executor waits for capacity, its refresh clock starts on successful wake. The executor can extend its refresh deadline twice by 45 minutes with `engine task merge-extend <task> --body <reason>` before expiry. Each grant records `merge-extended`. After refresh, `merge-ready` rejoins at the back. A closed or branch-blocked PR ends `merge-refused` and tells the operator. Red checks refuse silently. An external merge completes the task and tells the operator.

**Refresh validation.** Before pushing, `engine revalidate <reviewed-sha> <pr-url>` verifies a clean checkout, the live PR parents and Git's automatic merge tree. It checks the tree and HEAD again after testing. An uncertain refresh runs the full dev or Make gate. For repository opt-in, load `project-context.md`. A stricter card wins.

Sophia OS uses its diff gate only for a named contributor off the fleet gate box, with the reviewed commit's three required statuses green. Only documentation Markdown and backend or frontend source paths qualify. Incoming docs use the reviewed head as baseline. PR docs can use the new base with green local gate evidence. Other combinations cover both sides from their common ancestor. The repository decides whether tests consume a document. Engine posts no statuses and still checks every new head.

**After the merge**, the `merged` update gives the session a cleanup turn, ending in `engine task cleaned`. Idle after it, the session is released (`--left` stays on the task's thread, unaddressed); without a cleanup, once idle `CleanupWait` after the merge or later cleanup wake (at once if its window is gone), telling the operator where it ran. Busy at `CleanupCap`, it is released if cleaned, else noticed. Other done tasks' sessions go once idle 10 minutes. Releasing a running background job notices.

A head outstaying its bound, failing `gh` repeatedly, or whose host is not in `hosts.toml` ends `merge-refused`, telling the operator why; the executor fixes it and requests again. Leaving in-review except for `needs-human` withdraws the entry (`merge-withdrawn`); a vanished task resumes in-review, keeping its entry. A lost merge result reads as merged.

## Reaching hosts

A host does its work through `engine host <op> --json`: one JSON object on stdout, exit 0, or 1 on failure. The caller passes model, effort and kickoff; the host reads only its `hosts.toml` launch line, harness binary, `path` and slots. The coordinator runs its own host's ops in-process, others over `ssh`, and refuses to run unless `~/.config/engine/host` names a `hosts.toml` machine (`hosts-and-sessions.md`).

- `control-spawn`: Syncs engine's clone, then runs `spawn` with the run's credentials.
- `sync-repo`: Creates or fetches engine's clone; returns the default branch.
- `spawn`: Starts a session; the kickoff arrives on stdin (`session-start.md`).
- `status`: The host's fleet state (`telemetry.md`, `internal/hostops/status.go`).
- `collect`: Returns a run directory's index and file list; nothing is uploaded.
- `merge`: Merges a PR pinned to the reviewed head once open, green (no checks is green), mergeable, unblocked by branch rules and not behind its base; per check name the latest start counts. Pending waits; failure refuses.
- `ready`: Probes a repo's readiness (`readiness.md`).
- `plan-branch`: Creates a plan's integration branch on `origin` at a default-branch commit, never adopting another, or reads its tip (`plan-delivery.md`).
- `integrate`: Fast-forwards a plan's integration branch to a checked candidate, leased from the expected tip (`plan-delivery.md`).
- `typed`: Logs a text's hash before the coordinator types it (`pane-input.md`).
- `release`: Closes the window and deletes its harness files. For a done task, runs the repo's `dev worktree release <branch>` if provided. Removes the worktree unless the run failed, was stopped or moved, hit a usage limit again, or has changes; a moved run's branch is first pushed, without force, and the reply says what `origin` lacks; deletes the local branch if its tip is the merged head (`--head`) or in `origin`'s default branch after a fetch, else notes the unmerged commits. Other releases keep the branch.

**The envelope.** Every reply, a failure too, carries `protocol`, `engine` and `host`. A failure is `{"error": …, "refused": true|false}`; `refused` means the op changed nothing. A refusal also carries `cause`: `config` when the host's own setup refuses (its `hosts.toml` entry, harness or pinned binary; `internal/hostops/hostops.go`), `transient` otherwise (a window already open, a branch taken). A reply without one, from an older host, is `transient`. Over SSH, exit 255 is an unreachable host. A caller refuses a reply on another protocol or from a non-engine host and tells the operator to run `engine setup --host <name>`.

**A failed call is unknown, never dead.** No session of a failed call or unreachable host is marked dead, failed, stalled, restarted or reaped; only a successful `status` lacking a window shows it gone.

**An unreachable host is asked about**. Its first failed read is saved, and a server outage restarts the count. After 15 minutes unreachable with tasks there, the operator gets one fleet question for the stretch: wait (the recommended default), move its tasks as `engine host move` does, or stop each as `engine task stop` does. The next pass while a plan coordinates runs the answer once, telling the operator what a move or stop did. A host that answers first resolves it as `returned`, in one note on every task.

**A refused launch is asked about** once refusals have kept an item from starting for 10 minutes, with no break of two passes: a host × harness refusing its dispatch (any cause, a planner's too), or an unlaunchable or avoided pair holding a ready task back. One fleet question per task, or per pair several share, as limit questions group: wait (the default) or stop, as `engine task stop` does (`engine plan stop` for a planner). Asked once, it resolves when its items launch.
