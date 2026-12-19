# Recovery classes

> **Owns:** what each recovery class observes and does: recovery's restart, move and hold, and the merge, dispatch and cleanup classes. **Not here:** the policy, incidents, budgets and loop that run them (`recovery-policy.md`), their decision points and legacy handling (`recovery-inventory.md`), a diagnosis's evidence (`recovery-diagnosis.md`).

## Restart, move and hold

A class applies these through `Coordinator.Replace`
(`internal/controlrun/replace.go`): one coordinator-only `recovery-*`
transition under the action's key, verified by `View.Replaced`.

- **Restart and move** end the running attempt `moved`, with the action's
  key, revoking its credential and keeping the item's state and merge queue
  place. A restart keeps its host and harness; a move takes any other host.
  Each refuses a held item, one waiting on the operator, a stopped plan, an
  execution other than the decision's or not running, and a host the latest
  pass did not read: recovery never moves blind. It also refuses when no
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
  marked as recovery's; only the operator's resume lifts it.
- A `moved` ending neither counts toward `DeathCap` nor resets it.

## Merge

The merge class (`internal/controlrun/merge_recovery.go`) handles the
queue's five bounds and the finalisation turn's deadline, one incident
per cause, task and attempt. While recovery handles a cause, as the loop's
one-handler rule decides, the queue holds the request instead of refusing
it: the entry keeps its place and records the bound as `overdue`. A held
head yields like a pending head, called every `CheckEvery`; a held
refresh stays out of the merge order. Either way other PRs merge. A plan's
final request is refused at its bounds, as its turn pauses the queue. A
turn past its deadline, its task in review and no task waiting for it, is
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

The cleanup class (`internal/controlrun/cleanup_class.go`) keys one
incident per cause, item and attempt: `cleanup-overdue`, a landed task's
live session idle `CleanupWait` without a cleanup report; `cleanup-busy`,
one still in a turn at `CleanupCap`; `background-job`, a done session due
for release that only a background job keeps busy; `release-failed` and
`kept-release-failed`, a done session's release, or an integrated task's
kept run's after delivery, failing for `ReleaseFailWait`; and
`orphaned-session`, keyed by host and window, a live window of an item's
name on a host that answered that none of its attempts owns.

While recovery handles a session's stall, its release or notice waits; a
kept run's retries and notices wait too; and so, for a stall or an
orphan, does the done plan's stop. Failures are remembered in process, so
a restart, or a gap in retries before the wait is reached, starts it
again. `probe` reads
the pass's host status or run record. `retry-cleanup` first asks the
run's host to check its work (`check-work`) and releases nothing while it
holds uncommitted changes, commits origin lacks past the landed head, an
open PR, a problem engine does not know, or cannot be checked; otherwise
it makes the release, and sends the notices, legacy makes of the session
that pass, and is refused when legacy would not release it: neither it
nor `preserve` cuts short a turn legacy waits out. An item waiting on the
operator's answer is left to legacy. `preserve` closes a
session's window keeping its worktree and branch, as a stop does, or
records a kept run released without releasing it, then escalates, as it
does at once when the window will not close. An
integrated task's session is never preserved: its plan's delivery would
release it. Either verifies once the attempt ended or the kept run is
recorded released. An orphaned window takes neither: recovery only waits
and escalates.
