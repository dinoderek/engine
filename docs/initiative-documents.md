# Initiative documents and search

> **Owns:** files, measurements, startup context, outcomes and the derived search index. **Not here:** access (`initiatives.md`), session practices (`plugins/engine/skills/engine/references/documents.md`), archive storage (`run-archive.md`).

## Starting context

`engine initiative load` reads the brief and each visible file's description.
Files without descriptions are counted. Any repository session can load
without taking over. The initiative session loads each round (`initiative-rounds.md`).

`engine initiative outcomes` lists ended plans with results and lessons,
and finished tasks even on continuing plans.

## Files

`file put` publishes after whole-file hash verification. Omitting `--about`
retains the description. Save over the version read (`savesOver`). Every
part checks it and the last decides. On `control.ReasonFileVersion` the
command shows intervening changes (`changedSince`). Merge them before retrying.

`file rm` hides all versions until `file restore`. Hidden versions count
towards `control.InitiativeBytesLimit`. A reading (`measure add`) naming a
file pins its version.

An assignment (`focused-sessions.md`) keeps files by the same rules, under its
own ID. Save there only what belongs to no initiative: no index covers them.

## Full-text index

`engine serve` builds an owner-only FTS5 database beside the control
database (`<db>.knowledge-v1`). It covers the brief, latest visible files
(including undescribed files), open and closed findings, linked plan titles,
results and lessons, and completed task titles and results. Files contribute
name and description, plus text for valid UTF-8 without NUL. The worker
verifies one compressed file per batch and indexes its text together so
words can span reads. Searches need no archive access.

A source write changes its initiative's revision transactionally, including
both sides of moves. Reads validate each candidate against live records.
Only a finished pass at the current revision certifies coverage. Missing
or damaged blobs leave partial results and retry after a minute. Repair
them from the archive backup.

Progress commits with each batch. Restart resumes it. Backups omit the
index. To rebuild after damage or restore, stop the server, move the
sidecar and its WAL and shared-memory files aside together, then restart.
