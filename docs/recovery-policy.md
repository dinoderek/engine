# Recovery policy

> **Owns:** the recovery incident lifecycle: incidents, diagnosis rounds, actions, budgets and their guarantees. **Not here:** the records' API and storage rules (`control-server.md`), the deterministic recovery rules (`recovery.md`, `session-signals.md`, `coordinator.md`).

## Incidents

The coordinator records each recovery incident in the control server, in
process, through the `incident-*` operations (`internal/control/incident_ops.go`).
No credential reaches them over the API, the operator's included. Each write
takes a request key: a retried delivery replays its first answer.

An incident is open per class, cause, target item or host, and execution
generation (an attempt, a run, a host's tmux start). Opening it again joins
it: the observation counts, the summary is replaced and its references kept,
the newest twenty. A host incident, with no target, is a fleet incident; an
incident with a target can name an open one as its parent, one level deep.

Evidence is a summary of at most 2000 bytes and references to where the rest
lives. The caller redacts it: no raw logs, transcripts or secrets.

## Lifecycle

1. **Round.** Its start is recorded before its diagnostician is dispatched,
   with its key, harness and policy revision; its end with the outcome, the
   duration and the cost when known. One round runs at a time.
2. **Action.** Recorded before it is applied, with its key, target, reason,
   evidence references, success signal, next check and mode. In `advise`
   mode it is only a proposal. Otherwise it is an intent, which holds its
   target: a second intervention on the target, from any incident, is
   refused until it settles.
3. **Apply check.** Just before applying, the intent's target must be as it
   saw it: the item's version, attempt and run, no operator update on it
   (pane input and answers to its session's plan questions included), and no new pause of its host: the incident's, the
   item's attempt's, or the target host. Otherwise the action is
   superseded and the check refused (`intervention-superseded`), so an
   operator's write always wins.
4. **Verify.** An applied action is verified or failed, with what the check
   found.
5. **Escalate** once; **close** on recovery or supersession, which
   supersedes an action in flight. A closed incident is kept, never joined.

The state is derived: `closed`, `acting` (an intent), `verifying` (applied),
`diagnosing` (a round running), `escalated`, else `open`.

## Budgets

Rounds, interventions and each action's count are kept per class and target
item (or host), across that target's incidents and attempts, so a crash loop
cannot reset them. A round start or an action can carry a limit, refused once
spent. Only `incident-progress`, recorded when a success signal is met,
resets them.
