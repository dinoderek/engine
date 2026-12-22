# Coordinator

> **Owns:** the coordinator's pass: what triggers it, dispatch, recovery, the merge queue and how it reaches hosts. **Not here:** the records, API, credentials and inbox it reads and writes (`control-server.md`, `operator-inbox.md`), host config and session access (`hosts-and-sessions.md`), session signals, stalls, vanishes and limit recovery (`session-signals.md`), the protocol it drives (`execution-protocol.md`).

## Shape

- **Stateless.** Passes derive from server records and host tmux sessions, observations, run directories and readiness.
- **At start and every 30 seconds**, start waiting plans, then read each host's `status` (`internal/reconcile`). Queues run first. For integration, load `plan-integration.md`. Stopping coordination leaves sessions running.
- For the plans' recovery actions, load `recovery-policy.md`.

Load `hosts-and-sessions.md` ("Placement") for harness scoring and host eligibility; `session-signals.md` for liveness, stalls and limits.

## Dispatch and recovery

Dispatch ranks ready work P0 first through P2 across plans. Tasks inherit their plan's priority unless overridden. Waiting never raises priority. Unfinished prerequisites share the highest priority they unblock, through `--after` too. Stored priorities stay fixed. Ties go to the oldest plan by creation ID, then most downstream tasks, deeper tier and task number. Priority leaves merge order unchanged. Dispatch records the host, harness, key name and worker credential before launch; a restart adopts or replays it. Retry, resume and move keep a keyed attempt’s key and harness. For branch selection, load `session-start.md`. Before launch, an ended session there is released once its window is gone; updates give the placement rule.

**A refused dispatch** is recorded, and a stop or move ends it unlaunched (`control-server.md`). A `transient` refusal or a planner's retries each pass. At 30 minutes of refusals the operator gets one notice per attempt with the latest reason, and retries continue. A task’s `config` refusal ends it `refused`, back in `todo`. Replay requires keyed readiness. An uncertain launch stays reserved, with its wait shown in reads and one notice per distinct error. Recovery may handle these first (`recovery-classes.md`).

The host serializes dispatches by run ID, returning the run on replay. A failed launch runs the repo's release under the clone lock when the tip still matches and the original checkout is the branch's only one; otherwise guarded local cleanup reports leftovers, provisioned resources included. A run directory with no `run.json` or window is reused. Spawn uses the host's Git credentials and identity in clones under `~/.local/share/engine/control-repos`.

A moved task (`control-server.md`) waits until its old run's `release --moved` succeeds, and while its old host is unread, unless moved blind, telling the operator once. Releasing work `origin` lacks tells the operator, unless the move stayed on that host. A task waiting on another is released alike, resuming only there while `origin` lacks work, unless moved. A blind move's old run is released when its host answers, as is a done plan's. Until then, each kickoff warns the old session may still push: the new session fetches before each push and asks the operator about commits it lacks. Recovery's restart and move never go blind; to change them, load `recovery-classes.md`.

Operator-only `engine attempt reconcile <id> <evidence>` applies the vanish and early-death rules once a successful host read shows a started attempt's window gone with its run recorded, or a `dispatching` task attempt's with no window of its name and no run record (ending it vanished, its task in `todo`, as recovery may). Otherwise it refuses (`control-server.md`); unknown dispatch outcomes stay reserved. A spawn still in flight shows neither, and may open an orphan window that blocks the next dispatch until removed.

## Merge queue

Each repo gets one merge call per pass on the task host with its GitHub credential. Coordinated in-review tasks with no open question qualify. Fresh `merge-ready` requests for reviewed, gated commits go in request order. Pending checks, unknown mergeability and host failures yield. Retries qualify `CheckEvery` after the last call, across restarts. Earliest eligibility wins, then request order. A held finalisation turn admits only its final request. To change this, load `plan-finalisation.md`.

A behind, conflicting or moved head gets `merge-turn`. Other tasks can merge during refresh. A capacity-delayed executor's clock starts on wake. Before expiry, `engine task merge-extend <task> --body <reason>` adds 45 minutes, twice at most, recording `merge-extended`. After refresh, `merge-ready` rejoins at the back. Closed or branch-blocked PRs get `merge-refused` and an operator notice. Red checks refuse silently. External merges complete the task and notify the operator.

For delivery audit records and retries, load `review-records.md`.

**Refresh validation.** Before pushing, `engine revalidate <reviewed-sha> <pr-url>` checks for a clean checkout and verifies live PR parents and Git's automatic merge tree. It rechecks tree and HEAD after testing. An uncertain refresh runs the full dev or Make gate. A stricter card wins. For opt-in, load `project-context.md`.

