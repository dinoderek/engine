# Recovery policy

> **Owns:** the `[recovery]` table of `hosts.toml`: its keys, modes, classes, actions, narrowing rules, defaults and reload; and the inventory of recovery decision points, each with its class and current handling. **Not here:** how the operator recovers by hand (`recovery.md`), the rest of `hosts.toml` (`hosts-and-sessions.md`), what each signal means (`session-signals.md`).

## Policy

`internal/recovery` holds the vocabulary and the pure logic; `internal/hosts`
decodes the table with it. The coordinator holds the effective policy and its
revision.

```toml
[recovery]
mode = "auto"
max_concurrent = 1
diagnosis_seconds = 120
max_diagnoses = 3
max_interventions = 2
max_wait_minutes = 30

[recovery.host]
mode = "advise"

[recovery.session]
actions = ["wait", "wake", "restart"]
```

**Modes**, narrowest first: `legacy` keeps the deterministic rules below, with
no diagnosis; `advise` diagnoses and recommends through the operator's
existing choices, never intervening; `auto` executes the chosen action. The
global `mode` left out, the whole table included, is `legacy`; a class
`mode` left out is the global one.

**Keys.** The table takes `mode`, `actions` and these bounds; anything else
is refused.

| Key | Default | Range |
| --- | --- | --- |
| `max_concurrent` | 1 | 1–16 |
| `diagnosis_seconds` | 120 | 10–1800 |
| `max_diagnoses` | 3 | 1–10 |
| `max_interventions` | 2 | 0–10 |
| `max_wait_minutes` | 30 | 1–1440 |

**Classes and their actions.** A `[recovery.<class>]` table takes `mode` and
`actions`. `escalate` belongs to every class and cannot be removed.

| Class | Actions |
| --- | --- |
| `merge` | `wait`, `probe`, `wake`, `rework` |
| `session` | `wait`, `wake`, `restart`, `move` |
| `death` | `wait`, `resume`, `restart`, `move`, `hold` |
| `dispatch` | `wait`, `probe`, `reassign`, `reconcile` |
| `limit` | `wait`, `resume`, `move` |
| `host` | `wait`, `probe`, `pause`, `evacuate`, `unpause` |
| `cleanup` | `wait`, `retry-cleanup`, `preserve` |
| `server` | `wait`, `probe`, `start-service` |

`wait` is no intervention until a named next check; `probe` reruns a named
read-only probe; `rework` returns a merge request for corrective work;
`restart` is in place, `move` relocates; `hold` is a recovery-owned placement
hold; `reassign` gives a dispatch another host or harness; `reconcile` ends a
proven-absent launch; `unpause` lifts only recovery-owned pauses; `preserve`
keeps the worktree and escalates.

**Narrowing.** The global mode is a ceiling: a class mode only narrows it,
and one above it has no effect. A class's actions are those it supports,
intersected with the global `actions` and the class `actions` when either is
set, plus `escalate`. An empty list permits no intervention. The global list
may name any action; a class list only its class's, each once.

**Revision.** A short hash of the effective values, so files with the same
effect share one. `RecoveryPolicy` on the coordinator returns the policy.

## Reload and errors

The coordinator reads `hosts.toml` on every pass that coordinates work;
that read is the reload. A
`[recovery]` violation names its table and key, like the rest of the file,
and fails only the policy:

- **After a good read,** the coordinator keeps the last good policy.
- **At first read,** the policy is `legacy` everywhere: no autonomous action.
- Either way coordination carries on, and the operator gets one host notice
  per distinct error in each run of errors. Fixing the table ends the run, so
  breaking it again alerts again.

A file broken elsewhere fails as before: nothing is coordinated that pass and
the policy is left as it was. A TOML syntax error anywhere, the table
included, breaks the whole file.

## Inventory

Every timer, retry and terminal transition in `internal/reconcile`,
`internal/controlrun`, `internal/control` and `internal/watch`, by class.
"Handling" is what each does today. No class acts on its mode yet: each
runs its handling below in any mode. A class that gains recovery updates its
rows.

### merge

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

### session

- **Unclaimed** (`ClaimWait` 5m): one notice, nothing stopped.
- **Waiting for input** (`StallWait` 10m): one notice per wait, naming a
  denied permission, a sign-in or a dialog; never at a hard stop or on the
  merge queue.
- **Hung** (`QuietWait` 1h without activity): one notice per stretch; nothing
  stopped.
- **Message wake failed:** retried next pass.

### death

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

### dispatch

- **Refused for setup:** ended; the pair avoided for `RefusedHold` (10m);
  one notice per pair and reason.
- **Refused otherwise:** relaunched every pass; a notice after 30m; a
  question (`RefusedAskAfter` 10m): wait or stop.
- **Uncertain launch:** stays reserved and is replayed with the same
  credential; one notice per distinct error; no deadline.
- **Nowhere to place, unlaunchable or signed-out harness, key not ready:**
  waits, with one notice per reason.
- **Moved task:** the next dispatch waits for the old window's release.

### limit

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

### host

- **Unreachable with tasks** (`UnreachableAsk` 15m): a question, wait, move
  or stop; resolved when the host answers.
- **tmux server lost:** attempts marked lost; one notice.
- **Readiness failed or unknown, tmux directory gone, paused:** placement
  skips the host; one note per reason. Readiness is reprobed every
  `ReadyEvery` (5m).
- **Moved off an unread host:** the resume waits; one notice.
- **`hosts.toml` unreadable:** one notice; nothing coordinated.

### cleanup

- **Done without merge:** released after `StallWait` idle.
- **Merged:** released after `CleanupWait` (15m) idle, at once when cleaned
  or the window is gone; a notice at `CleanupCap` (30m) busy.
- **Stopped or moved window:** release retried every pass; unpushed work
  noticed.
- **Kept delivery runs and branches:** retried every pass, one notice per
  reason; a gone host gives up with a notice.

### server

- **Outage** (a pass more than `OutageGap` 5m after the last): wait clocks
  restart; idle sessions woken once to retry.
- **Watcher:** one alert after `Strikes` (2) failed probes, one when it
  answers again; a failed send retried each minute.
- **CLI uncertain delivery:** retried once with the same request key.

### Deterministic safeguards

These stay deterministic in every mode: the 30s pass and 2m merge-check
cadences; the session view's observations, reread after 45s and unknown
after 2m; one merge host call per repo per pass; bounded steps per pass;
pinned-head, landed-commit and final-turn checks; an unreadable host never
read as a dead session; request-key receipts and notice keys; store, HTTP
and probe timeouts; and the reserve checks on version, hold, question, stop
and pause.
