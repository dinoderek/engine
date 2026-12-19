# Recovery classes

> **Owns:** what each recovery class observes and does: recovery's restart, move and hold, and the merge, dispatch and session classes. **Not here:** the policy, incidents, budgets and loop that run them (`recovery-policy.md`), their decision points and legacy handling (`recovery-inventory.md`), a diagnosis's evidence (`recovery-diagnosis.md`).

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

## Session

The session class (`internal/controlrun/session_class.go`) keys one
incident per cause, item and attempt, on the legacy rules' own terms
(`recovery-inventory.md`, "session"): `session-unclaimed`,
`session-stalled` and `session-quiet`, a planner's stall and quiet too.
Meanwhile its stall or quiet notice waits.

A session held at a dialog, waiting after a permission denial or with
its harness signed out goes to the operator at once, with no diagnosis,
naming what holds it; the legacy notice then follows. `wake` posts the
coordinator's message on the item, which the inbox points the idle
session at. The applier refuses it, whatever the decision, unless the
pass shows the session idle, at no dialog, denial, sign-in, hard stop,
question, merge or cleanup. An incident wakes once: after that its
bundles no longer allow `wake`, so a second is rejected and escalates.
An update its attempt writes after the wake, the session's or pane input
typed into it, verifies it, or an unclaimed session's claim; transcript
activity, which the typed pointer moves, does not.
`restart` and `move` are the transitions above.
