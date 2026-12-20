# Gate reports

> **Owns:** the operator's `gate-report` read: its views, selection, page and cursor, measurement keys and missing-data reasons. **Not here:** the gate record, how runs arrive, are stored and judged, and `gate-runs` (`gate-records.md`).

`gate-report` is an operator-only read of one repository's stored gate
runs, named by ID or slug; an execution's credential gets a 403. Its types,
validation and paging are `internal/control/gatereport.go`, its views
`internal/control/gatereport_views.go`, and its statistics and keys
`internal/gate/report.go`. Every surface that shows a report uses its
numbers, order, labels and reasons, never its own.

## Request

```json
{"op":"gate-report","id":"owner/repo","limit":20,
 "report":{"view":"trend","key":"test:unit:internal/cli TestRun","host":"mac","cursor":"…"}}
```

- `view` is `runs` (when empty), `slow`, `trend` or `stragglers`.
- `key` is required by `trend` and refused by every other view.
- `host` selects that host's runs; empty selects every host's.
- `limit` is how many runs the read selects: 20 unless set, 1–100.
- `cursor` is an earlier page's `next`, sent with the same view, key, host
  and limit.

A bad view, key (or one over 8 KiB as a JSON string), host over 255
bytes, limit, or a cursor that is garbled or
another repository's, view's or selection's is a 400; an unknown repository
a 404. Only `gate-report` takes `report`.

## Selection

The **window** is the repository's newest `limit` runs, by start, then run
ID, both descending, on `host` when named: every result and arrival,
sealed or not. A cursor keeps the window of its first page: runs that
arrive later are left out until a new read.

## Views

- **`runs`**: each window run as `gate-runs` judges it: start (UTC), run,
  host, task when known, result, seconds, arrival, its lanes' level, result,
  seconds and missing-data reason, `baseline_runs`, `warming_up` (a passing
  run with fewer baseline runs than drift needs), drift and test hints,
  `sealed`, `start_load` and `peak_load` per CPU, and overlaps. A load is
  null when unknown, never zero: no sample before the start, or no sample
  inside the run and no end sample.
- **`slow`**: for lanes, then packages, then tests, the 15 highest median
  seconds among passing measurements of passing runs, each with its sample
  count. Observations pool only within one host and one **scope**: the
  run's baseline key (its counted lanes and, for each with package rows,
  the package set), as drift groups baseline runs, by each run's own
  rules. A lane whose scope has no package rows is `lane_only`. Ties go by
  key, host, then scope.
- **`trend`**: the key's measurement in each window run that ran its lane
  (every run for `run`), oldest first, with the run's context and result.
  A failed run or measurement keeps its seconds and says `fail`; a missing
  sample has null seconds and a reason. `scope_changed` marks a point whose
  host or scope differs from the point before. The `run` trend shows the
  run's own seconds; drift and stragglers measure a run as its longest
  counted lane when its rules name lanes.
- **`stragglers`**: each passing window run's passing measurements, of any
  kind, over both twice the lower quartile of the same measurement in that
  run's baseline runs and that quartile plus one second, with at least
  five baseline runs measuring it. Baseline runs are chosen as drift
  chooses them, up to the run's `history_runs` (default 20), however small
  the window. Each carries actual and reference seconds, sample count, and
  the run's load and overlaps. Unlike drift hints, the list is uncapped.
  Newest run first; within a run, by kind, then most times the reference.

`scopes` describes each scope a page's entries cite: its lanes and, per
lane with package rows, the package count. A lane absent from `packages`
has an unknown package set.

## Measurement keys

A key's text is its kind, then the fields its kind has, joined by `:`:
`run`, `lane:<lane>`, `package:<lane>:<package>`,
`test:<lane>:<package> <Test/sub>`. A `:` or `\` inside a field is escaped
by a `\`; any other `\` is refused. `gate.Key`'s `String` and
`gate.ParseKey` are the only writer and reader; every caller round-trips
them.

## Missing data

A report never reads an absent row as zero or as complete test coverage.
A lane or sample without detail names one reason:

| Reason | When |
| --- | --- |
| `lane-only` | the lane reached level `lane` and declared no report, as a run built from a run summary |
| `report-missing` | the lane reached level `lane` because a report it declared was missing or unreadable |
| `tests-expired` | the run's test rows are past their 90-day retention: some or all are gone |
| `not-measured` | the lane has detail, but no row of this package or test |

`limited` counts the window's runs with a lane lacking test detail, by
reason, in that order. A run counts as `lane-only` only when none of its
lanes has test detail, so a lane that never declares a report, such as a
linter's, limits nothing.

## Pages

A page's entries and the scopes they cite stay within 1 MiB less 64 KiB,
so the whole reply stays within 1 MiB. Every reply holds `repo`, `view`,
`limit`, `window` (runs selected) and the view's list, present even when
empty. `next`, when set, is the cursor of the rest. `omitted` counts
entries too large for any page, left out. A cursor is opaque: it encodes
the repository, view, key, host, limit, the window's newest run and an
offset, and each page reads the window as it stands.

## Cost

A page reads its repository's window: the runs, then each kind of row it
needs in one query over `gate_rows`. `runs` and `stragglers` also read
each run's baseline runs, as `gate-runs` judges an unsealed run, and, for
overlaps as `gate-runs` counts them, the start and seconds of every stored
run on each window host, across repositories. The
store's performance gate (`internal/control/bench_test.go`) times one page
of each view.
