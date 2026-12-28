# Gate reports

> **Owns:** the operator's `gate-report` and `gate-adoption` reads: its views, selection, page and cursor, measurement keys and missing-data reasons; `engine timings`, which prints them, its export of one run's observations, and how a default branch is resolved. **Not here:** the gate record, how runs arrive, are stored and judged, and `gate-runs` (`gate-records.md`), what observations are and how long they stay (`gate-observations.md`).

`gate-report` is an operator-only read of one repository's stored gate
runs, named by ID or slug; an execution's credential gets a 403. Its types,
validation and paging are `internal/control/gatereport.go`, its views
`internal/control/gatereport_views.go`, and its statistics and keys
`internal/gate/report.go`. Every surface that shows a report uses its
numbers, order, labels and reasons, never its own.

## The command

`engine timings` (`internal/timings`) sends one read and prints its page:
as the server sent it with `--json`, else one line per entry with the
server's order, labels and reasons, never its own numbers. Flags and views
are its `--help`. `trend` takes a key as `slow` prints it. A page with
`next` ends with the command for the next page, `--cursor` and coverage's
branch included. `<repo> adoption` reads `gate-adoption` pages until one
holds the repository, and prints that entry alone with `window` 1;
its text names no limit.

It exits 0 on success, an empty report included, 2 for a usage error or a
request the server refuses (400), and 1 for any other failure: an unknown
repository, a reply without `report` from an older server, or no server.

## Observations export

```sh
(umask 077; engine timings owner/repo observations <run-id> --json > run.jsonl)
```

It prints every observed test case of one run, which `runs` lists, as JSON
Lines; to read or change the rows, load `gate-observations.md`. Nothing
reaches stdout until the whole payload is checked. Counts, size, expiry and
the cache's occupancy and oldest run go to stderr.

A run without an export exits 1 with `observations-unavailable` (none kept
or readable; a cause is named only when known), `observations-invalid`
(damaged, or another run's) or `observations-unsupported` (an older server,
or a version it does not know).

## Default branch

`internal/ghrepo`, shared with the dashboard backend, resolves it for coverage.
It runs the operator's `gh repo view <slug> --json defaultBranchRef`, with
a 10-second timeout, outside any store transaction, and caches each
answer for 5 minutes per slug; failures are not cached, and concurrent
calls for one slug share one `gh`. The slug is the
repository's registered one, found by `list` before `gh` runs, and must be
a GitHub owner/name. `--default-branch` names the branch without `gh`.
The JSON reply adds `default_branch_source`, `gh` or `--default-branch`.
When neither gives a branch, coverage is read without one, the server's
`no-default-branch` labels it, and the reply's `default_branch_error` and
stderr say why. It never guesses `main`.

## Request

```json
{"op":"gate-report","id":"owner/repo","limit":20,
 "report":{"view":"trend","key":"test:unit:internal/cli TestRun","host":"mac","cursor":"…"}}
```

- `view` is `runs` (when empty), `slow`, `trend`, `stragglers` or `coverage`.
- `key` is required by `trend` and refused by every other view.
- `host` selects that host's runs; empty selects every host's.
- `limit` is how many runs the read selects: 20 unless set, 1–100.
- `cursor` is an earlier page's `next`, sent with the same view, key, host
  and limit.

A bad view, key (or one over 8 KiB as a JSON string), host over 255
bytes, limit, or a cursor that is garbled or
another repository's, view's or selection's is a 400; an unknown repository
a 404. Only these two operations take `report`.

## Timing selection

The **window** is the repository's newest `limit` runs, by start, then run
ID, both descending, on `host` when named: every result and arrival,
sealed or not. A cursor keeps the window of its first page: runs that
arrive later are left out until a new read.

## Timing views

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
  run's own seconds, its measured wall time when its summary gives one;
  drift and stragglers measure a run as its longest counted lane when its
  rules name lanes.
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

## Coverage

