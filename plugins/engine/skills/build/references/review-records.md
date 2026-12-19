# Review records

Use this workflow for Engine server sessions. An interactive build follows
the regular review and report steps.

## Executor handoff

Read `engine review list <task>` to recover existing rounds on resume and
allocate the next round number. Number new reviews from 1 across the task.
Give each reviewer the task and attempt from the kickoff, round number,
reason, full base and head SHAs for the diff, scope, reviewer harness, model
and effort, and a UTC RFC3339 start time from just before launch. For a scoped
round, give the SHAs that bound the fix. Use `initial` for the first review,
`after-changes` for a fresh review after revisions, and `conflict-resolution`,
`gate-fix` or `ci-fix` for the corresponding scoped reviews.

Use the kickoff's reviewer harness and the model and effort it names. The
reviewer harness defaults to the executor's harness when omitted. Record
the harness, model and effort actually used if the launcher inherits them.
Give the reviewer the server session context through the harness's normal
environment inheritance. The session credential and `ENGINE_ATTEMPT_ID`
authorize the write.

## Reviewer submission

Keep the `Verdict:` first line and free-text findings from the review
instructions. End that same report with exactly one fenced `engine-findings`
block, a JSON array with one object per free-text finding, in report order.
Each object has `classification` (`must-fix` or `optional`), `explanation`
and `fix`. Give `file` and, if known, a positive integer `line` within it.
Use `location` where the finding concerns something without a file, such
as the PR body. Use `[]` for a round with no findings.

For example, a report with one optional finding ends this way.

```engine-findings
[
  {"classification":"optional","file":"internal/queue/queue.go","line":42,"explanation":"This comment omits the retry condition, which makes the exit hard to follow.","fix":"Name the retry condition in the comment."}
]
```

Save the complete report, including the block, to a temporary file. Before
returning the report to the executor, run this command with the handoff's
metadata and the actual reviewer identity. Omit `--effort` if unset.

```text
engine review submit <task> --attempt <attempt> --round <n> --reason <reason> --base <sha> --head <sha> --harness <harness> --model <model> --effort <level> --started <RFC3339> --report-file <path> --request-key <key>
```

Use the same request key for an uncertain reply. If the CLI flags a
malformed report or returns a round with `findings_state` `unparsed`, fix
the report and submit again with the same task, attempt, round, head and
verdict, using a fresh request key for the corrected payload. Return the
complete report ending with the block. Share the submission result with the
executor separately from the report. The executor can also read the round
and finding IDs with `engine review list <task>`.

## Executor dispositions and attestation

Post each verdict with `engine tell` as usual. After deciding and completing
the disposition of each finding, run `engine review dispose <round-id>
--file <path> --request-key <key>` with a JSON object. Use the server's
finding IDs, one entry per finding, or `"findings": []` for a round with
none. Choose `implemented`, `deferred`, `declined` or `disputed`. Include a
reason for each choice other than `implemented`. If a finding recurs,
set `earlier` to the ID of the first finding that raised it. Follow the
usual review and escalation steps when deciding dispositions.

For a changes-requested round, omit `attestation`. For an approved round,
include `"attestation":{"commits":[]}` when the head is unchanged. Before
each merge or integration request, attest each later commit covered by the
approval, through the validated head. Use full SHAs and one entry per
commit, for example:

```json
{"findings":[{"finding":"v812.1","disposition":"implemented"}],
 "attestation":{"commits":[
  {"sha":"<optional-fix-sha>","covers":"optional-finding","finding":"v812.1"},
  {"sha":"<refresh-sha>","covers":"refresh"},
  {"sha":"<scoped-fix-sha>","covers":"round","round":3}
 ]}}
```

Use `optional-finding` for a commit implementing that finding, `refresh`
for a clean refresh that retains review (including a revalidated plan
candidate), and `round` for a commit covered by a later review of a scoped
fix. Submit dispositions for the scoped round as well. For an existing
disposition, repeat the stored findings and commit entries and append any
new attestations with a fresh request key. Reuse the key for an uncertain
reply. Keep the usual record of the final validated head in the task thread
and delivery evidence. Record submission failures there too. Review-record
writes provide audit evidence and leave the repository's existing approval,
gates and request rules in force.
