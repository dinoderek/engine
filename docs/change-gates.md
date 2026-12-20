# Change gates

> **Owns:** what the gate judges from a change itself: its base, the lanes and packages it selects, its race trigger, and its incremental coverage. **Not here:** the lanes and their thresholds (`scripts/lanes.tsv`), what each lane enforces (`quality-gates.md`).

## Selection

`./dev test for --diff [<base>]` runs what a change can reach. The change is
every file touched since the base (below), in the working tree: edits,
deletions, both sides of a rename, and untracked files that are not ignored.

- **Lanes:** the required lanes the files trigger in `scripts/lanes.tsv`.
- **Packages:** a file belongs to the nearest package at or above it, so its
  `testdata/` and embedded files do; other Markdown only when the package
  embeds it. Selected are those packages, every package whose build imports
  one of them, at any depth, and every package whose tests import one of
  those, as `go list` reads the graph. A lane whose command holds a lone
  `./...` runs on them, and runs whenever a package is selected.
- **Everything,** every required lane on every package, when the change
  touches `scripts/`, `.github/`, `devtools/`, `go.mod`, `go.sum` or `dev`,
  when a changed Go file belongs to no package, when `go list` fails, or
  when the base is unknown.
- **One base:** the lanes run with `DEV_UNIT_BASE` set to the selection's
  base. The `unit` lane judges whole-module coverage only on a run of
  `./...`.
- **Splitting:** `--only` and `--except` take comma-separated lanes; CI's two
  jobs split the lanes with them.
- **What the graph cannot see:** a test that reads a file outside its
  package, such as a doc or a skill, does not run when only that file
  changes. The nightly run covers it.

## The race trigger

Off CI, `./dev test for --diff` adds the `extra` lane `race`, on the same
packages as `unit`, when a changed Go file touches concurrent code: it holds
a `go` statement, imports `sync` or `sync/atomic`, or declares an HTTP
handler, a function, method or function literal whose parameters include an
`http.ResponseWriter` and an `*http.Request`.

- **The files:** every changed non-test Go file outside `testdata/`, as it
  stands in the working tree, read from its syntax tree, so a comment or a
  string never fires it. A deleted file never does; one that does not parse
  does.
- **Never on CI:** with `CI` set the trigger is skipped; the nightly run
  covers every package. An unknown base adds no `race` either.

## Incremental coverage

The `unit` lane judges the statements a change adds or edits, from the same
`go test` run that gives the results, the test report and whole-module coverage.

- **Changed lines** are the Go lines added or edited since the base, in the
  working tree: committed, staged and unstaged edits, and untracked files
  that are not ignored, which count as wholly added. Deleted lines and files
  count for nothing; a renamed file counts only its edits.
- **Changed statements** are those of every cover-profile block that spans a
  changed line. Under `-coverpkg=./...` each test binary repeats every block;
  the repeats merge, covered when any binary ran it.
- **The judgement:** the lane lists every changed line in a block no test
  ran, and fails when under `-changed-min` percent of the changed statements
  ran and more than `-changed-allow` did not. A change with no changed
  statements passes.
- **Skipped files:** `-changed-skip <file>,…` names repository paths the
  check leaves out. The list is empty: adding a file loosens a gate, a hard
  stop.

## The base

Selection and incremental coverage take one base. The change is everything
since the merge base of `HEAD` with, in order:

1. `-base <commit>`, when the lane's flags give one, or `<base>` after
   `--diff`.
2. `DEV_UNIT_BASE`, when it is set. CI sets it to a pull request's base
   commit, or on a push to `main` to the commit before the push, and fetches
   the whole history. Set but empty, all zeros or naming a commit the clone
   lacks, selection runs everything, and the lane says it cannot judge
   incremental coverage and judges whole-module coverage only. On a host,
   `DEV_UNIT_BASE=<commit> ./dev test unit` judges against another commit.
3. origin's default branch: `origin/HEAD`, else asking origin. A stale
   remote-tracking branch only widens the change; fetch to narrow it.
