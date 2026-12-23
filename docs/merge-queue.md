# Merge queue

> **Owns:** each repo's merge queue: its order, what must hold for a merge, the operator's approval to merge while behind, refreshes, how an entry ends and what follows a merge. **Not here:** the coordinator's pass and the `merge` host op's transport (`coordinator.md`), a plan's final PR and its turn (`plan-finalisation.md`), what an executor does (`plugins/engine/skills/engine/references/server.md`).

Each repo gets one merge call per pass, on the task's host with its GitHub credential. Coordinated in-review tasks with no open question qualify. Fresh `merge-ready` requests for reviewed, gated commits go in order. Pending checks, unknown mergeability and host failures yield. Retries qualify `CheckEvery` after the last call, across restarts. Earliest eligibility wins, then request order. A held finalisation turn admits only its final request. To change this, load `plan-finalisation.md`.

## What the host checks

On each fresh PR read, in order

1. The PR is open at the requested head. The server took the request only with an `APPROVED` verdict.
2. No check is red or pending, and nothing conflicts.
3. No GitHub review or branch rule blocks it.
4. A head that contains its base merges.
5. A PR GitHub reports `BEHIND` gets `merge-turn`, whatever the operator approved: that branch rule requires an up-to-date branch.
6. A head behind its base merges if the operator approved that PR at that head.
7. In relaxed mode the safety rule can also allow it. Otherwise `merge-turn` explains why.

The merge is pinned to the head. If GitHub refuses it as not up to date, that is a `merge-turn` too, not a failure.

## Safety rule

Strict is the default. Only the operator sets `engine repo behind <repo> relaxed --rule-file <toml> --version <n>` or restores `strict` without a file. Removing all named checks restores strict. The server keeps the map and records changes. An example rule follows.

```toml
leaf = ["docs"]
[paths]
"src/" = ["api", "ui"]
"src/docs/" = ["docs"]
```

Every path must match. The longest literal prefix wins. Compare both sides against one base commit, counting both rename names. Reject incomplete lists (including 300 files) and shared files. Shared areas require one side to touch only leaves. Allow at most ten commits behind and require outright success for each current contract check.

## The operator's approval

An approval covers one task's PR at one full head, to merge while behind its base. It bypasses only step 7 and never permits `gh pr merge`. It is a `merge-approved` update on the task, with no other record, so every pass reads it afresh (`StandingApproval`, `internal/control/merge_approval.go`).

The operator gives it in either way, before or after the request:

- `engine task merge-approve <task> --head <sha> --body <why>`. It also answers an open question that offers the same merge.
- The choice "Merge tested head" on a question. `engine ask <task> … --merge-head <sha>` makes the server add that choice, last, and a line naming the PR and head. No asker can word a choice that way. The answer's first line must be the choice exactly; a note may follow. The approval is recorded with the resolution.

Workers, the coordinator and recovery get a 403. Text typed in a session's pane arrives on the session's credential, so it never approves: the question stays open and a `pane-refused` update tells the session where the operator can answer.

Both are refused for plan delivery, whose final PR never merges behind, for a task with no PR, and for a head other than the queued one.

It ends 24 hours after it was given, when the task requests another head, and when the task stops, fails, or goes back to `running`. An approval given during a question's hold also ends if the answer returns the task to `running`. A base that moves again does not end it. Approving the same head again starts a new 24 hours. An entry told to refresh is due again at once.

**What is recorded.** The `merged` update names the head, the base commit judged, how many commits behind it was and the approval or rule version, in its text and its `behind` field. The base can still move between the check and the merge, so the host then compares the merge commit's first parent with the base it judged and reports a difference. A rebase merge cannot show this, and says so. After a lost reply, read back the first parent with the saved permission. Open PRs require fresh authority.

Older hosts can refuse the argument. Run `engine setup --host <name>`.

No post-merge gate runs. Repair plans list such merges for 48 hours with the strict command.

## Refreshes and endings

A behind, conflicting or moved head gets `merge-turn`. Other tasks can merge during refresh. The window freezes at 125% of the task’s longest passing gate plus 30 minutes, bounded to 45–180 minutes (45 without evidence). A capacity-delayed clock starts on wake. Before expiry, `engine task merge-extend <task> --body <reason>` adds 45 minutes, twice at most, recording `merge-extended`. After refresh, `merge-ready` rejoins at the back. Closed or branch-blocked PRs get `merge-refused` and an operator notice. Red checks refuse silently. External merges complete the task, notifying the operator.

For delivery audit records and retries, load `review-records.md`.

**Refresh validation.** Before pushing, `engine revalidate <reviewed-sha> <pr-url>` checks for a clean checkout and verifies live PR parents and Git's automatic merge tree. It rechecks tree and HEAD after testing. An uncertain refresh runs the full dev or Make gate. A stricter card wins. For opt-in, load `project-context.md`.

Sophia OS requires a named contributor off the fleet gate box and three green statuses for its diff gate. Only documentation Markdown and backend or frontend source paths qualify. Incoming docs use the reviewed head as baseline. PR docs can use the new base with green local gate evidence. Others cover both sides from their common ancestor. The repository decides whether tests consume a document. Engine posts no statuses and still checks every new head.

A head outstaying its bound or failing `gh` repeatedly ends `merge-refused`, telling the operator why, unless recovery handles it (`recovery-classes.md`); so does one whose host is not in `hosts.toml`. Leaving in-review except for `needs-human` withdraws the entry (`merge-withdrawn`); a vanished task resumes in-review, keeping its entry. A lost merge result reads merged.

## After the merge

The `merged` update gives the session a cleanup turn, ending in `engine task cleaned`. Idle after it, it is released (`--left` stays on its thread, unaddressed); uncleaned, once idle `CleanupWait` after the merge or later cleanup wake, at once if its window is gone, telling the operator. Busy at `CleanupCap`, it is released if cleaned, else noticed. Other done sessions go once idle 10 minutes; releasing a background job notices. Outside legacy, recovery handles stalls and failing releases (`recovery-cleanup.md`).
