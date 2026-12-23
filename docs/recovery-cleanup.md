# Recovery: cleanup

> **Owns:** what the cleanup recovery class observes and does. **Not here:** legacy cleanup after the merge (`coordinator.md`), the other classes (`recovery-classes.md`), the policy, incidents and loop (`recovery-policy.md`), the decision points and legacy handling (`recovery-inventory.md`).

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
kept run's retries and notices wait too; and so, for any cause but a
kept release, does the done plan's stop. An item waiting on the
operator's answer, or stopped, is left to legacy, and a session at a
usage limit to the limit class. Failures are remembered in process, so a
restart, or a gap in retries before the wait is reached, starts it again.
The evidence holds no check of the run's work: a diagnosis learns of
unique work from a retry that refused, so preserving it takes a second
intervention.

`retry-cleanup` first asks the run's host to check its work
(`check-work`) and releases nothing while it holds uncommitted changes,
commits origin lacks past the landed head, an open PR, a problem engine
does not know, or cannot be checked; otherwise it makes the release, and
sends the notices, legacy makes of the session that pass. `preserve`
closes a session's window keeping its worktree and branch, pushing
nothing, or records a kept run released without releasing it, then
escalates, at once if the window will not close; its incident then
verifies as handed to the operator. Neither is taken while legacy would
not release the session, so neither cuts short a turn legacy waits out,
and an integrated task's session is never preserved: its plan's delivery
would release it. An orphaned window takes neither: recovery only waits
and escalates. In advise, a decision auto would refuse is not
recommended.
