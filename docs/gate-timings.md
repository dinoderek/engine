# Gate timings

> **Owns:** how this repo's `./dev test` records its gate runs through engine, the unit lane's reports, explaining drift in a PR, and the unit CPU warning. **Not here:** the record, `engine.toml`'s rules and how the server judges load and drift (`gate-records.md`), what each lane enforces (`quality-gates.md`).

## What a run records

Off CI (`CI` unset), every `./dev test` run that writes its
`.test-ai-results/summary.md` ends with one `engine gate record`, run from
the repo root with the session's environment, whichever lanes it selected
and whether or not they passed. `devtools/internal/dev/record.go` holds the
hook.

- **Best effort.** With no `engine` on `PATH` nothing is recorded. Engine's
  output reaches the terminal; its exit status, an unreachable server or a
  failure to start it never change the gate's result. Engine keeps a record
  it could not send and sends it with a later one.
- **No summary, no record.** Help, the lane listing, a selection error, a run
  with no lane, or one that cannot clear the last results or write its
  summary records nothing, so the last run is never sent as this one.
- **CI records nothing:** its runners vary too much to compare. Its
  `test-ai-results-*` artifacts keep the reports.
- **While it runs,** the host sees its lanes (`test-stages.md`), which adds
  nothing to the record.
- **Engine does the rest:** identity, load samples (the coordinator's
  background samples, while it coordinates), overlaps, baselines and drift.
  `devtools/` imports nothing of engine's and never builds it.

## The unit lane's reports

The root `engine.toml` declares two reports for the `unit` lane, with
engine's default rules; the lane's flags in `scripts/lanes.tsv` name the
same paths.

| Report | Holds |
| --- | --- |
| `.test-ai-results/go-test.jsonl` | the `pass`, `fail` and `skip` events of every package, test and subtest, each line as `go test -json` wrote it |
| `.test-ai-results/coverage.out` | the cover profile |

Both come from the lane's one `go test` run, which also gives the lane's
output: each package's result line and every failed test's output. A build
error, or any line that is not JSON, stays in that output and never reaches
the report. The lane removes both reports before `go test` runs, so a run
that writes neither leaves none from an earlier run; failing to write
`go-test.jsonl` prints a line and never fails the lane. The `race` lane
writes no report, so its slower times never mix with the `unit` lane's.

A narrowed `./dev test for --diff` run has its own baseline, as its
packages differ from a full run's. `engine gate runs <repo>` lists the
recorded runs; `engine gate check` validates the reports of the last run.

## Drift in a PR

Take the `gate run` line of the final head's green gate. For each drift
flag, state its cause in the PR body: the change, a new or removed test, a
dependency, a cold build cache, the branch's own earlier runs in the
baseline, or the host. Peak load and `beside <n> other gate run(s)` are
context for that cause, never a verdict. Faster counts too: a package that
got much faster may have stopped testing something.

Say so plainly when there is nothing to explain:

- **No drift:** five or more baseline runs, and no flag.
- **Baseline building:** fewer than five baseline runs; give the count.
- **Unavailable:** no line, as when engine is missing or the server was
  unreachable; say why.

None of these calls for another run. A failed run has no drift.

## Unit CPU time

The unit lane reports user plus system CPU time for `go test` and the
children it waited for. A full run above the `-cpu-warn` duration in
`scripts/lanes.tsv` prints a warning and still passes: other work on a host
can double the time, so it is a sign, never a verdict. The threshold is
about twice what a full run uses on CI. If CI itself warns, look for a test
that burns CPU before raising it. Drift never changes it, and it never waits
for a record.
