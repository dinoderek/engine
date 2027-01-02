# Initiative documents

> **Owns:** files, measurements, startup context and outcomes. **Not here:** access (`initiatives.md`), full-text search (`initiative-search.md`), outdated documents (`initiative-curation.md`), session practices (`plugins/engine/skills/engine/references/documents.md`), archive storage (`run-archive.md`).

## Starting context

`engine initiative load` reads the brief and each visible file's description.
Files without descriptions are counted. Any repository session can load
without taking over. The initiative session loads each round (`initiative-rounds.md`).

`engine initiative outcomes` lists ended plans with results and lessons,
and finished tasks even on continuing plans.

For one question, search instead of reading every document. Each hit names the
command that reads its source, such as
`engine initiative file get <initiative> --version 3 -- <name>`. A search covers
one initiative and the latest visible version of each file, with or without an
`--about` line (`initiative-search.md`).

## Files

`file put` publishes after whole-file hash verification. Omitting `--about`
retains the description. Save over the version read (`savesOver`). Every
part checks it and the last decides. On `control.ReasonFileVersion` the
command shows intervening changes (`changedSince`). Merge them before retrying.

`file get --version` reads any version of a visible file. `file rm` hides all
versions until `file restore`. Hidden versions count
towards `control.InitiativeBytesLimit`. A reading (`measure add`) naming a
file pins its version.

An assignment (`focused-sessions.md`) keeps files by the same rules, under its
own ID. Save there only what belongs to no initiative: no index covers them.
