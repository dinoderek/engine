# Test stages

> **Owns:** how a gate that runs in a session shows its stage: the observation file, who writes it, when it counts as fresh or lost, and what may be claimed from it. **Not here:** the record of a finished gate (`gate-records.md`), how the queue words it (`queue-report.md`).

An observation says that a local gate runs, never that work passed. Nothing
decides from it: not a gate, a merge, a stall or placement. The next reader
must keep to that.

## Who writes

| Runner | Where | Says |
| --- | --- | --- |
| `./dev test` (`devtools/internal/dev/stage.go`) | this repo | `full` or `focused`, and the lanes running now |
| the build skill's `capture.sh` | repos that opt in to capture | `full` or `focused` by its leading `--full` or `--focused`, else `gate` |

Each writes only in an engine session (`ENGINE_RUN_DIR`), off CI. Any other
command is not seen, so no observation never means that no test runs.

**One gate, one observation.** A runner that opens one gives the commands
below it `ENGINE_GATE_STAGE`: `capture.sh` its ID, which one runner inside may
join to add its lanes, and `./dev test` the word `nested`. A runner that finds
it set opens none. Gates that overlap have their own IDs.

## The file

`engine-gates/<id>.json` in the worktree's git directory: a sandboxed harness
may write there, the worktree stays clean, and release removes it.

```json
{"format":1,"run":"app-7-a9","id":"<32 hex digits>","source":"dev","stage":"full","started":"2026-12-19T20:15:00Z","state":"running","lanes":["lint","unit"]}
```

- `run` is the session's run ID: a later run in the worktree never inherits a
  gate.
- Its modification time is the freshness signal, touched every ten seconds.
- At its end the runner adds `ended` and a `state` of `passed`, `failed` or, from
  `capture.sh`, `stopped`, moves it to `last.json` and removes its own. Only the last ended
  gate is kept. The next gate removes what killed ones left over an hour ago.
- It never holds the command, its arguments, output or test cases.
- `capture.sh` edits `"state":"running"` as text, so a runner that joins it
  writes compact JSON.

## The gate comes first

Writing must never change a gate's exit code, output, signals or duration.
`./dev test` writes from one goroutine and waits at most half a second for the
last write. It handles no signal: interrupted, it dies at once with no summary
or record, and its file goes stale. `capture.sh` writes from a background process that holds none of
the gate's output, and that ends when its shell does. Every failure is silent.

## Reading

`session.TestStages` reads the files of a live window's run for the host's
`status` op, which sets `test_stages`. A host whose engine predates it leaves
that out, and shows as unsupported.

- `running` whose file is older than `StageFresh` is `lost`: its runner was
  interrupted or killed, or its machine slept.
- What ended or was lost over `StageKept` ago is dropped.
- A session can write anything there: a file that is not exactly an
  observation, by size, type, names or times, is passed over.

The coordinator's pass keeps what each host said in memory. A running gate on
a host that has not been read lately becomes `stale`. No read asks a host.
