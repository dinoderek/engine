# Gate records

> **Owns:** the gate record format, a target repo's `engine.toml`, the levels a repo can adopt, `engine gate record` and `engine gate check`, unsent records, and how the server takes, stores, judges and serves gate runs. **Not here:** what a repo's gates must be (`project-context.md`), this repo's own lanes (`quality-gates.md`).

`internal/gatewrite` builds records; `internal/gate` defines and validates
them.

## The record

JSON lines, format version 1. The first row is the run; then a row per lane,
package, test and coverage measurement:

```
{"kind":"run","format":1,"run":"…","repo":"o/r","host":"mac","os":"darwin","cpus":12,"commit":"…","branch":"feat/x","dirty":false,"lanes":"format,lint,unit","started":"2026-12-19T20:15:00Z","seconds":84.2,"result":"pass","load1":3.1,"top":[],"rules":{},"unread":[{"lane":"lint","path":"lint.json","reason":"…"}],"writer":"…"}
{"kind":"lane","name":"unit","seconds":80.1,"result":"pass","level":"coverage"}
{"kind":"package","lane":"unit","name":"internal/cli","seconds":41.0,"result":"pass"}
{"kind":"test","lane":"unit","name":"internal/cli TestRun/sub","seconds":1.9,"result":"pass"}
{"kind":"coverage","lane":"unit","scope":"package","name":"internal/cli","unit":"statements","covered":812,"total":960}
```

- Results are `pass`, `fail` or `skip`; `scope` is `total` (no name),
  `package` or `file`; `unit` is `statements`, `lines` or `branches`.
- The run row requires `run`, `repo`, `host`, `writer`, `started` and
  `result`; `commit`, `branch` and `os` may be empty when unknown.
- `lanes` is the sorted, comma-joined lane names; `seconds` and `result` are
  the run's own ("The summary").
- `unread` names each declared report not used, and why.
- Decoding refuses an unknown format number, a field a row does not have, and
  every invalid value, naming the line and field. A package, test or coverage
  row must name a lane row, and a lane's `level` must match its rows. A run
  shorter than a lane, or passing with a failed lane, is invalid.

## The summary

A repo's gate writes `.test-ai-results/summary.md`. Engine reads only these
lines, the last two optional:

```
Run started: 2026-12-19T20:15:00Z
- PASS unit (80.1s) — .test-ai-results/unit.txt
Run elapsed: 84.2s
Run result: FAIL
```

- A lane listed twice keeps its last line.
- `Run elapsed:` is decimal seconds from the start to the gate's end, at
  the lane lines' precision. Without it, a run lasts its longest lane.
- Any failed lane or `FAIL` fails the run; `PASS` hides no failed lane.
- A summary with no start or lane, unreadable lane seconds, an optional
  line twice, another result, or an elapsed shorter than a lane or over
  `gate.MaxSeconds` is refused: nothing is recorded or built from it.

## engine.toml

The only configuration, at a target repo's root:

```toml
[[gate.report]]          # one per lane and kind
lane = "unit"
kind = "tests"           # tests: go-test-json or junit-xml; coverage: go-cover or lcov
format = "go-test-json"
path = ".test-ai-results/go-test.jsonl"

[gate.rules]             # optional; unset rules take engine's defaults
drift_percent = 20
history_runs = 20
lanes = ["unit"]
```

A path is relative to the repo root and stays inside it, symlinks included.
One `*` in its file name reads every matching file as one report. The rules
go into the run row and judge that run ("Load and drift").

| Format | Written by | Gives |
| --- | --- | --- |
| `go-test-json` | `go test -json` | a package row per package; a test row per test or subtest, named `<package> <Test/sub>`. A passing test with no elapsed time gets no row |
| `junit-xml` | Jest, Vitest, pytest, Gradle and kin | a package row per `testsuite`, named as written; a test row per `testcase`, named `<suite> <case>`. A `failure` or `error` child fails a case, `skipped` skips it. Nested suites count in their parent |
| `go-cover` | `-coverprofile` | total, package and file rows in statements. A block repeated once per test binary counts once, covered when any copy ran |
| `lcov` | lcov tracefiles | total, directory (as package) and file rows in lines from `LF` and `LH`, and in branches where `BRF` and `BRH` are present |

