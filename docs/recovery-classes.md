# Recovery classes

> **Owns:** what each recovery class observes and does: recovery's restart, move and hold, and the merge, dispatch, session, host, limit and server classes. **Not here:** the cleanup class (`recovery-cleanup.md`); the death class (`recovery-deaths.md`); the policy, incidents, budgets and loop that run them (`recovery-policy.md`), their decision points and legacy handling (`recovery-inventory.md`), a diagnosis's evidence (`recovery-diagnosis.md`).

## Restart, move and hold

A class applies these through `Coordinator.Replace`
(`internal/controlrun/replace.go`): one coordinator-only `recovery-*`
transition under the action's key, verified by `View.Replaced`.

- **Restart and move** end the running attempt `moved`, with the action's
  key, revoking its credential and keeping the item's state and merge queue
  place. A restart keeps its host and harness. A move takes another host,
  or another harness on the same host for an unpinned subscription task
  at a usage limit.
  Each refuses a held item, one waiting on the operator, a stopped plan, an
  execution other than the decision's or already ended except at a usage
  limit, a rejected API key, and a host the latest pass did not read. It also refuses when no
  host that answered could take the replacement by placement's verdict,
  slots aside. A planner only restarts, while its plan is approved, and
  resumes told to reuse the cards it made.
- **Replacement.** The old window is released as after the operator's
  move, a task's branch pushed first without force. The item waits for that
  release, however long its host goes unread or if it leaves `hosts.toml`,
  and while the old window shows live. A move whose release left work
  `origin` lacks, or reported no branch head, waits for good, telling the
  operator once. The new session's host refuses a worktree lacking the head
  the release found.
- **Hold** holds a task whose execution ended as the operator's stop does,
  marked as recovery's; only a resume by the operator or its initiative's session lifts it.
- A `moved` ending neither counts toward `DeathCap` nor resets it.
- After a death, the death class's resume, restart and move instead
  release the item's waiting dispatch (`recovery-deaths.md`).

## Merge

The merge class (`internal/controlrun/merge_recovery.go`) handles the
queue's five bounds and the finalisation turn's deadline, one incident
per cause, task and attempt. While recovery handles a cause, as the loop's
one-handler rule decides, the queue holds the request instead of refusing
it: the entry keeps its place and records the bound as `overdue`. A held
head yields like a pending head, called every `CheckEvery`; a held
refresh stays out of the merge order. Either way other PRs merge. A plan's
final request is refused at its bounds, as its turn pauses other merges on its host. A
turn past its deadline, its task in review and no local waiter, is
kept, and pauses the queue no longer: the final PR may fall behind and get
a merge turn. A new request, a reply within bounds or a question clears
the bound; a failed call does not. A definitive answer, a moved head
included, follows the normal rules with no diagnosis.

`probe` reads the queue's latest reading of the PR, or the host's status
this pass. `wake` tells the task what is held and what to do; `rework`
sets it running, which withdraws its request, then says why. Either is
verified only by progress recovery did not make: the PR merged, or the
task requested the merge again at another reviewed head. Verification
resets the budget, so a reading back within bounds, a request at the same
head, a rework's return to running or a new attempt never counts. After
an escalation, the next call or sweep refuses or releases as in legacy.

## Dispatch

The dispatch class (`internal/controlrun/dispatch_class.go`) keys one
incident per cause, item and attempt: `dispatch-refused`, a dispatch its
host refused for 10 minutes, a planner's too; `launch-uncertain`, a launch
of unknown outcome for 10 minutes; `reservation-stale`, a reservation
neither launched nor replayed for 10 minutes; and, at once, `start-held`,
a ready task nothing could take with every slot free, or only a pair that
cannot launch it or refused it for its setup.

