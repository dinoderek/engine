# Dashboard writes

> **Owns:** what `engine ui` accepts from a browser: `--host`, the Origin check, the write routes, request keys and the page's write helper; the Inbox tab and plan and task control built on them. **Not here:** the reads, the stale marking and the session view (`dashboard.md`), the operations the writes become (`control-server.md`, `operator-inbox.md`).

## Reaching it

`--listen` stays loopback, port 7332 by default. Unless `--local`, the process also listens on that port of each of the node's own addresses that `tailscale status --json` reports, inside `100.64.0.0/10` or `fd7a:115c:a1e0::/48`, and admits a `Host` naming one of them or the node's full MagicDNS name (`internal/ui/tailnet.go`). It never scans interfaces, where a carrier or VPN may use the same range, and never admits the bare first label, which another resolver could point anywhere. Without the CLI (on `PATH`, else the macOS app's), off the tailnet, or with no address it can listen on, it serves loopback alone and says why. `--host <name>` also admits requests whose `Host` is that DNS name, on any port, so a proxy can pass the dashboard's traffic on. Any other `Host` is `421`, which defeats DNS rebinding.

There is no identity check: reaching the port is operator access, for a local user and for anyone on the tailnet whose access controls let them reach the machine. The operator credential never reaches the browser, and the CSP keeps `default-src 'self'`.

The process is stateless, so any number may run against one server. The proxy must pass the `Host` header through unchanged: the Origin check compares against it.

## Which writes

A write is a `POST` of one JSON object, at most 64 KiB, with only the fields its route lists. Every body carries `key`. Anything else is refused before the control server is called: another method, a non-JSON body, an unknown or missing field, an oversized body, a malformed id or update number, an id of the wrong kind for the route.

| Route | Fields besides `key` | Control operation |
| --- | --- | --- |
| `/api/updates/{n}/resolve` | `choice?`, `note?` | `resolve` |
| `/api/updates/{n}/overturn` | `body` | `overturn` (`unattended.md`) |
| `/api/updates/{n}/reply` | `body` | `reply` |
| `/api/balance` | `version`, `balance` | `balance-change` |
| `/api/report-settings` | `settings`: only those changed | `report-settings-change` |
| `/api/items/{id}/priority` | `version`, `priority` | `priority` |
| `/api/items/{id}/say` | `body` | `say`, as `engine tell` |
| `/api/initiatives/{id}/say` | `body` | `say`: its session is woken (`initiative-sessions.md`) |
| `/api/items/{id}/drop` | `version`, `why?` | `drop` (`changing-work.md`) |
| `/api/items/{id}/delete` | `version` | `delete` |
| `/api/items/{id}/reopen`, `/restore` | none | `reopen`, `restore` |
| `/api/plans/{id}/approve` | `version` | `approve` |
| `/api/plans/{id}/run`, `/stop` | none | `run`, `stop` |
| `/api/tasks/{id}/stop`, `/resume` | none | `task-stop`, `task-resume` |
| `/api/tasks/{id}/move` | `host?`, `harness?` | `task-move`, never confirmed |
| `/api/tasks/{id}/retry` | `version` | `state` to `todo` |
| `/api/tasks/{id}/complete-external` | `version`, `pr` | `complete-external` |

Writes have their own allowlist (`writeOps` in `internal/ui/writes.go`), apart from the reads'. Resolve needs a `choice` or a `note`. `choice` is an index into the question's choices: the process reads the updates from the question on, finds it, and sends the choice's text, a newline, then the note. The read lists a resolved question too, so a resend of an applied resolve replays; one resolved elsewhere gets the server's `409`. `version` is the one the page read; a stale one is the server's 409.

## Origin and content type

The `Origin` must be `http` or `https` with no path and the same host and port as the request's `Host`. A missing, opaque (`null`) or foreign `Origin` is `403`; a body that is not `application/json` is `415`. This, with the host check, stops a page on another site from writing through the operator's browser.

## Request keys

The server applies a key once: a resend with the same key and body returns the first result, and the same key with another body is `409`. The page's helper (`internal/ui/static/writes.js`) makes one key when a form opens, with `crypto.randomUUID()`, or from `crypto.getRandomValues()` where the page is not a secure context, as over plain http by its `--host` name, and resends it after no answer or a 5xx. A 2xx or 4xx ends the attempt and the next send makes a new key. The control server's status and reason pass through for `400`, `404` and `409`; a server or transport failure is `502`, with the server's message for a server error and no reason.

## Backend balance

In Sessions, **Backend balance** shows the fixed weights and any temporary
override with its expiry. **Fixed** saves without an expiry, **Temporary** for
a number of hours. A zero weight excludes that
backend from automatic placement. **End temporary override** applies the
current fixed weights immediately. **Use hosts.toml weights** resets the
fixed layer.

```sh
engine balance show
engine balance set claude=2 codex=1
engine balance set codex=1 --for 12h
engine balance clear
engine balance reset
```

Temporary weights take precedence until the server clock reaches the expiry.
Both layers survive a server restart. Editing the fixed weights during an
override takes effect once it ends. A layer naming a removed backend stays
visible and can be cleared. Placement uses the next valid layer. Runtime
weights also apply to unpinned
planners. Explicit task, plan, move and API-key choices keep their backend.
Each placement decision uses the active weights. For card pin decisions, load [control server](control-server.md).

## Inbox

`GET /api/inbox` (`internal/ui/inbox.go`) adds no control operation. It reads `overview`, which holds the titles, repositories, pull requests and each session's latest line its cards need; `GET /api/overview` returns that inbox, the sessions and the plan list as one envelope each, which is what a page refresh asks for. An inbox of 200 questions or more, or a server without `overview`, is read as `inbox` pages after a cursor, 200 updates a page until a short one, then `list` and `session-view`; without `overview` it shows no stuck work. It goes through the snapshot cache like the read views: a failed read returns the last inbox marked stale. Cards list open questions, oldest first, then stuck work (`reports.md`), longest first, across repositories; an entry a question covers has no card of its own. A plan question a task's session asked takes that session's pull request and latest line. A fleet question's card is titled by its host (`host`) and opens no item; its choices resolve it like any other. Only an absolute http or https pull request URL becomes a link; bodies are text.

The Inbox tab is the first and the default page (`internal/ui/static/inbox.js`). It shows the cards of coordinated plans, those about no plan and all stuck work until the operator filters by plan state, task state, plan, kind or task (`internal/ui/static/filters.js`); the filters live in the hash. A card's task ID shows only that task's cards. A filtered-out card stays, hidden, so its note survives, and the tab says how many are hidden. A choice button resolves with that choice and the note; Answer sends the note alone; Reply and Say go to their routes. A stuck card opens its item, copies the next command and has Say; it leaves by itself, with its note, once the item is no longer stuck. Over plain http, with no clipboard, the command is selected instead. A refresh keeps the cards on screen, so typing and focus stay.

- A 409 keeps the typed text, shows the server's message and reloads. A question the server no longer lists stays, marked, until dismissed.
- A note is a draft in `localStorage`, `engine.draft.<card>`, from the first keystroke until it is sent; an initiative's comment is one too, `engine.comment.<id>`. A fresh read drops the drafts of cards it no longer lists.
- The app badge, where the browser has one, counts the cards.
- `/manifest.webmanifest` and its icons let a phone install the page; it starts on the Inbox.

Below 800px every view is one column with no page-level horizontal scroll, and every control is at least 44px by 44px. A link inside a description or message is 44px tall and as wide as its text.

## Control

The plan view offers the writes an item's state allows: the plan's at the end of its title line, each task's in its row. The item panel offers them only for an item the plan view is not showing, so none appears twice. The process decides which (`internal/ui/control.go`) and sends them as `actions`, with the item's `version`, on the plan view and an item read; the page offers exactly those and works out no state rule. The server decides; a refusal shows its message.

| Action | Offered when |
| --- | --- |
| `approve` | the plan is in `prepare` |
| `run` | the plan is approved, not done, dropped or to be dropped, and not coordinating |
| `stop` | the plan is coordinating, or waits on others to start, and is not to be dropped |
| `task-stop` | the task is `running`, `in-review` or `needs-human`, and its attempt has started or is a refused dispatch (`control-server.md`) |
| `move` | as `task-stop`, for a refused dispatch only |
| `resume` | the task is held |
| `retry` | the task is `failed` |
| `complete-external` | the task is `todo` or `failed` with no unended attempt |
| `drop` | the item is not done, dropped or deleted, no drop of it waits, and it is no one-shot whose work merged |
| `delete` | the item is not done, deleted or to be deleted, and holds no merged or integrated work; one synced onto its plan's branch is offered, then refused |
| `reopen` | the item is dropped, or its drop waits; not a task whose plan is dropped or done; refused where `changing-work.md` says |
| `restore` | the item is deleted; not a task deleted with its plan |

An item read finds an unfinished task's attempt through `attempts`: its state does not say whether that ended or its dispatch was refused. A task row and an item show a refused dispatch's `status` line in place of its state.

Approve, plan stop, task stop, move, retry, complete-external, drop and delete open a confirmation sheet first (`internal/ui/static/control.js`): it names the item, its state and the effect, and sends nothing until confirmed. Complete-external, labelled "Mark done", also asks for the pull request URL; move takes an optional host and harness, an empty one left out. Run, resume, reopen and restore go straight through. The sheet sends, for every route that takes one, the version the page read when it opened, so an edit meanwhile is a 409. Cancel and Escape wait while a confirmation is in flight.

- A `409` closes the sheet, refreshes the plan view and item, and says what changed: the item's new state, or that someone else changed it. A `400` keeps the sheet and the typed text. No answer, or a server error, keeps the sheet and resends the same request key with the text locked; the page keeps a key only for the version of the item it was made on, so a changed item never replays an old result.
- A result stays beside the item's buttons across refreshes.
- On a phone the sheet rises from the bottom edge, within the viewport, with 44px targets; the plan table shows each task's actions on its own line.

### Drop, delete and their undo

The sheet lists the sessions the change stops, the pull request it closes and what will wait. `GET /api/items/{id}/preview?change=drop|delete` reads that from the server's `change-preview`, which refuses what the change would; until it answers, nothing can be confirmed.

The write returns `changes`, and `undo` for a drop or delete. **Undo** sends whichever of `reopen` and `restore` the item then offers. The item may be gone, so the reply shows at the foot of every view (`internal/ui/static/changes.js`), until dismissed or replaced.
