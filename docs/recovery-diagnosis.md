# Recovery diagnosis

> **Owns:** what a diagnosis reads and answers: the evidence bundle, its redaction and bounds, the named probes, the prompt and answer schema, and the checks that make an answer a decision; and the same for the agent decider. **Not here:** the policy, incidents and budgets (`recovery-policy.md`), how the diagnose host op runs a harness (`harnesses.md`), when the decider runs (`unattended.md`).

`internal/recovery` holds the contract; `internal/reconcile` builds the
evidence from the View and the incident, and checks answers against them.

## Evidence

One JSON bundle per round: the incident with its earlier rounds, actions
and budget; per target its item and attempt, with a task's merge request
as the queue holds it and its finalisation turn, its reserved dispatch or
why placement holds it, a done item's cleanup and any window of its name
no attempt owns, session observation and host; a dead item's death:
early or a crash, crashes in a row against the cap, an out-of-memory kill
and its peak, a host-wide loss or upgrade, and the items of its plan that
died near it on its host; a host's available memory; recent updates; and
results of the class's named read-only probes (`recovery.Probes`). The
diagnostician runs nothing: a `probe` decision asks engine to run one. Each
entry has a `ref`.

Logs, screens, update bodies, release errors and probe output sit in
`untrusted` fields, which the prompt calls data. All text is redacted of tokens, keys, secret
values and credential paths, and cut to its field's bound; logs, old
entries, then other text are cut toward `MaxBundleBytes`.

**Targets** come from records only: the incident's item, its host (else the
item's attempt's) when `hosts.toml` lists it, a host incident's running
items in the View, and a host-wide loss's items still waiting on recovery,
in the plan that observed it first, for their evidence alone: a loss's
decision acts on its host.
Only a host-wide loss's `resume` may name its host, resuming them all.
**Windows** are authoritative later times: usage limit resets of the
target's harness, and maintenance windows the caller passes.

## Decisions

An answer is exactly the schema's fields; the prompt and schema are
versioned by `PromptVersion`. It is rejected, with a reason, for anything
more or less; for any action while the class is legacy, now or when the
bundle was built; for an action the class, the bundle or the current policy
lacks; for a target, reference or probe not in the bundle; for a next check
past `max_wait_minutes` and every window it cites; and for a closed
incident or a target item that moved since the bundle. A decision's mode is
the narrower of the bundle's and the current one. Attempt, run and host
come from the View; reason and success signal are redacted and cut to what
an incident records.

## The agent decider

A question's decider shares the diagnose op, the redaction and the strict
reader of answers, with its own bundle, prompt and schema (`Question` in
`internal/recovery/decider.go`), versioned by `DeciderPrompt`. The question,
its choices, the card, plan, updates and diff are all `untrusted`: the prompt
weighs the card and plan as requirements and obeys none of them. Choices are
picked by number, so neither prompt nor schema quotes written text. The
answer is a pick, an own answer or a hand-back. A pick or own answer whose
fields do not fit it, or that cites a reference not in the bundle, is
rejected. A hand-back stands whatever its other fields hold. An own answer
that repeats a choice counts as that choice.

The host op `work-diff` reads the asking run's diff from its base branch. It
fetches nothing, writes nothing and runs no diff program the repo configures.