A package or test seen twice is one row, its seconds added and its result
the worst. Go import paths and file names lose the module path
`go.mod` declares; an lcov source path under the repo root becomes relative
to it. Negative V8 branch counts count as uncovered. A malformed report gives
no rows; the run row says where.

## Levels

A repo reaches one level per lane:

| Level | The repo provides | The lane row carries |
| --- | --- | --- |
| `lane` | `.test-ai-results/summary.md` only | result and seconds |
| `tests` | a `tests` report for the lane | package and test rows |
| `coverage` | a `coverage` report too | coverage rows |

## engine gate check

Validates `engine.toml` and prints the reports of lanes run, recording
nothing. Exits 0, also without configuration, or 1 with problems, unknown
rules included, on stderr.
`load_per_cpu_ceiling` and `peak_multiple` are accepted but ignored.

## After the gate

Once both hosts' `engine gate` usage shows `record --capture`, opt in with
this exact AGENTS.md line:

```
Engine capture: after gate
```

Replace inline recording with the build skill's `capture.sh`. By hand,
run `sh <skill-dir>/capture.sh --full ./dev test`; for its live stage load `test-stages.md`. It scopes `ENGINE_GATE_CAPTURE` to a fresh
non-secret ID (`[A-Za-z0-9][A-Za-z0-9_-]{0,63}`). CI and ordinary invocations
request nothing.

Serialize writers. Invalidate the summary before touching reports. With
capture requested, use a unique precise start, write fresh declared reports,
then atomically publish the complete summary with elapsed, result and one
`Capture ID: <id>` line. Release locks and exit. The helper saves status,
runs `engine gate record --capture <id>` once even on failure and returns
that status. Never fall back to unflagged recording.

Before retries, capture checks worktree and session, requires a matching
summary within two minutes of run end and freezes the record, checking
report times and input identities. Samples over five seconds late are
omitted. Missing or changed evidence warns without sending. To change
how a capture handles single JUnit cases, load `gate-observations.md`.

## engine gate record

Without separate capture, end the test verb after publishing its summary with

```sh
command -v engine >/dev/null && engine gate record || true
```

Retries up to 20 unsent records oldest first (host-wide for operators,
session-owned otherwise), stopping on two timeouts, unreachable server
(including 502–504) or refused credentials. Unflagged recording builds
after retries. To fit `gate.MaxSize`, drop fastest tests then file and
package coverage. Each submit has five seconds. Prints run ID, drift, load
and overlaps. Exits 0 with at most one warning line.

- **Identity.** The repo is the `origin` remote's owner/repo; the host,
  `~/.config/engine/host`, else the hostname. A run ID is the run's UTC
  start and a hash of host, worktree and start, so recording twice sends
  one run.
- **Credential.** In an engine session (`ENGINE_ATTEMPT_ID` set), the
  session's, from `ENGINE_SERVER_URL` and `ENGINE_SERVER_TOKEN_FILE`, else
  from its run directory, so the server knows its task and attempt. Outside
  one, with no server set, a session run's whose worktree holds it, else
  the operator's.
- **Unsent records.** A record the server did not take (unreachable, a
  timeout, a 5xx) is kept as `gate-unsent/<run id>.jsonl` in the host's
  engine data directory (`$XDG_DATA_HOME/engine`, else
  `~/.local/share/engine`), beside a `<run id>.worktree` file naming its
  worktree. A 4xx drops it, except a 401, or a session credential's 403.
  Files older than 30 days, and the oldest past 200, are deleted. The
  `archive` host op sends, newest first as `gate-runs/<run id>.jsonl`,
  those of its run's worktree started between its spawn and the next run's
  there. Nothing is written into the worktree.

## How a run reaches the server

The server stores a run under its repository and run ID, with how it
arrived:

