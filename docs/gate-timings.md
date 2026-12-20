# Gate timings

> **Owns:** what each local `./dev test` run records about its timings and the host's load, where it is kept, how runs are judged quiet or contended, the unit CPU budget and the drift rule. **Not here:** what each lane enforces (`quality-gates.md`), what is recorded about engine's own sessions (`telemetry.md`).

## What a run records

Every `./dev test` run outside CI (`CI` unset) is recorded: the run, each
lane (wall and CPU time), each Go package and test, and a load sample every
few seconds. A `./dev test for --diff` run narrowed to some packages records
them too. CI records no history, as its runners vary too much to compare;
its unit lane's package and test rows still reach the `test-ai-results-unit`
artifact.

- **Per-test times** come from the `unit` lane: `dev check unit` runs
  `go test -json`, prints the usual result lines plus failed tests' output,
  and leaves package and test rows in the results directory for the run.
  A test that did not fail and took under the JSON's 10 ms resolution gets
  no row. The `race` lane is timed as a whole only, so its slower times
  never mix with the `unit` lane's.
- **Load samples** read the 1-minute load average. The first, taken before
  any lane starts, is the baseline: load from everything but this run. A
  sample above the process-snapshot threshold also names the busiest
  processes.
- **Other gate runs** on the host are counted from markers in the history's
  `active/` directory, one per run in progress. Each sample refreshes its
  run's marker, recreating it if another run removed it; one left by a
killed gate goes stale within minutes.

Lane wall time far above its CPU time means the lane waited rather than
worked. Recording never fails the gate: a problem prints one warning, and
probe commands are killed after a few seconds.

## Where it is kept

| Path | Holds |
| --- | --- |
| `~/.local/share/engine/gate-timings/<yyyy-mm>/<run id>.jsonl` (`$XDG_DATA_HOME` if set) | each run on this host, one file per run |
| `.test-ai-results/timings.jsonl` | the last run's rows |

One JSON object per line, with a `kind` (`run`, `lane`, `package`, `test`,
`sample`) and the run's id; `Row` in `devtools/internal/timings/timings.go`
holds the fields. History is per host and never leaves it. A full gate adds
about half a megabyte; reports read only the newest few hundred runs, and
nothing prunes the rest: delete old month directories by hand. A torn line is skipped with a warning. `jq` or DuckDB
(`read_json('…/*/*.jsonl')`) read it directly; `./dev timings` answers the
usual questions (`./dev timings` with no report lists them).

## Quiet and contended runs

The analysis applies its rules when it reads, so a changed threshold
re-applies to all history. `Default` in
`devtools/internal/timings/analysis.go` holds the numbers. A run is
**contended**, and every measurement in it is left out of baselines, when:

- another gate run was in progress on the host at any sample, or samples
  are far apart (the host slept or starved);
- the baseline sample's load per CPU was already high, unless a run at
  least as loaded, quiet or raised only by its own load (below), ended within
  the load average's lag before it;
- its peak load per CPU passed an absolute ceiling, or a multiple of the
  usual peak of the host's passing runs with the same lanes and packages,
  quiet or raised only by their own load: contended only by that multiple,
  and long enough to lift the 1-minute average. A lasting rise in the
  suite's own load reads as contended until it is most of them.

A measurement's **baseline** is its median over the last quiet, passing runs
with the same lanes and packages; a failed run is another workload. Too few of those gives
no verdict. Re-gating a branch adds its runs to the baseline, so judge drift
on the first green gate of a change. A **straggler** is
far slower than its baseline; one in a quiet run is a real regression.

## Unit CPU budget

The unit lane reports user plus system CPU time for `go test` and the
children it waited for. A full run fails above the `-cpu-budget` duration
in `scripts/lanes.tsv`. The limit is 1.5 times the largest median across
the Mac, devbox and CI, using at least five quiet, passing full unit runs
in each environment.

## Drift

After a green `./dev test`, run `./dev timings drift`. It compares this
checkout's last run (the id in `.test-ai-results/timings.jsonl`), not other
sessions' later runs, with its baseline. It exits 1 when the run, a lane or
a package above the floor moved 20% or more, either way, and beyond its
usual spread (a multiple of the baseline runs' median absolute deviation,
which one outlier cannot widen), so a noisy measurement must move further. One test's
time is too noisy to judge alone: tests that moved are listed as hints.

Find the cause of each flag (the change, a new test, a dependency, a cold
build cache, another branch's runs in the baseline, the host) and state it in the PR body. Faster counts too: a
package that got much faster may have stopped testing something. A failed
or contended last run says nothing: rerun on a quiet host.
