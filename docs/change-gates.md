# Change gates

> **Owns:** what the gate judges from a change itself: its base and its incremental coverage. **Not here:** the lanes and their thresholds (`scripts/lanes.tsv`), what each lane enforces (`quality-gates.md`).

## Incremental coverage

The `unit` lane judges the statements a change adds or edits, from the same
`go test` run that gives the results, the timings and whole-module coverage.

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

The change is everything since the merge base of `HEAD` with, in order:

1. `-base <commit>`, when the lane's flags give one.
2. `DEV_UNIT_BASE`, when it is set. CI sets it to a pull request's base
   commit, or on a push to `main` to the commit before the push, and fetches
   the whole history. Set but empty, all zeros or naming a commit the clone
   lacks, the lane says it cannot judge incremental coverage and judges
   whole-module coverage only. On a host,
   `DEV_UNIT_BASE=<commit> ./dev test unit` judges against another commit.
3. origin's default branch: `origin/HEAD`, else asking origin. A stale
   remote-tracking branch only widens the change; fetch to narrow it.