Meanwhile the 30-minute refusal notice, the refused-launch question and
the no-host notice wait; retries, replays and per-error notices go on. A
hold with no open incident, as a later priority group's, is asked about.
`probe` reads the pass's host status, readiness or run record. `reassign`
ends a task's reserved dispatch, with no launch in flight or unresolved,
as a setup refusal does: placement avoids the pair for `RefusedHold` and
places the task by its usual rules, so another pair must be able to take
it. `reconcile` ends a task's reserved dispatch vanished by `engine
attempt reconcile`'s rule, on the pass's read and a fresh one. Neither
touches a planner's or one an operator's stop or move is ending; an
unknown outcome never starts a second worker. Only the item's start
verifies either.

## Cleanup

To change the cleanup class, load `recovery-cleanup.md`.

## Session

The session class (`internal/controlrun/session_class.go`) keys one
incident per cause, item and attempt, on the legacy rules' own terms
(`recovery-inventory.md`, "session"): `session-unclaimed`,
`session-stalled` and `session-quiet`, a planner's stall and quiet too.
Meanwhile its stall or quiet notice waits. A wait on engine is no stall
(`session-signals.md`): once verified, it closes the incident, escalated or
not.

A session held at a dialog, waiting after a permission denial or with
its harness signed out goes to the operator at once, even under its
host's fleet incident, with no diagnosis,
naming what holds it; the legacy notice then follows. `wake` posts the
coordinator's message on the item, which the inbox points the idle
session at. The applier refuses it, whatever the decision, unless the
pass shows the session idle, at no dialog, denial, sign-in, hard stop,
question, cleanup or wait on engine. An incident wakes once: after that its
bundles no longer allow `wake`, so a second is rejected and escalates.
An update its attempt writes after the wake, the session's or pane input
typed into it, verifies it, or an unclaimed session's claim; transcript
activity, which the typed pointer moves, does not.
`restart` and `move` are the transitions above.

## Host

The host class (`internal/controlrun/host_class.go`) opens one fleet
incident per host event, keyed by its host, cause and generation, with a
child for each attempt the event holds or took: `unreachable`, a host
unread for 15 minutes with tasks there, keyed by the stretch's start;
`sessions-lost`, a host-wide loss (a tmux restart or a reboot), watched
for 30 minutes; and `failures`, crashes or early deaths there of two or
more tasks, each within 10 minutes of the last, watched for 30 minutes
after it. The evidence of a loss or a burst says when it settles.
Children never diagnose. Another class's new incident on a task whose
current attempt is there is correlated under the open fleet incident,
and starts no round until it closes or escalates.

Meanwhile the unreachable-host question waits; the loss's notice is still
sent. `probe` reads the pass's host status or readiness. `pause` sets
recovery's own pause, on a host not paused, for an open incident: the
host record keeps its incident, and `engine host status` says it is
recovery's. `evacuate` pauses, then moves each running task off by
recovery's move, only off a host the pass read, run records included:
work on an unread host is held where it is, and escalates once the
budget is spent. `unpause` lifts only its incident's pause, once the
event is over and the host healthy: read, ready, its run records read
and every session there known. A pause or an evacuation is verified only
then. While its pause holds on an unhealthy host, the incident stays
observed, escalated or not; its close lifts the pause in the same write.
Like any paused host, it runs no diagnosis. The operator's pause, resume
or move takes recovery's pause over, so recovery never lifts theirs, nor
pauses the host again for that incident.

## Limit

One incident per execution follows subscription or named-key exhaustion,
including far resets, repeated probes, a continued session still limited
after 10 minutes, and a death at a limit. Death is recorded immediately
and does not count as a crash. Failed probes carry their budget across
restarts. A rejected key or a stuck continue calls for escalation.

In auto, recovery replaces new limit questions and the legacy session
actions while it handles the limit. An existing question stays with the
operator. In advise, the initial single-task choice includes the
recommendation once its first diagnosis ends. The session notice can
carry advice for a group or where no choice is available.
A wait on a known reset schedules that reset, even beyond the normal
wait bound. A live resume rechecks the window and types once per reset.
A dead attempt's resume authorizes dispatch in place, subject to the
placement reset and probe rules. If recovery escalates, these rules can
still start a probe in place. A refused launch keeps that destination.
A planner stays on its host.

A move requires a readable destination with a free slot, harness capacity
and quota. A pinned harness stays pinned. Subscription sessions keep
subscription billing, and keyed tasks keep their key and harness.
The old writer is released and branch continuity checked through the
replacement transition. Recovery verifies a live session that clears
its limit or a replacement that claims work and runs clear of the limit.

## Server

The watcher (`internal/watch`) runs the server class on the Mac, as the
server cannot, with the Mac's own `hosts.toml` policy; the coordinator
registers none. Outside legacy, the second failed call in a row opens one
outage, identified by the server's host and its first failure and kept in
`~/.local/share/engine/watch.json`, so a restarted watcher, or a streak
restarted after the Mac slept, carries it on.

- **Evidence.** At each check the watcher reads the unit's `ActiveState`,
  `SubState` and `Result`, and the maintenance mark, over its own SSH
  (`internal/serverops/unit.go`). `engine upgrade` sets the mark,
  `~/.local/share/engine/server/maintenance` on the server's host, before
  its stop, and clears it after its start. A mark, or a unit inactive with
  result `success`, a stop on purpose, holds the outage: no round runs.
- **Rounds** run on the Mac, with its default harness or else its first,
  within the watcher's pass, `max_diagnoses` per outage. `wait` and
  `probe` look again at their next check; the read is the probe.
- **`start-service`** is offered only for a unit `failed`, or inactive with
  another result, with no mark and `max_interventions` above zero; in
  `auto`, only with a fresh policy too: the Mac's revision is the one the
  server's recovery status showed at its last answer, read at each answer
  while the Mac's policy is not legacy. Otherwise only
  `wait`, `probe` and `escalate`. Before starting, the watcher rereads the
  policy and the unit; a failed recheck supersedes the decision until its
  next check. The start's own command refuses while the mark is set,
  superseding it. The intent is saved first, and an outage starts once: a
  recorded start not known to have run is applied if the unit now runs,
  else failed.
- **Verify.** The server answering verifies the start, and its outage gap
  takes over (`recovery.md`, 1). Still unanswered at the decision's next
  check, the start fails. A failed start, a spent budget, or a diagnosis
  that fails, escalates or gives no valid decision escalates once, then
  the watcher only watches.
- **Report.** Once the server answers, the watcher sends each ended outage
  with the operator-only `outage-report`. The server records it, closed, as
  a `server` incident with cause `unanswered` and the outage as its
  generation; a resend replays it, and a refused report is dropped.
  `engine recovery status` lists it.
