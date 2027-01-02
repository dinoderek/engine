# Initiative curation

> **Owns:** the record of how a finding was closed, and the marks that name what to read instead of an outdated document. **Not here:** files and the startup index (`initiative-documents.md`), search (`initiative-search.md`), who may write (`initiatives.md`), when and how a session curates (`plugins/engine/skills/engine/references/curation.md`).

```text
engine initiative finding n5 --close 12 --why "The cache settles it" --file notes/cache.md --version 3
engine initiative file supersede n5 old.md --version 2 --by notes/cache.md --by-version 3 --why "Measured again"
engine initiative file unsupersede n5 old.md --mark 4 --why "It measures another host"
```

Curation adds records. It never changes, moves or removes a file, a brief or a
finding's text.

## Closing a finding

`--file` with `--version`, or `--brief <version>`, names saved evidence: any
version of a visible document of that initiative, or a brief it had. Save
first, then close. Without either, the finding says that none was named. One
without `resolution` was closed before closes were recorded: never fill it in.

`finding --show` names the version given and the one there is now. It never
moves to a newer text. A brief goes by the version it was saved at, which may be
earlier than the one given. While the document is hidden it names neither.

## Superseding a document

A mark is about one version of a document. Both versions it takes are the
latest, so that no one marks what they have not read. The replacement must be
visible, and not superseded itself. A mark that would lead back to its own
document is refused, through hidden ones too, as a restore brings them back.

| After | The marked document |
| --- | --- |
| the mark | is labelled in the index, and left out of a search without `--include-superseded` |
| an edit of the replacement | stays so: the label gives the version the mark was made for and the one now |
| a mark on the replacement | stays so: the label also names the end of the chain |
| the replacement is hidden | is ordinary again, with no label, until the restore |
| its own edit | is ordinary: judge the new version and mark it again. The old version keeps its label |
| `unsupersede` | is ordinary |

`file get --version` always returns the version asked for, and tells its
label on standard error.

## The record

`file superseded` lists every mark, undone ones too, with who, when and why. It
leaves out what is hidden now. `engine updates` has a line for each close, mark
and undo, which outlives a later `file rm`. So the server puts no file name in
one, only the number to look up. A reason is kept as written: name no file in
it that may have to be hidden.

Marks are read from the records, not the search index (`fileMarks`), so each
counts at once. Keep it so: a label built from the index could name a hidden
file.
