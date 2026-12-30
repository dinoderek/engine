# Merge queue

> **Owns:** each repo's merge queue: its order, what must hold for a merge, the operator's approval to merge while behind, refreshes, how an entry ends and what follows a merge. **Not here:** the coordinator's pass and the `merge` host op's transport (`coordinator.md`), the relaxed rule, what a refresh tests and what a merge while behind records (`merge-behind.md`), a plan's final PR and its turn (`plan-finalisation.md`), what an executor does (`plugins/engine/skills/engine/references/server.md`).

Each repo gets one merge call per pass, on the task's host with its GitHub credential. Coordinated in-review tasks with no open question qualify. Fresh `merge-ready` requests for reviewed, gated commits go in order. Pending checks, unknown mergeability and host failures yield. Retries qualify `CheckEvery` after the last call, across restarts. Earliest eligibility wins, then request order. Each finalisation turn, once offered to a task whose session has a slot, reserves only that task’s host, an undelivered offer for ten minutes at most. Other hosts remain eligible. During a turn, `engine merge-queue` shows each entry’s `host` and, if paused, the task in `held_by`. To change this, load `plan-finalisation.md`. `engine queue` shows every queue at once, with the calls in progress (`queue-report.md`).

## What the host checks

On each fresh PR read, in order

1. The PR is open at the requested head. The server took the request only with an `APPROVED` verdict.
2. No check is red or pending, and nothing conflicts.
3. No GitHub review or branch rule blocks it.
4. A head that contains its base merges.
5. A PR GitHub reports `BEHIND` gets `merge-turn`, whatever the operator approved: that branch rule requires an up-to-date branch.
6. A head behind its base merges if the operator approved that PR at that head.
7. In relaxed mode it merges unless the operator's map makes it an exception. Otherwise `merge-turn` says why and, in relaxed mode, what the refresh must test. To change this, load `merge-behind.md`.

The merge is pinned to the head. If GitHub refuses it as not up to date, that is a `merge-turn` too, not a failure.

## The operator's approval

Delegated decisions can grant the same approval (`unattended.md`). Overturning revokes it. An approval covers one PR, a task's or a plan's final one, at one full head, to merge while behind its base. It bypasses only step 7 and never permits `gh pr merge`. It is a `merge-approved` update on the task, with no other record, so every pass reads it afresh (`StandingApproval`, `internal/control/merge_approval.go`).

The operator gives it in either way, before or after the request:

- `engine task merge-approve <task> --head <sha> --body <why>`. It also answers an open question that offers the same merge.
- In strict mode, the choice "Merge tested head" on a question. In relaxed mode the ask is a 409. `engine ask <task> … --merge-head <sha>` makes the server add that choice, last, and a line naming the PR and head. No asker can word a choice that way. The answer's first line must be the choice exactly; a note may follow. The approval is recorded with the resolution.

Workers, the coordinator and recovery get a 403. Text typed in a session's pane arrives on the session's credential, so it never approves: the question stays open, and after a pick a `pane-refused` update tells the session where the operator can answer.

Both are refused for a task with no PR and for a head other than the queued one. In plan delivery only the acceptance task takes one, at the plan's recorded tip, and never for a queued rebase. A question gives up the finalisation turn: once approved, take it again and request the same head.

It ends 24 hours after it was given, when the task requests another head, and when the task stops, fails, or goes back to `running`. An approval given during a question's hold also ends if the answer returns the task to `running`. A base that moves again does not end it. Approving the same head again starts a new 24 hours. An entry told to refresh is due again at once.

## Refreshes and endings

A behind, conflicting or moved head gets `merge-turn`. Other tasks can merge during refresh. The window freezes at 125% of the task’s longest passing gate plus 30 minutes, bounded to 45–180 minutes (45 without evidence). A capacity-delayed clock starts on wake. Before expiry, `engine task merge-extend <task> --body <reason>` adds 45 minutes, twice at most, recording `merge-extended`. After refresh, `merge-ready` rejoins at the back. Closed or branch-blocked PRs get `merge-refused` and an operator notice. Red checks refuse silently. External merges complete the task, notifying the operator.

For delivery audit records and retries, load `review-records.md`.

A head outstaying its bound or failing `gh` repeatedly ends `merge-refused`, telling the operator why, unless recovery handles it (`recovery-classes.md`); so does one whose host is not in `hosts.toml`. After `gh` failures or a missing host the task is stuck (`reports.md`) until it asks again or that session ends. Leaving in-review except for `needs-human` withdraws the entry (`merge-withdrawn`); a vanished task resumes in-review, keeping its entry. A lost merge result reads merged.

## After the merge

The `merged` update gives the session a cleanup turn, ending in `engine task cleaned`. Idle after it, it is released (`--left` stays on its thread, unaddressed); uncleaned, once idle `CleanupWait` after the merge or later cleanup wake, at once if its window is gone, telling the operator. Busy at `CleanupCap`, it is released if cleaned, else noticed. Other done sessions go once idle 10 minutes; releasing a background job notices. Outside legacy, recovery handles stalls and failing releases (`recovery-cleanup.md`).
