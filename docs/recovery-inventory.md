# Recovery inventory

> **Owns:** every recovery decision point by class, with its legacy handling, and the safeguards that stay deterministic. **Not here:** what each class does instead (`recovery-classes.md`), the policy, incidents and the loop that replaces a decision point's handling (`recovery-policy.md`).

Every timer, retry and terminal transition in `internal/reconcile`,
`internal/controlrun`, `internal/control` and `internal/watch`, by class,
with its legacy handling.

## merge

Outside legacy, the merge class handles the refresh deadline, checks
pending, unknown mergeability, an unreachable host, `gh` failures and the
finalisation turn's deadline (`recovery-classes.md`, "Merge"); a host
missing from `hosts.toml` is always refused.

- **Refresh deadline** (the gate-based window in `merge-queue.md` plus granted extensions): merge-refused, the executor told to refresh; operator noticed.
- **Checks pending, or an unreadable reply** (`ChecksWait` 60m): merge-refused.
- **Mergeability unknown** (`MergeableWait` 10m): merge-refused.
- **Head's host unreachable** (`HostWait` 15m) **or not in `hosts.toml`**:
  merge-refused; operator noticed.
- **`gh` merge failures** (`GhFailures` 3 in a row): merge-refused; operator
  told to check sign-in.
- **Behind, conflict or head moved:** merge-turn to refresh.
- **Blocked, closed, red or merged elsewhere:** the normal rules: refused,
  or done with a notice.
- **Finalisation turn** (`FinalTurnWait` 2h, two 45m extensions): lapses are
  swept every pass, releasing the turn to the next waiter.
- **Final merge refused, or merged at another head:** turn released; task
  back to running, or the operator decides.
- **Integration calls** (`GhFailures` unknown outcomes; `HostWait` failing
  spell): integrate-refused, or one notice per spell; retried each pass.
- **Integration branch missing, moved or colliding:** the plan's integrations
  held; operator told once per tip.
- **Integrate-turn:** waits for a new request, with no deadline.

## session

Outside legacy, the session class handles all but the failed wake
(`recovery-classes.md`, "Session").

- **Unclaimed** (`ClaimWait` 5m): one notice, nothing stopped.
- **Waiting for input** (`StallWait` 10m): one notice per wait, naming a
  denied permission, a sign-in or a dialog; never at a hard stop or on the
  merge queue.
- **Hung** (`QuietWait` 1h without activity): one notice per stretch; nothing
  stopped.
- **Message wake failed:** retried next pass.

## death

Outside legacy, the death class handles the deaths below that legacy
dispatches again (`recovery-deaths.md`).

- **Claimed crash:** resumed on its branch with a notice; at `DeathCap` (3)
  in a row the task fails.
- **Early death** (before a claim): back to todo; a second fails the task.
- **Planner death:** without tasks, one restart then failure; after tasks,
  `DeathCap` then failure.
- **Upgrade death** (within `UpgradeLead` 10m of an upgrade, unended ones
  closed after `UpgradeMax` 1h), **host-wide loss or after a stop:**
  uncounted.
- **Out of memory:** the notice names it; counting is unchanged.
- **Unlaunched dispatch confirmed:** ended, back to todo.

## dispatch

Outside legacy, the dispatch class handles repeated refusals, an uncertain
or stale reservation and a held ready task (`recovery-classes.md`,
"Dispatch").

- **Refused for setup:** ended; the pair avoided for `RefusedHold` (10m);
  one notice per pair and reason.
- **Refused otherwise:** relaunched every pass; a notice after 30m; a
  question (`RefusedAskAfter` 10m): wait or stop.
- **Uncertain launch:** stays reserved and is replayed with the same
  credential; one notice per distinct error; no deadline.
- **Nowhere to place, unlaunchable or signed-out harness, key not ready:**
  waits, with one notice per reason.
- **Moved task:** the next dispatch waits for the old window's release.

## limit

The limit class handles these decision points in auto. Legacy handling:

- **Known reset:** `continue` typed at reset plus `ResumeDelay` (2m);
  placement on the pair gated until then.
- **Unknown reset:** `continue` and one placement probe every `ProbeEvery`
  (30m); a note after `ProbeNote` (12h).
- **Still limited** 10m after `continue`: one notice per reset. A reset
  over 24h away: one notice, nothing typed.
- **Death at a limit:** uncounted; redispatched after the reset.
- **Room elsewhere:** a question, wait or move; wait recommended under
  `LimitWaitUnder` (2h); no answer means wait.
- **Rejected API key:** automated input suspended until a turn succeeds.

## host

Outside legacy, the host class handles an unreachable host, a host-wide
loss and a burst of deaths on one host (`recovery-classes.md`, "Host").

- **Unreachable with tasks** (`UnreachableAsk` 15m): a question, wait, move
  or stop; resolved when the host answers.
- **Deaths in a burst** (of `FailureBurst` 2 tasks, each within
  `FailureWindow` 10m): none beyond each death's own handling.
- **tmux server lost:** attempts marked lost; one notice.
- **Readiness failed or unknown, tmux directory gone, paused:** placement
  skips the host; one note per reason. Readiness is reprobed every
  `ReadyEvery` (5m).
- **Moved off an unread host:** the resume waits; one notice.
- **`hosts.toml` unreadable:** one notice; nothing coordinated.

## cleanup

Outside legacy, the cleanup class handles an overdue or busy cleanup, a
background job at release, a release failing for `ReleaseFailWait` (10m)
and an orphaned window (`recovery-cleanup.md`).

- **Done without merge:** released after `StallWait` idle.
- **Merged:** released after `CleanupWait` (15m) idle, at once when cleaned
  or the window is gone; a notice at `CleanupCap` (30m) busy.
- **Background job at release:** released with it; one notice.
- **Failed release of a done session:** retried every pass, logged only.
- **Stopped or moved window:** release retried every pass; unpushed work
  noticed.
- **Kept delivery runs and branches:** retried every pass, one notice per
  reason; a gone host gives up with a notice.
- **Window no attempt owns:** nothing.

## server

- **Outage** (a pass more than `OutageGap` 5m after the last): wait clocks
  restart; idle sessions woken once to retry.
- **Watcher:** one alert after `Strikes` (2) failed probes, one when it
  answers again; a failed send retried each minute. Outside legacy it also
  recovers the outage (`recovery-classes.md`, "Server"); the alerts stay.
- **CLI uncertain delivery:** retried once with the same request key.

## Deterministic safeguards

These stay deterministic in every mode: the 30s pass and 2m merge-check
cadences; the session view's observations, reread after 45s and unknown
after 2m; one merge host call per repo per pass; bounded steps per pass;
pinned-head, landed-commit and final-turn checks; an unreadable host never
read as a dead session; request-key receipts and notice keys; store, HTTP
and probe timeouts; and the reserve checks on version, hold, question, stop
and pause.
