# Gate observations

> **Owns:** the optional marker by which a gate asks for its JUnit cases to be observed one by one, the keys and payload that result, how the payload reaches the server, how long it stays and how it is exported, the limits, and why a run has none. **Not here:** the gate record, `engine.toml` and the capture that carries the marker (`gate-records.md`).

A gate record folds equal test names into one row and drops the fastest rows
to fit. Observations keep every `testcase` element of the run's JUnit XML
reports, without its text. They are read in the record's own pass over the
reports, before it folds anything, and never change the record.

`engine gate record --capture` builds the payload in memory once the capture
is verified, and sends it after the server has taken the run's record.

## The marker

After writing its reports and before publishing its summary, a gate that was
asked for a capture writes this file, named from its repo's root:

```
build/engine-capture/observations.json
```

```json
{"version":1,"capture_id":"sample_1","command":"test-impacted","lanes":[{"name":"impacted-backend","reports":3}]}
```

- `capture_id` is the wrapper's `ENGINE_GATE_CAPTURE`.
- `command` is the gate's short name, 1 to 64 of `A-Za-z0-9._-`, never its
  arguments.
- `lanes` are all the lanes in the summary whose declared `tests` report is
  `junit-xml`, sorted by name in byte order, each once. `reports` is how
  many files the declared path matches. With no such lane, write no marker.
- It is strict JSON of at most 16 KiB: no unknown or repeated key.

The marker and every JUnit report are regular files reached without a link,
and no file belongs to two reports. Each report file holds whole JUnit
documents. The marker is dated within the run and must not change until the
capture ends. Only a capture in an engine session is observed. Without a
marker nothing changes, so a gate opts out by not writing one, and removes a
marker left by an earlier run.

## Keys

A key is the first 16 bytes, in lower-case hex, of the SHA-256 of a domain in
ASCII, a zero byte, and each part as a four-byte big-endian length and its
UTF-8 bytes.

| Key | Domain | Parts |
| --- | --- | --- |
| group | `suite-v1` | the name of the case's immediate `testsuite` |
| case | `case-v1` | that name, `classname` (empty when absent), `name` |

Parts are the decoded attributes as reported: not trimmed, and not normalised
to one Unicode form. For suite and classname `example.FooTest` and name
`works()`, the group is `4b391d7441f2ccfd10f36075d195cdb0` and the case
`e267acc9da863972a3816165728f08e0`; `keys.json` in the fixture has more.

A key matches a reported label, nothing else: two tests may share one, and a
renamed test gets another. A literal tab or line break in an attribute stays
one here, while many XML parsers read it as a space, so such a label's key
may not match one computed elsewhere.

## The payload

One gzip member of lines, written by `gate.ObservationWriter` and read only
through `gate.DecodeObservations`, which refuses any expanded line the writer
would not have written byte for byte. The compressed bytes are not
canonical: two payloads that differ may hold the same lines.

```
{"kind":"observations","version":1,"run":"…","command":"test-impacted","lanes":["backend","web"]}
[0,"4b39…","e267…",1,0.3,"pass"]
{"kind":"end","cases":1,"lanes":[{"name":"backend","reports":2,"cases":1,"pass":1,"fail":0,"skip":0},…],"limits":[{"lane":"lint","limit":"summary-only"}]}
```

- A row is the lane's index in `lanes`, group, case, ordinal, seconds and
  result. Seconds are `null` when the report gives none, which is not 0.
- Rows are in report order: lanes as the summary first lists them, files by
  name, then elements. The ordinal counts, from 1, a lane's rows with one
  case key. A repeat is not evidence of a retry.
- The totals come last, so rows count for nothing until the end is read.
- `limits` name what the rows leave out, one per lane: `summary-only`, a lane
  with no `tests` report; `unsupported-format`, one in another format; and
  `suite-failure`, a lane whose suites reported `count` failures or errors
  outside any case. Such a lane can fail with no failed case.

It holds no reported text: only keys, numbers, results, lane names, the run
ID and the command. It covers the files the marker counts, and does not say
that every test ran.

## Limits

A run has all its observations or none: at most 150,000 cases, 32 MiB
expanded and 8 MiB compressed, each label at most 64 KiB and suites nested
at most 64 deep. A run with no case has none, rather than an empty payload.

## Sending

`gate-observations-submit` attaches the payload to a stored run. Its
`observations` field names the run's `repo`, `run`, `attempt`, `host` and
`started`, and holds the `payload` in base64. The request carries nothing
else but a key, which it does not need: the payload identifies itself.

- **One try,** of at most two seconds, on the record's own connection and
  credential, once the server has answered the record's submit. Nothing is
  kept to send again, on the host or in the run's archive: a record that
  goes to `gate-unsent` loses its observations. Repeating the same capture
  while it is still fresh sends both again. The server may still keep an
  upload its sender gave up on.
- **Who.** Only the active execution whose `gate-submit` stored the run,
  within ten minutes of that, naming every field as stored. The operator's,
  another attempt's, an archived and a summary-built run are refused.
