# Recovery policy

> **Owns:** the `[recovery]` table of `hosts.toml` and its reload; the incident lifecycle; the recovery loop; the merge class; recovery's restart, move and hold; and `engine recovery status`. **Not here:** the decision points by class and their legacy handling (`recovery-inventory.md`), how the operator recovers by hand (`recovery.md`), a diagnosis's evidence and decisions (`recovery-diagnosis.md`), the rest of `hosts.toml` (`hosts-and-sessions.md`), what each signal means (`session-signals.md`), the records' API and storage rules (`control-server.md`).

## Policy

`internal/recovery` holds the vocabulary and the pure logic.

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

**Modes**, narrowest first: `legacy` keeps the deterministic rules of `recovery-inventory.md`, with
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

`wait` does nothing until its next check; `probe` reruns a named read-only
probe; `rework` returns a merge request for corrective work; `restart` is in
place, `move` relocates; `hold` and `unpause` set and lift only
recovery-owned holds and pauses; `reassign` gives a dispatch another host or
harness; `reconcile` ends a proven-absent launch; `preserve` keeps the
worktree and escalates.

**Narrowing.** The global mode is a ceiling: a class mode only narrows it,
and one above it has no effect. A class's actions are those it supports,
intersected with the global `actions` and the class `actions` when either is
set, plus `escalate`. An empty list permits no intervention. The global list
may name any action; a class list only its class's, each once.

**Revision.** A short hash of the effective values: files with the same
effect share one.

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

A file broken elsewhere coordinates nothing that pass and keeps the
policy. A TOML syntax error anywhere breaks the whole file.

## Incidents

The coordinator records incidents in process, through the `incident-*`
operations (`internal/control/incident_ops.go`), which no credential reaches
over the API. Each write takes a request key: a retry replays its answer.

One incident is open per class, cause, target item or else host (a
target's host is its attempt's), and execution generation (an attempt, a
run, a host's tmux start). Opening it again joins
it: the observation counts, the summary is replaced, the newest twenty
references kept. A host incident, with no target, is a fleet incident; an
incident with a target can name an open one as its parent, one level deep.
Evidence is a summary of at most 2000 bytes plus references, redacted by
the caller: no raw logs, transcripts or secrets.

1. **Round.** Its start is recorded before its diagnostician is dispatched,
   with its key, harness, policy revision and prompt version; its end with
   the outcome, duration, cost when known, and next check. One round runs
   at a time, fifty at most.
2. **Action.** Recorded before it is applied, with its key, target, reason,
   evidence references, success signal, next check and mode. In `advise`
   mode it is a proposal. Otherwise it is an intent, which counts as an
   intervention, so `wait`, `probe` and `escalate` are recorded as a
   round's outcome instead. An intent holds its target until it settles: an
   incident holds one at a time, fifty actions at most, and another is
   refused on the same target, on an item's host, or on a host with one on
   an item there.
3. **Apply check.** Just before applying, the target must be as the intent
   saw it, or the action is superseded and the check refused
   (`intervention-superseded`): the item's version, attempt and run; no
   operator update on it since, pane input and answers to its session's
   plan questions included; no stop of its plan; and, for its host (the
   incident's host, the attempt's, or the target host), no pause, resume or
   move off it, and no operator answer to a fleet question about it.
4. **Verify.** An applied action is verified or failed, with what was found.
5. **Escalate** once; **close** on recovery or supersession, superseding an
   action in flight. A closed incident is kept, never joined.

The state is derived: `closed`, `acting` (an intent), `verifying` (applied),
`diagnosing` (a round running), `escalated`, else `open`.

**Budgets.** Rounds, interventions and each action's count are kept per
class and target item (else host), across its incidents and attempts, so a
crash loop cannot reset them. A round start or an action may carry a limit,
refused once spent. Only `incident-progress`, recorded when a success
signal is met, resets them.

## Loop

The coordinator runs it after every plan's actions, for each class
registered on it (`internal/controlrun/recovery.go`); with none, the legacy
handling of `recovery-inventory.md` runs unchanged. A class's trigger observes, rechecks and verifies
purely on a View, changing an observation's summary or references only with
its evidence; the class applies and probes. A diagnosis is in no View, so it
is never itself an incident.

- **One handler.** An observed incident of a class not `legacy`, until it
  escalates, drops the legacy action its trigger names, never an immediate
  safety notice. A class turned
  `legacy` closes its incidents.
- **Rounds** start on a new incident, new evidence, the next check, or a
  failed or superseded action, but on new evidence alone once the incident
  only waits for the legacy handling it released, never while the target waits on the
  operator or was stopped, outside worker slots, on an unpaused host
  whose harness is signed in, launchable and has quota. With `max_concurrent`
  calls still running, even of closed incidents, or no such host, the round
  is unavailable. A later pass collects the reply, or gives up a minute
  after `diagnosis_seconds`.
- **Decisions.** `wait` and `probe` set the next check; `advise`
  recommends. `auto` rechecks the policy, coordination, attempt and run,
  operator stops, questions and hard stops, the host's read and the class's
  checks, then records the intent, passes the apply check and applies under
  the action's key. A failed recheck supersedes the round until the
  decision's next check.
- **Verify** each pass: met, the budget resets and the incident closes;
  unmet at the next check, the action fails.
- **Escalate** once on a spent budget, an invalid or escalating answer, or
  no diagnosis: no host, a failure, a timeout or a restart. The legacy
  handling resumes; recovery only observes. A spent budget tells the
  operator once until progress resets it, however many incidents its
  subject opens, and a new one's legacy handling keeps acting.
- **Restart.** An intent is rechecked and applied, or its incident closes
  superseded. An applied action not carried out here is verified; unmet,
  it is rechecked and applied again under its key, which replays, or, on a
  mismatch, left to verification.
- **Close** when no longer observed, unless its host went unread, or its
  plan stops.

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
- After a death, the death class's resume, restart and move instead
  release the item's waiting dispatch (`recovery-inventory.md`, "death").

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

## Status

Operator-only `engine recovery status [--json]` shows the policy the running
coordinator holds, not a parse of the caller's file: its revision, modes,
actions and bounds, and whether it is the last good one after an error, or
legacy as no read was valid or none ran. Then the open incidents
and the ten most recently closed, with rounds, actions, outcomes and the
budgets they count against. One read answers it; no host is contacted.
