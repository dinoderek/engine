# Review records

> **Owns:** the server's review rounds, findings, dispositions, attestations and delivery audits: their keys, idempotency, the findings block contract, `engine review submit|dispose|list`. **Not here:** review metrics and exports (`review-metrics.md`), how a builder runs a review (the `build` skill), the server's API and storage in general (`control-server.md`).

Every review round of a task is a server record. Nothing blocks a merge or
integration request on them.

## Rounds

`engine review submit <task> --round <n> --reason <reason> --base <sha>
--head <sha> --harness <name> --model <id> [--effort <level>] --started
<time> --report-file <path|->` stores one round. Only the task's current
execution submits, with its own credential and attempt (`ENGINE_ATTEMPT_ID`);
a reviewer subagent runs in that session and shares both. The reason is one
of `initial`, `after-changes`, `conflict-resolution`, `gate-fix` or `ci-fix`.

The server records the round's repository, plan, task and attempt, and its
finish time as its own clock at the first submission. A start more than five
minutes ahead of that clock is refused. The report is stored whole, up to
64 KiB. Its first non-blank line is the verdict, exactly `Verdict:
APPROVED` or `Verdict: CHANGES_REQUESTED`; without one the submit is
refused.

**Key.** A round is keyed by task, attempt, round number and head. Submitting
a stored key again returns the stored round unchanged, at any age: the key
is the round's identity, not the request key, whose receipt expires
(`control-server.md`, "API and storage"). Another head, round or attempt is
another round. Round IDs are `v<n>`.

## The findings block

The report ends with one fenced block whose info string is `engine-findings`:
a JSON array with one object per finding.

| Field | Holds |
| --- | --- |
| `classification` | `must-fix` or `optional`; required |
| `file`, `line` | the file and, optionally, a line in it (from 1) |
| `location` | where, when no file says it: `PR body`, a function |
| `explanation` | what is wrong and why it matters; required |
| `fix` | the recommended fix; required |

A finding names a file, a location or both. Unknown fields are refused, and
`[]` is a round with no findings. Each finding's ID is its round's ID, a dot,
and its place in the block from 1, such as `v812.2`.

**Unparsed.** A missing, repeated, unclosed or invalid block still stores the
round, its report and verdict, with `findings_state` `unparsed` and
`findings_problem` saying what was wrong; the CLI exits 1 saying so. Submitting
the same key again with a valid block, and the same verdict, adds the
findings and changes nothing else. A parsed round never changes.

## Dispositions and attestation

`engine review dispose <round> --file <path|->` stores the builder's record of
a round, which only the task's current execution writes, once its findings
are parsed:

```json
{"findings": [{"finding": "v812.1", "disposition": "declined", "reason": "…", "earlier": "v790.3"}],
 "attestation": {"commits": [{"sha": "…", "covers": "optional-finding", "finding": "v812.2"},
  {"sha": "…", "covers": "refresh"}, {"sha": "…", "covers": "round", "round": 3}]}}
```

- **Findings.** Every finding of the round, once: `implemented`, `deferred`,
  `declined` or `disputed`, with a reason for all but `implemented`.
  `earlier` names the finding of an earlier round of the task that raised
  it first.
- **Attestation.** Only an approved round has one: each commit after its
  reviewed head, and what it is. `optional-finding` names one of that
  round's optional findings, `refresh` is a clean merge of the default
  branch, and `round` names the later round of the task that reviewed it.
- **Idempotency.** The same disposition again changes nothing. One that
  repeats every finding's disposition and every attested commit as stored,
  and attests more commits, appends them: a refresh after the disposition is
  attested this way. Anything else is refused with the stored one shown. The
  server records the execution and time of the first disposition.

## Reading

`engine review list <task>` prints the task's rounds in submission order,
each with its verdict, reviewer, reason, times, findings, their
dispositions, its attestation and `next`: the round that followed and its
reason; then the task's delivery audits. A task without records prints
that it has none; `--json` prints the records. The read is scoped like the
task's other reads.

## Storage

The `reviews` and `findings` tables join version 7 by its additive path
(`control-server.md`, "API and storage"), so a database from before them
gains them on open with every record unchanged. Retention never sweeps them.

## Delivery audit

Each merge, integration and final delivery saves one audit per request.
`Tx.ReviewAuditsOf` reads its validated head, delivered source head, landed
commit and outcome. Git lists commits beyond the last whole-head approval,
excluding inherited target history. Squashes use the PR's original commits.
The delivery-time attestation covers optional fixes, refreshes and commits
with later scoped approvals. Uncovered commits, absent reviews and absent
approval each flag the audit. The coordinator records the result on the
timeline and retries failures with backoff in a separate worker.
