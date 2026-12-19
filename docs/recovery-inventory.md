# Recovery inventory

> **Owns:** every recovery decision point by class, with its legacy handling, and the safeguards that stay deterministic. **Not here:** the policy, incidents and the loop that replaces a decision point's handling (`recovery-policy.md`).

Every timer, retry and terminal transition in `internal/reconcile`,
`internal/controlrun`, `internal/control` and `internal/watch`, by class,
with its legacy handling.

## merge

Outside legacy, the merge class handles the refresh deadline, checks
pending, unknown mergeability, an unreachable host, `gh` failures and the
finalisation turn's deadline (`recovery-policy.md`, "Merge"); a host
missing from `hosts.toml` is always refused.

- **Refresh deadline** (`TurnWait` 45m, at most `MaxTurnExtensions` (2) 45m
  extensions): merge-refused, the executor told to refresh; operator noticed.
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

- **Unclaimed** (`ClaimWait` 5m): one notice, nothing stopped.
- **Waiting for input** (`StallWait` 10m): one notice per wait, naming a
  denied permission, a sign-in or a dialog; never at a hard stop or on the
  merge queue.
- **Hung** (`QuietWait` 1h without activity): one notice per stretch; nothing
  stopped.
- **Message wake failed:** retried next pass.

## death

Outside legacy, the death class handles a claimed crash before the cap, an
early death, an out-of-memory death, an upgrade death and a planner's first
early death, once its attempt has ended as in legacy: one incident per
attempt, and one per host and loss for a host-wide loss. The incident holds
the item's next dispatch, its slot left to other items, until a decision
releases it: `resume` as legacy
places it (on a host incident, every item lost there), `restart` on the
dead session's host and harness, `move` on another host, the one with the
most available memory after an out-of-memory kill. `wait` backs off; `hold`
holds a task as recovery's, settling the death: once the operator resumes
it, legacy dispatches it. A host-wide loss is resumed or waited on as one,
never item by item. Advise releases it once a round ends, whatever it
advised, and never pins placement. Released, the incident holds nothing and starts no round but on
a new death near it, until the dispatch happens. The death's notice says
recovery chooses, or in advise that the dispatch waits for its advice,
instead of what comes next; an upgrade death keeps its engine-bug notice.
A release is verified when a newer execution claims the work, on the dead
host for a restart and off it for a move; a host's resume when nothing
lost there still waits. A release still waiting for a slot at its next
check fails, and the next round reassesses it. Crashes in a row, the cap,
a second early death and a planner's stop are counted as in legacy across
replacements, and never diagnosed.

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

- **Unreachable with tasks** (`UnreachableAsk` 15m): a question, wait, move
  or stop; resolved when the host answers.
- **tmux server lost:** attempts marked lost; one notice.
- **Readiness failed or unknown, tmux directory gone, paused:** placement
  skips the host; one note per reason. Readiness is reprobed every
  `ReadyEvery` (5m).
- **Moved off an unread host:** the resume waits; one notice.
- **`hosts.toml` unreadable:** one notice; nothing coordinated.

## cleanup

- **Done without merge:** released after `StallWait` idle.
- **Merged:** released after `CleanupWait` (15m) idle, at once when cleaned
  or the window is gone; a notice at `CleanupCap` (30m) busy.
- **Stopped or moved window:** release retried every pass; unpushed work
  noticed.
- **Kept delivery runs and branches:** retried every pass, one notice per
  reason; a gone host gives up with a notice.

## server

- **Outage** (a pass more than `OutageGap` 5m after the last): wait clocks
  restart; idle sessions woken once to retry.
- **Watcher:** one alert after `Strikes` (2) failed probes, one when it
  answers again; a failed send retried each minute.
- **CLI uncertain delivery:** retried once with the same request key.

## Deterministic safeguards

These stay deterministic in every mode: the 30s pass and 2m merge-check
cadences; the session view's observations, reread after 45s and unknown
after 2m; one merge host call per repo per pass; bounded steps per pass;
pinned-head, landed-commit and final-turn checks; an unreadable host never
read as a dead session; request-key receipts and notice keys; store, HTTP
and probe timeouts; and the reserve checks on version, hold, question, stop
and pause.
