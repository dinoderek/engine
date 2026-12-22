# Gate observations

> **Owns:** the optional marker by which a gate asks for its JUnit cases to be observed one by one, the keys and payload that result, their limits, and why a run has none. **Not here:** the gate record, `engine.toml` and the capture that carries the marker (`gate-records.md`).

A gate record folds equal test names into one row and drops the fastest rows
to fit. Observations keep every `testcase` element of the run's JUnit XML
reports, without its text. They are read in the record's own pass over the
reports, before it folds anything, and never change the record.

`engine gate record --capture` builds the payload in memory once the capture
is verified. Nothing sends or stores it yet.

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

## When a run has none

A marked capture whose marker or files break a rule above, or whose
`engine.toml` has problems, records its run as usual and adds `no test
observations: <reason>` to the warning line. Reasons are fixed texts that
quote no input: `internal/gatewrite/observe.go` and
`internal/gate/observation.go`.

## The fixture

`internal/gate/testdata/observations/` is the contract's worked example, for
this repo and for those that write markers: a marker, `engine.toml`, summary
and reports, the expanded payload they give (`payload.jsonl`), and key
vectors.