Sophia OS uses its diff gate only for a named contributor off the fleet gate box, with the reviewed commit's three required statuses green. Only documentation Markdown and backend or frontend source paths qualify. Incoming docs use the reviewed head as baseline. PR docs can use the new base with green local gate evidence. Other combinations cover both sides from their common ancestor. The repository decides whether tests consume a document. Engine posts no statuses and still checks every new head.

**After the merge**, the `merged` update gives the session a cleanup turn, ending in `engine task cleaned`. Idle after it, it is released (`--left` stays on its thread, unaddressed); uncleaned, once idle `CleanupWait` after the merge or later cleanup wake, at once if its window is gone, telling the operator. Busy at `CleanupCap`, it is released if cleaned, else noticed. Other done sessions go once idle 10 minutes; releasing a background job notices. Outside legacy, recovery handles stalls and failing releases (`recovery-cleanup.md`).

A head outstaying its bound or failing `gh` repeatedly ends `merge-refused`, telling the operator why, unless recovery handles it (`recovery-classes.md`); so does one whose host is not in `hosts.toml`. Leaving in-review except for `needs-human` withdraws the entry (`merge-withdrawn`); a vanished task resumes in-review, keeping its entry. A lost merge result reads as merged.

## Reaching hosts

`engine host <op> --json` returns one JSON object on stdout and exits 0 on success, 1 on failure. The caller supplies model, effort and kickoff. The host reads only its `hosts.toml` launch line, harness binary, `path` and slots. The coordinator calls locally in-process and remotely over `ssh`. Its `~/.config/engine/host` must name a `hosts.toml` machine (`hosts-and-sessions.md`).

- `control-spawn`: Syncs engine's clone, then calls `spawn` with run credentials.
- `sync-repo`: Creates or fetches engine's clone; returns the default branch.
- `spawn`: Starts a session; the kickoff arrives on stdin (`session-start.md`).
- `status`: The host's fleet state (`telemetry.md`, `internal/hostops/status.go`).
- `collect`: Lists the run directory's index and files without uploading.
- `merge`: Merges a PR pinned to the reviewed head once open, green (no checks is green), mergeable, unblocked by branch rules and not behind its base; per check name the latest start counts. Pending waits; failure refuses.
- `ready`: Probes a repo's readiness (`readiness.md`).
- `check-work`, `plan-branch`, `integrate`: For conversion checks and integration branch operations, load `plan-delivery.md`.
- `typed`: Logs a text's hash before it is typed (`pane-input.md`).
- `diagnose`: Runs a one-shot diagnosis, no window or slot (`harnesses.md`).
- `github-times`: Reads a merged task's PR, push and CI times with `gh`, once per task; load `task-timeline.md`.
- `archive`: Sends a run's files and summary, before release and in a sweep; load `run-archive.md`.
- `release`: Closes the window and deletes its harness files. For a done task, runs the repo's `dev worktree release <branch>` if provided. Removes the worktree unless the run failed, was stopped or moved, hit a usage limit again, or has changes; a moved or waiting run's branch is first pushed, without force, and the reply says what `origin` lacks; deletes the local branch if its tip is the merged head (`--head`) or in `origin`'s default branch after a fetch, else notes the unmerged commits. Other releases keep the branch.

**The envelope.** Every reply, a failure too, carries `protocol`, `engine` and `host`. A failure is `{"error": …, "refused": true|false}`; `refused` means the op changed nothing. A refusal also carries `cause`: `config` when the host's own setup refuses (its `hosts.toml` entry, harness or pinned binary; `internal/hostops/hostops.go`), `transient` otherwise. An older host's reply without one is `transient`. Over SSH, exit 255 is an unreachable host. A caller refuses a reply on another protocol or from a non-engine host and tells the operator to run `engine setup --host <name>`.

**Failed calls leave sessions unknown.** A failed call or unreachable host triggers no death, failure, stall, restart or reap. Only a successful `status` missing the window shows it gone.

**An unreachable host is asked about**. Its first failed read is saved; a server outage restarts the count. After 15 minutes unreachable with tasks there, the operator gets one fleet question: wait (recommended), move its tasks as `engine host move` does, or stop each as `engine task stop` does. The next coordinating pass runs the answer once and says what it did. A host answering first resolves it `returned`, in one note on every task. While recovery handles the host, it waits (`recovery-classes.md`).

**A refused launch is asked about** once a host × harness has kept an item from starting for 10 minutes, with no break of two passes, unless recovery handles it: refusing its dispatch (any cause, a planner's too), or unlaunchable or avoided while holding a ready task. One fleet question per task, or per pair several share: wait (default) or stop, like `engine task stop` (`engine plan stop` for a planner). It resolves when its items launch.
