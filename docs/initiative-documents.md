# An initiative's files and index

> **Owns:** an initiative's files, their versions and lines, its measurements, and what `load` and `outcomes` read. **Not here:** the brief and the rights (`initiatives.md`), what a session keeps in which document (`plugins/engine/skills/engine/references/documents.md`), blob storage and backups (`run-archive.md`).

## Loading an initiative

`engine initiative load` is all a new conversation starts from: the brief, and
the index, a line for each document. The initiative's own session loads it at
each round (`initiative-rounds.md`). With the skill's `load` mode the operator's
sessions and any session of the repository may too. Reading it changes no record and takes nothing over. Nothing checks which
documents are read, nor prescribes which there are.

The index is built from the lines the files carry, so no one keeps a list that
can go stale. A file without a line is only counted, which keeps raw output out
of a new conversation.

`engine initiative outcomes` lists the ended plans with their result and lesson,
and every finished task with the line its merge request gave, also of a plan
that goes on.

## Files

`file put` adds a version, listed once the server has checked its whole hash.
`--about` sets the file's line; a version without one keeps the line before it.

**A save names the version it was made from** (`savesOver`), so that two
conversations cannot undo each other's changes. Every part of an upload is
checked, and the last one decides. Over an existing file, a save with another
version or none is refused with the reason `control.ReasonFileVersion`; the
command then shows what changed since the version it named (`changedSince`).

`file rm` hides every version until `file restore`. Hidden
versions count towards the limit too (`control.InitiativeBytesLimit`).

An assignment (`focused-sessions.md`) has files by the same rules, under its own
ID. Save there only what belongs to no initiative: no index lists them.

## Measurements

A reading (`measure add`) that names a file pins its version.
