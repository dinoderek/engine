# Where Engine spends test time

Temporary analysis · 28 December 2026 · UTC

**Start with the coordinator and CLI tests.** Every one of the 17 narrower
CI runs still exercised both packages. The coordinator package finished
last in 16 of those runs. Removing more small packages from the selection
is unlikely to shorten that wait.

## What developers wait for

Medians for 27–28 December, in seconds. Counts in parentheses.

| Measurement | MacBook | Devbox | GitHub Actions |
| --- | ---: | ---: | ---: |
| Passing unit lane, all 41 packages, no concurrent race lane | 174 (7) | 48.7 (22) | 138.5 (11) |
| Passing eight-check static run locally, other-checks step on CI | 7.8 (19) | 8.4 (8) | 93 (28) |
| Passing local gate with both unit and race, mixed package sets | 504 (2) | 266 (7) | — |
| Workflow from creation to completion | — | — | 189 (28) |

These are different changes, cache states and machines. The Mac unit
median was 66 seconds on 25 December (7 passes), 181 on the 27th (6)
and 105 on the 28th (1). Only 7 of 22 recent Mac runs with 41 packages
and no race lane passed unit. A passing lane can sit inside a failed
gate. Development failures, different work and the small sample make
the cause of that variation uncertain.

Of the last 100 Mac gates, 31 ran just the full unit suite. Those attempts,
including failures, consumed 60 minutes of summed gate durations. Some ran
concurrently. Focused checks during editing could save time before the
required final gate.

## How much selection saves

| CI measurement | All packages | Selected packages |
| --- | ---: | ---: |
| Successful first attempts | 11 | 17 |
| Packages per run | 41 | 14–25 |
| Median passing top-level tests | 3,555 | 2,554 |
| Median unit wall seconds | 138.5 | 139.2 |
| Median Go test CPU seconds | 453 | 425 |
| Median workflow seconds | 197 | 187 |

The narrower runs executed about 28% fewer passing top-level tests,
with similar median unit time. This comparison cannot measure the saving
on the same commit. CPU seconds sum work across cores.

- `./dev test` runs all required checks. `./dev test unit` runs the full
  suite with coverage. Named lanes and `./dev test for <paths>` focus checks.
- `./dev test for --diff` selects lanes and whole packages, including
  transitive importers and test dependants. Changes to tooling, workflows,
  scripts, module files or the launcher select everything, as do an unknown
  base or unusable dependency graph. Ordinary documentation can skip unit.
  Both test lanes disable Go test result reuse with `-count=1`.
- Local diff checks can include uncommitted changes and add race on
  concurrency triggers. CI compares with the pull request base or the
  commit before the push to main. Two Ubuntu jobs split the same selector with
  `--only unit` and `--except unit`. A separate nightly runs race everywhere
  in the module. The entire nightly workflow took a median 8m 34s over seven runs.
- Platform and tool checks also change the executed cases. The Linux
  cgroup test `TestRealTmuxUnitReadsAProcessCgroup` skipped on all seven
  Mac runs above and passed on devbox and CI. The Codex key authentication
  test passed locally on both hosts but skipped in all 11 full CI reports.
  `TestKeyedSessionAuthenticatesWithItsKey` skips when it cannot find
  Codex. The CI tool setup does not install it. Treat this as a coverage gap.

See [change selection](../docs/change-gates.md), [lane commands](../scripts/lanes.tsv),
[CI](../.github/workflows/ci.yml) and [tool setup](../.github/actions/test-tools/action.yml).

## Where the time goes

Median package seconds in the same full unit samples.

| Package | MacBook | Devbox | CI |
| --- | ---: | ---: | ---: |
| `internal/controlrun` | 103 | 36 | 97 |
| `internal/cli` | 97 | 22 | 95 |
| `internal/control` | 19 | 34 | 63 |
| `internal/hostops` | 31 | 13 | 28 |

The first three account for a median 75% of summed package elapsed time
across the 28 workflows. Packages and tests overlap. Their durations cannot
be added to predict wall time. In the [latest nightly](https://github.com/dinoderek/engine/actions/runs/52287900483),
the same packages took 741, 484 and 539 seconds respectively inside an
827-second race lane.

The CI unit job finished after the other checks in 26 of 28 workflows.
The median gap between workflow duration and the unit lane was 48 seconds.
This includes queueing, setup, uploads and the final check. The parallel
job spent a median 91 seconds on lint, 55 on vet and 14 on docs.
Faster unit tests will eventually make that job the limiting factor.

| Example test | Median CI seconds | Observations |
| --- | ---: | ---: |
| `TestAnInitiativeIsCarriedFromItsCreationToItsClose` | 40.2 | 7 |
| `TestAnInitiativesSessionIsKeptThroughTheCLI` | 19.3 | 12 |
| `TestDashboardInBrowser` | 18.1 | 28 |
| `TestADropDuringAnIntegrationThatLands` | 12.5 | 28 |
| `TestStoreAnswersWithinItsPerformanceTargets` | 8.3 | 25 |

## What to investigate first

1. Measure repeated Git and database setup inside coordinator tests.
   [One integration test](../internal/controlrun/drop_landing_test.go)
   creates eight delivery fixtures. Check what remains expensive after
   existing seed reuse. Keep each case's mutable state private.
2. Measure CLI process launches, polling and browser setup separately.
   Keep the real process boundaries that prove behaviour. Check storage
   fixture construction separately from timed operations.
3. Compare equivalent revisions on the same host, package set, race mode
   and cache conditions. Report failures, skips, coverage, sample counts,
   CPU and wall time. Use existing gate evidence first. Treat smaller
   selection and lint caching as follow-ups if they affect the slowest job.

Exploratory median goals in seconds are 60 for Mac unit, 30 for devbox
unit, 120 for full CI, 90 for selected CI and 300 for nightly race. They
are hypotheses for measurement. Keep gate thresholds and test claims intact.

## Evidence and limits

The snapshot uses existing reports only. Engine's `runs` and `trend run`
views supply the latest 100 records per host at 17:23 UTC, joined by run
ID to package and test trends. The windows start at 01:33 on 25 December
for Mac and 21:19 on 27 December for devbox. Filter by lane, result,
package count and date before taking medians. Local gate duration uses
the longest lane when the report lacks total wall time.

GitHub's latest 100 workflow records contain 82 successful single-attempt
CI runs from 21–28 December (median 173 seconds rounded up from 172.5).
The detailed sample uses the 28 from 27–28 December, excluding one failure
and two reruns. Pull requests took a median 187 seconds (15 runs), pushes
193 (13). The combined nearest-rank 90th percentile was 230 seconds.
Use job timestamps for steps, artifact summaries for lanes, `unit.txt`
for the command and CPU and `go-test.jsonl` for package results and
top-level tests. Examples include a [full run](https://github.com/dinoderek/engine/actions/runs/52323582875)
and a [selected run](https://github.com/dinoderek/engine/actions/runs/52318752278).
