# Run archive

> **Owns:** the run archive and the run summary: what each run sends, when, how the server stores and serves it, and its retries. **Not here:** the run directory itself (`telemetry.md`), the timeline the summary lands on (`task-timeline.md`).

Each task's run sends its raw files to the server, compressed and unparsed,
and, unless its session died, a summary for its task's timeline. Both are best
effort: a failure never holds up a release, merge or delivery.

## What a run sends

For a run ID, the `archive` host op reads only an allowlist, so a run's
credentials never leave its host:

- the run directory's `run.json`, `pane.log`, `harness-state.json`,
  `quota.json`, `permissions.jsonl`, `prompts.jsonl` and `typed.jsonl`;
- the harness transcript `harness-state.json` names, as `transcript/<name>`,
  and the transcripts of the reviewer subagents it names, as
  `transcript/subagents/<name>`;
- the worktree's `.test-ai-results/`, at most 200 entries, under that name,
  and the host's unsent gate records built there, as `gate-runs/<run id>.jsonl`.

It reads only a regular, singly linked file, never via a symbolic link, and
never the run's `server-token` or `pane-key`; a transcript must
be a `.jsonl` file outside every run directory. A keyed run (one the server's
attempt or `run.json` names an API key for, or whose `run.json` is unreadable)
sends no `pane.log` or transcript. The bounds in `internal/hostops/archive.go`
skip a file too large, transcripts or result files past their count, and
anything past the reply's total. The reply names each file skipped or
unreadable.

## The run summary

Asked with `--summary`, the op also reads:

- the worktree's last gate run, from `.test-ai-results/summary.md`, whose
  lines `gate-records.md` describes;
- the reviewer subagents, from the executor's transcript, through the
  adapter's optional `SubagentReader` (`internal/harness/harness.go`): each
  subagent with a name word starting "review", or whose prompt starts it in
  review mode, with its start and return.

They become the attempt's `run` timeline events: `gate` spans from the run's
start, `reviewer` spans, and a `run-summary` of what was and was not read (a
summary in another format gives no gate spans). A session that died (ended
`vanished`, `early-death` or `failed`) posts none, so its timeline shows a
gap.

Each upload also brings gate runs: every `gate-runs/<run id>.jsonl` file is
stored as one, and a summary's gate lanes build one when the attempt has no
stored run of that start. One the server cannot use is logged and skipped.

## When

Every task attempt is due for the archive from its dispatch. The coordinator
archives a session's run on its host just before each release, with the
summary unless it died, and each pass sweeps up to three ended attempts still
due. A planner's runs are not archived, nor a refused attempt's, whose window
never opened.

A failed upload (host unreachable, a blob that does not match its hash) or a
partial one (a file not read) is an `archive-failed` or `archive-partial`
event, and the run is due again a minute later, the wait doubling to an hour;
the tenth failure also stores `archive-abandoned`. A complete upload stores
`archived`, ending the retries. A host lacking the run's directory stores
`archive-missing` once. A host whose engine predates the op fails until
upgraded.

## Storage

A blob is a gzipped file, named by the SHA-256 of the original, under
`archive/` beside the database. The server checks each blob's hash and its
claimed size, reading no further, and keeps identical content once. The
`archive` table indexes each run's files; `archive_due` holds the due runs. A
re-upload of the same content changes nothing; new content for a file replaces
its row. Archives never expire. `engine serve --backup <path>` also copies the
blobs to `<path>.archive/`.
Initiative files share blobs and backups, with separate indexes and totals.

## Reading

Only the operator reads the archive, through the token-gated CLI; the
dashboard forwards no archive op. `engine archive list <task|run>` lists the
index rows; `engine archive get <run> <file> [--out <path>]` fetches the blob
in 1 MiB chunks (`archive-get`), checks size and hash, and writes the original
bytes. `engine host status --all` ends with the archive's total size once it
holds a file.