- **What.** The payload must decode, be of that run, and account for each of
  its lanes. It is checked with no database transaction open, and the claim
  is checked again just before the file is published.
- **Again.** The same bytes get the same reply. Other bytes for the run are a
  409.
- **In flight.** A request over the ordinary body limit must open with its
  `op`, so the server knows it before reading on. It reads and checks two
  uploads at once and refuses the next with a 503.

Nothing here changes the run's record, printed line, exit code, drift or
status. A server without the operation refuses it, which costs the same as
any other refusal.

## The server's cache

`observations/`, beside the database, holds one file per run: the payload as
sent, owner-only, under a name made of the time the run was stored, its
repository and a hash of both IDs. The directory is the only index, so a
restart changes nothing, and the database, its receipts, the archive and
backups gain nothing.

| Bound | Value |
| --- | --- |
| Kept from the time the run was stored | 14 days; sending again never extends it |
| All repositories, one repository | 1 GiB, 512 MiB |
| Files | 2,048 |
| Free space left on the volume | 5 GiB |

- **Charge.** A file counts for its allocated size, at least its size rounded
  up to 4 KiB, plus 4 KiB for its metadata. The file being added counts
  before anything is written.
- **Eviction** takes whole runs, oldest first: a repository over its share
  loses its own, and only the total or the file count takes any
  repository's. Under load a run may go long before 14 days. A run evicted
  within its ten minutes may be sent again.
- **Free space** is read before evicting for a new file and again before
  publishing it. Low or unknown, the new file is refused. Runs already
  evicted for a file that a later step refuses stay evicted.
- **Sweeps** run when the server starts, hourly, and at each admission. They
  delete expired runs, runs dated over ten minutes ahead of the clock, and
  files a crash left staged. A link, a directory or a
  name the cache does not make is never followed, counted or deleted.

The operator reads one run back with `engine timings` (`gate-reports.md`).
A missing file means only that the observations are unavailable: never that
no test ran or none failed. To stop, stop writing markers: what is kept ages
out. A server older than the cache ignores the directory, which stays within
its bounds until a newer one sweeps it or the operator deletes it.

The cache comes on top of what the server keeps of every run: test rows for
90 days (`gate-records.md`) and the run archive for good. Neither grows with
it.

## What it costs

A replayed gate of 63,000 cases in 3,400 files keeps 1.5 MiB, exports 10 MiB
and adds about 0.2 s and 10 MiB of memory to the capture. Allowing 2.5 MiB for
less regular reports, ten full runs a day and the impacted ones between them
settle at 14 days' worth within one repository's share. The run's own record
costs the database 0.9 MiB, nearly all of it for 90 days.

Each submit also reads the runs it is judged against, so a large record with
a long history can miss its five seconds, go to `gate-unsent` and lose its
observations.

To measure again, run the replay in
`internal/cli/observations_acceptance_test.go` with `ENGINE_REPLAY_CASES` set,
which logs each figure.

## Turning it on

Upgrade the server, then the hosts, then have a repo's gate write markers,
once the server takes its full runs' records. In any other order the gate works
as before, without observations: an upgraded host gives the reason, and an
older one ignores the marker and says nothing.

## The export

`engine timings <repo> observations <run-id> --json` (`gate-reports.md`)
prints a kept payload as rows that need no engine to read:

```
{"kind":"header","version":1,"repo":"r1","run":"…","task":"t11","attempt":"a12","host":"mac","commit":"…","dirty":false,"started":"2026-12-19T20:15:00Z","command":"test-impacted","lanes":[{"name":"backend","reports":2,"cases":1,"pass":1,"fail":0,"skip":0}],"limits":[{"lane":"lint","limit":"summary-only"}],"seconds":84.2,"result":"pass","stored":"…","expires":"…"}
{"kind":"test","lane":"backend","group":"4b39…","case":"e267…","ordinal":1,"seconds":0.3,"result":"pass"}
{"kind":"end","cases":1,"complete":true}
```

- Use an export only if the command exited 0, its last row is `end` with
  `complete`, and its rows add up to `cases` and each lane's totals.
- `complete` covers the files the header counts, not every test. A failed
  run's export can be complete. `commit` is empty when unknown.
- `gate-observations-get`, operator-only, takes the repository as `id` and
  the run as `body`. It reads and checks the file with no transaction open,
  two at once and the next a 503. Its reply alone may pass the client's
  ordinary limit, and the dashboard does not forward it.

## When a run has none

A marked capture whose marker or files break a rule above, or whose
`engine.toml` has problems, records its run as usual and adds `no test
observations: <reason>` to the warning line. Reasons are fixed texts that
quote no input: `internal/gatewrite/observe.go` and
`internal/gate/observation.go`. Observations that were built but not kept add
`test observations dropped: <reason>` instead.

## The fixture

`internal/gate/testdata/observations/` is the contract's worked example, for
this repo and for those that write markers: a marker, `engine.toml`, summary
and reports, the expanded payload they give (`payload.jsonl`), and key
vectors.