```json
{"op":"gate-report","id":"owner/repo","report":{"view":"coverage","default_branch":"trunk"}}
```

Only this view takes `default_branch`, a short branch name up to 1024
bytes. It refuses `host`. Callers resolve the branch and identify its
source. The server echoes it and never supplies a default.

Read `coverage` entries across pages. Each batch takes up to `limit`
clean passing default runs with passing totals (`window`) and independently
up to `limit` tasks. Runs are newest first by start then run ID, tasks
newest first by numeric ID. A cursor continues within the batch at the byte
cap, then advances both lists by count. Repeat the branch with the cursor.
Refresh from the beginning if history changes between pages.

- Without `task`, an entry is one default `measurement`. Chart valid points
  by lane, unit, evidence and scope. Each reports the observed package
  count. No set proves full coverage. The scope digest names the sorted
  distinct package identities. Comparisons check the names themselves.
  Evidence is `package-rows` from lane timings, or `package-coverage`
  from package coverage of that unit when the lane lacks package timings.
  File rows play no part.
- With `task`, each entry compares the latest passing total per lane and
  unit from runs stored against that task, including dirty measurements.
  Both run and lane must pass. Its `baseline` is the latest strictly
  earlier clean passing default total matching lane, unit, evidence and
  package set. The search includes runs outside this batch. Both samples
  give run ID, UTC start, commit when known, covered, total and percent.
  `points` subtracts the baseline percentage from the task percentage
  before rounding. It describes observed change without assigning a cause.

A gap has `detail` and no delta. `no-default-branch` and `no-baseline`
also describe an unavailable chart. A task without passing totals gets
`no-task-measurement`. A missing earlier candidate for that lane gives
`no-baseline`. An unusable candidate may appear as `baseline` to explain
a gap, preferring the latest same-unit candidate. `mixed-units` means only
another unit was available, `different-scope` means evidence or names
differ, `unknown-scope` means no package identities and
`zero-denominator` means percent is null.

## Adoption

```json
{"op":"gate-adoption","limit":20}
```

Operator only. Supply just `limit` and, to continue, `report.cursor`.
The `adoption` list pages registered repositories by ascending numeric ID.
Each repository uses its latest done plan by first done snapshot sequence,
then numeric plan ID. Later messages cannot change completion order.
`routes` counts surviving runs of that plan's tasks, failures included,
by arrival. Each lane gives its `highest` level and `levels` counts by
level then arrival. A replacement contributes only its surviving route.
`detail` distinguishes `no-completed-plan`, `completed-without-runs` and
`summary-only`. Neither older plans nor runs lacking task identity fill gaps.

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
`limit`, `window` and the view's list, present even when empty. The
window counts selected runs for timing, default runs for coverage and
repositories for adoption. `next`, when set, is an opaque continuation
cursor bound to the selection. Timing cursors carry the newest run and
an entry offset. Coverage and adoption cursors carry batch and entry
offsets. Each page reads current records. `omitted` counts entries too
large for any page.


## Cost

A timing page reads its repository's window: the runs, then the kinds of row it
needs, in one query over `gate_rows` and one over `gate_blocks`. `runs` and `stragglers` also read
each run's baseline runs, as `gate-runs` judges an unsealed run, and, for
overlaps as `gate-runs` counts them, the start and seconds of every stored
run on each window host, across repositories. The
store's performance gate (`internal/control/bench_test.go`) times one page
of each view.

## Gates page

In `engine ui`, choose a repository and view on Gates. Show report applies
text filters and returns to the first page. Expand Evidence for lane
results and drift, or choose a slow measurement to follow its trend.
Coverage charts group this page’s default observations by lane, unit,
evidence and observed scope. The tables include the gaps. A branch
override works offline.

The page reads only the selected view, following adoption pages until it
finds the repository. Adoption refreshes on demand with Show report.
The page keeps a failed refresh’s data marked stale only
for the same selection and ignores superseded replies. A server without
these reads shows the report as unavailable.
