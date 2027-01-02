# Initiative search

> **Owns:** searching one initiative's evidence, ranking, cursors, and the derived index. **Not here:** the files themselves (`initiative-documents.md`), access and the audit log (`control-server.md`).

## Search, then read

```text
engine initiative search n5 cache eviction --kind document
engine initiative file get n5 --version 3 -- notes/cache.md
engine initiative finding n5 --show 12
```

A search returns one page of sources, 10 or `--limit` up to 50, each with an
excerpt and the command that reads it (`read` in `--json`, which holds what
the text does). A brief's or document's command names the version that
matched, which a later edit leaves readable. `finding --show` reads closed
findings too. Any session may search any initiative of its repository.

- **Query.** Every word must match a whole word in the source's title,
  `--about` line or text. Nothing is an operator. Punctuation splits a word:
  `foo_bar` matches those parts side by side. Case is ignored as SQLite's
  `unicode61` folds it: a few letters, such as `İ` and Cherokee, match only as
  typed.
- **Sources.** The brief, the latest version of each visible file (also
  without `--about`), findings, linked plans' titles, results and lessons, and
  finished tasks' titles and results. A binary file has only its name and
  `--about`. Hidden files, cards, messages and sessions are never indexed.
- **Superseded documents** (`initiative-curation.md`) are left out.
  `--include-superseded` adds them, labelled with what to read instead.
- **Order.** Closed findings and superseded documents come last (`standing`).
  Then words in a title count most, then in an `--about` line, then words close
  together in the text. Ties break by kind, newest and name. Never rank by a statistic of
  the whole index, such as `bm25`: it tells of other initiatives.
- **Next page.** `--after` takes the cursor of the page before, for the same
  words, kind, initiative and `--include-superseded`. Any change to the
  initiative or its index refuses it (`search-changed`): search again without
  it. No client reads further pages by itself.
- **Nothing found** is an answer only when `complete` is true. Otherwise the
  index lags or lacks a file. `search-unavailable` means nothing was searched.

Errors and logs never quote a query, an excerpt or an index error's text.

## The index

`engine serve` builds an owner-only FTS5 database beside the control
database (`<db>.knowledge-v2`; a change of its layout takes a new number). The
worker verifies one compressed file per batch and indexes its text together so
words can span reads. Searches need no archive access.

A source write changes its initiative's revision transactionally, including
both sides of moves. Searches validate each candidate against live records
and count no outdated one, in hits or cursors.
Only a finished pass at the current revision certifies coverage. Missing
or damaged blobs leave partial results and retry after a minute. Repair
them from the archive backup.

Progress commits with each batch. Restart resumes it. Backups omit the
index. To rebuild after damage or restore, stop the server, move the
sidecar and its WAL and shared-memory files aside together, then restart.
