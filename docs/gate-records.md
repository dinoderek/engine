# Gate records

> **Owns:** the gate record format, a target repo's `engine.toml`, the levels a repo can adopt, `engine gate check`, and how the server takes, stores and serves gate runs. **Not here:** what a repo's gates must be (`project-context.md`), this repo's own lanes (`quality-gates.md`).

A **gate record** is one gate run in engine's own format; only engine writes
one. A **report** is a file a repo's test tool writes in its own format. The
record's types, encoding and validation are `internal/gate`; reading
`engine.toml` and reports, and building a record, are `internal/gatewrite`.

## The record

JSON lines, format version 1. The first row is the run; then a row per lane,
package, test and coverage measurement:

```
{"kind":"run","format":1,"run":"…","repo":"o/r","host":"mac","os":"darwin","cpus":12,"commit":"…","branch":"feat/x","dirty":false,"lanes":"format,lint,unit","started":"2026-12-19T20:15:00Z","seconds":84.2,"result":"pass","load1":3.1,"top":[],"rules":{},"unread":[{"lane":"lint","path":"lint.json","reason":"no such file or directory"}],"writer":"…"}
{"kind":"lane","name":"unit","seconds":80.1,"result":"pass","level":"coverage"}
{"kind":"package","lane":"unit","name":"internal/cli","seconds":41.0,"result":"pass"}
{"kind":"test","lane":"unit","name":"internal/cli TestRun/sub","seconds":1.9,"result":"pass"}
{"kind":"coverage","lane":"unit","scope":"package","name":"internal/cli","unit":"statements","covered":812,"total":960}
```

- Results are `pass`, `fail` or `skip`; `scope` is `total` (no name),
  `package` or `file`; `unit` is `statements`, `lines` or `branches`.
- The run row requires `run`, `repo`, `host`, `writer`, `started` and
  `result`; `commit`, `branch` and `os` may be empty when unknown.
- `lanes` is the run's lane names, sorted and comma-joined; its `seconds` is
  its longest lane, as lanes run in parallel from the start.
  A lane the summary lists twice keeps its last line.
- `unread` names each declared report the record could not use, and why: no
  file, unreadable, malformed, or an empty report.
- Decoding refuses an unknown format number, a field a row does not have, and
  every invalid value, naming the line and field. A package, test or coverage
  row must name a lane row, and a lane's `level` must match its rows.

## engine.toml

At a target repo's root, the only file that configures gate records:

```toml
[[gate.report]]          # one per lane and kind
lane = "unit"
kind = "tests"           # tests: go-test-json or junit-xml; coverage: go-cover or lcov
format = "go-test-json"
path = ".test-ai-results/go-test.jsonl"

[gate.rules]             # optional; unset rules take engine's defaults
drift_percent = 20
history_runs = 20
load_per_cpu_ceiling = 1.5
peak_multiple = 2
lanes = ["unit"]
```

A path is relative to the repo root and stays inside it, symlinks included.
One `*` in its file name reads every matching file as one report. The rules
are copied into the run row.

| Format | Written by | Gives |
| --- | --- | --- |
| `go-test-json` | `go test -json` | a package row per package; a test row per test or subtest, named `<package> <Test/sub>`. A passing test with no elapsed time gets no row |
| `junit-xml` | Jest, Vitest, pytest, Gradle and kin | a package row per `testsuite`, named as written; a test row per `testcase`, named `<suite> <case>`. A `failure` or `error` child fails a case, `skipped` skips it. Nested suites count in their parent |
| `go-cover` | `-coverprofile` | total, package and file rows in statements. A block repeated once per test binary counts once, covered when any copy ran |
| `lcov` | lcov tracefiles | total, directory (as package) and file rows in lines from `LF` and `LH`, and in branches where `BRF` and `BRH` are present |

A package or test seen twice is one row, its seconds added and its result
the worst. A source file in several lcov records counts each listed line
and branch once. Go import paths and file names lose the module path
`go.mod` declares; an lcov source path under the repo root becomes relative
to it. A malformed report gives no rows, and the run row says where.

## Levels

A repo reaches one level per lane:

| Level | The repo provides | The lane row carries |
| --- | --- | --- |
| `lane` | `.test-ai-results/summary.md` only | result and seconds |
| `tests` | a `tests` report for the lane | package and test rows |
| `coverage` | a `coverage` report too | coverage rows |

A lane whose report is missing or unreadable stays at `lane`, and the run row
says why.

## engine gate check

Run in a worktree after a gate run: it validates `engine.toml` and reads each
declared report of the last run, recording nothing. It prints a line per
report and exits 0, or names each problem on stderr and exits 1. Every
problem counts, an unknown rule included. A report whose lane did not run is
not read. With no `engine.toml`, it says so and exits 0.

## How a run reaches the server

The server stores a run under its repository and run ID, with how it
arrived:

- **`submitted`**, by the `gate-submit` op. The operator may submit for any
  registered repository; an execution only for its own task's, and the
  stored run takes its task and attempt from that credential, never from the
  request. An invalid record is a 400 naming its line and field, an unknown
  repository a 404, a record over `gate.MaxSize` (8 MiB) a 413, and another
  repository a 403. None stores anything. A run row, lane rows and total
  coverage rows over 64 KiB together are invalid too, so one run always fits
  a read. The reply is the stored run, whose run ID is the run's reference.
- **`archived`**, from a `gate-runs/<run id>.jsonl` file in a run's archive
  upload, with that attempt's task and attempt. It must hold that run, of
  the task's repository. Files are read in descending name order, newest
  first when a run ID starts with its UTC start, until they pass 64 MiB.
- **`summary`**, built from an attempt's run summary when no record has
  the same start: none the attempt brought or its upload holds, and none of
  the repository's from the attempt's host. Each lane is at level `lane`, on
  the attempt's host and branch. Its ID derives from the attempt and start,
  so posting the summary again stores nothing, and a record of that attempt
  and start replaces it.

A stored run never changes: the same run again, by any route, is ignored,
unless the stored one was built from a summary. A file or summary the server
cannot use is logged and skipped; the archive upload goes on.

## Storage

`internal/control` keeps a row a run in `gate_runs` and a row a lane,
package, test or coverage measurement in `gate_rows`, in the record's order;
both tables are created on open. Test rows and file coverage rows are
deleted 90 days after their run was stored; every other row is kept.

## engine gate runs

`engine gate runs <repo> [--json] [--limit <n>]` is the operator's read
(the `gate-runs` op) of a repository, named by ID or slug: its newest runs
first, 300 unless `--limit` says (at most 500), each with its lane rows and
total coverage. A reply holds at most 1 MiB of runs; the command says when
older ones were left out. Without `--json` it prints a line a run: start, run, host,
result, seconds, arrival, each lane's level, result and seconds, and each
total coverage. The dashboard forwards neither op.