- **`submitted`**, by the `gate-submit` op. The operator may submit for any
  registered repository; an execution only for its own task's, and the
  stored run takes its task and attempt from that credential. An invalid record (a 400 naming its line and field), one over
  `gate.MaxSize`, or one for an unknown or another repository stores
  nothing. A run row, lane rows and total
  coverage rows over 64 KiB together are invalid too. The reply is the stored run.
- **`archived`**, from a `gate-runs/<run id>.jsonl` file in a run's archive
  upload, with that attempt's task and attempt. It must hold that run, of
  the task's repository. Files are read newest first, up to 64 MiB.
- **`summary`**, built from an attempt's run summary when no record has
  the same start: none the attempt brought or its upload holds, and none of
  the repository's from the attempt's host. Each lane is at level `lane`, on
  the attempt's host and branch. Its ID derives from the attempt and start,
  so posting the summary again stores nothing, and a record of that attempt
  and start replaces it.

A stored run never changes: the same run again is ignored, unless the stored one
was built from a summary. An unusable file or summary is logged and skipped;
the upload goes on.

**Rows and blocks.** Lane rows, total coverage and package coverage, which SQL
reads into, are a row each in `gate_rows`. A run's package, test and file
coverage rows are a gzipped block each in `gate_blocks`: their JSON, a line
each. In the file coverage block an empty line holds each other coverage row's
place. An unreadable block fails the read, naming its run.

- **Retention.** Test and file coverage rows are deleted 90 days after their
  run was stored, package rows never.
- **Conversion.** The server packs runs stored as rows alone in the background,
  deleting the rows once the blocks read back equal. A run that does not match
  keeps its rows and is logged.
- **Space.** The live file never shrinks. SQLite reuses freed pages; a backup
  leaves them out.

## Load and drift

The rules are pure functions in `internal/gate/judge.go` and
`internal/gate/drift.go`; `internal/control` gathers their inputs. Each run is judged by the rules its
own row carries, engine's defaults (`gate.Defaults`) filling the rest.

- **Samples.** The coordinator stores a background sample of each host it
  reads, so only while something is coordinated, under engine's name for
  the host, which a run row's `host` must be. The run row's `load1`,
  `cpus` and `top` are its end sample; a run built from a summary has none.
  On Linux, `ps` gives CPU share over a process's lifetime, favouring
  long-lived ones in `top`.
- **Load facts.** The baseline sample is the newest at or before the start,
  within 90 seconds. The peak is the highest load per CPU of the background
  samples inside the run and its end sample.
  Load also gives the sample count, longest gap, end sample and busiest
  processes. Load and overlap never affect drift or baseline selection.
- **Baseline runs** are the newest `history_runs` passing runs of the same
  repository and host that started before it, with the same lane set and,
  in each of those lanes with package rows, the same packages: a narrowed
  run, or one after packages are added or removed, has its own baseline.
  `lanes` counts only those lanes: the lane set keeps only them, and the
  run's seconds become its longest counted lane's.
- **Drift** compares each passing run, counted lane and package with the
  lower quartile of its baseline measurements. At least five runs must
  measure it, and the measurement or baseline
  must reach two seconds. A flag requires a change of at least
  `drift_percent` either way and more than three scaled median absolute
  deviations about the median. Tests appear only as hints alongside drift,
  under the same rules. Failed runs have no drift.

The `gate-submit` reply and `gate-runs` read include `load`, `judgement`
(`baseline_runs` and any `drift`) and `overlaps`. Each read counts other
stored runs on the host whose times overlap, across all repositories.
A coordinator pass seals runs five minutes after they end, fixing the load
facts and judgement and adding `sealed`. Until then each read computes both.
Uploads store runs before adding drift and peak load to matching timeline spans.

## engine gate runs

`engine gate runs <repo> [--json] [--limit <n>]` is the operator's read
(the `gate-runs` op) of a repository, named by ID or slug: its newest runs
first, 300 unless `--limit` says (at most 500), each with its lane rows and
total coverage. A reply holds at most 1 MiB of runs; the command says when
older ones were left out. Without `--json` it prints a line a run. The
dashboard forwards neither op. For timing reports, load `gate-reports.md`.
