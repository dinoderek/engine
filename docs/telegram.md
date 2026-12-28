> **Owns:** Telegram operator alerts, one-tap answers, commands, scheduled and pinned reports, bot pairing and the server watcher's messages. **Not here:** what the reports hold and their settings (`reports.md`), the operator inbox and question records (`operator-inbox.md`), dashboard access (`dashboard.md`), host setup (`operator-setup.md`).

# Telegram

`engine serve` runs one Telegram integration beside the coordinator, even with no
UI running. It uses outbound HTTPS only. Keep one server polling a bot; neither
`engine ui` nor a worker polls it. Without both a configured chat and a token file,
it starts no Telegram work. Invalid configuration or credentials log a failure
and leave the server running.

## Pair on the server's host

1. Create a bot with Telegram's BotFather. Put its token alone in
   `~/.config/engine/telegram-token`, a regular file readable only by its owner
   (`chmod 600`). The token follows the operator credential's validation rules.
2. Keep `engine serve` stopped while pairing. Run `engine setup telegram` on
   that host, send exactly one message to the bot in your private chat, then
   press Enter in the command.
3. Check the displayed sender, username, user ID and chat ID. Enter `y` to
   confirm; any other answer or end of input leaves configuration unchanged.
   Confirmation adds `[telegram] chat = <id>` to
   `~/.config/engine/config.toml`, preserving its other settings. Pairing refuses
   to replace an existing chat. With no message, multiple pending messages or a
   group chat, setup writes nothing and explains the problem.
4. For dashboard links, optionally add `dashboard_url = "https://dashboard.example"`
   under `[telegram]` in that file. Use the published dashboard origin, including
   its scheme and any port, as the phone reaches it. For the tailnet proxy and
   `--host`, load `dashboard-writes.md`. With no URL, alerts and choice answers
   still work, links are omitted, and the server logs how to configure them.
5. Start `engine serve`. It sends the questions already open, an alert for
   each stuck item and a message for each running plan, and nothing on plans
   that were over before Telegram first saw them. To disable Telegram, remove the chat setting or token
   file and restart the server. To pair a replacement chat, remove the chat
   setting first and repeat setup.

Only the server and the Mac's watcher hold the token. Question text and why an
item is stuck go to Telegram, so choose a bot and private chat you control.

## Alerts and answers

Telegram sends open questions, stuck work, how plans go, reports and an
initiative's rounds (`initiative-sessions.md`). Notices, agents' messages to
the operator and a host's log never go there (`operator-inbox.md`). Messages are HTML, each opening with a one-line
header: icon, kind, item or host, title. When changing what a message shows,
folds or cuts, load `operator-messages.md`. Every value is escaped; when
Telegram refuses a message's HTML, the same message is sent again as plain
text. Every send and edit turns link previews off.
Each open question gets its own audible message, with the configured dashboard
link when present. Each choice gets a button with the choice's text: the recommendation
is styled `success`, and a coordinator choice that stops or moves work
`danger`. An unreachable host's question has three: wait (recommended), move
its tasks, stop them. A usage limit's has two: wait for the reset, and the
move. Questions without
choices can be answered through the CLI or session. Links use `dashboard_url`
exactly; it accepts an HTTP(S) origin without credentials, a path other than
`/`, a query or a fragment. The API address never determines the dashboard link.

A tap is accepted only from the configured chat and the question's recorded bot
message. It resolves with the choice's exact text. A callback's request key is
stable, so redelivery records the answer once. The message loses its buttons and
shows the answer; a question settled elsewhere shows “Already answered” when
tapped, or “Withdrawn” and why if its task was stopped. A question answered through another surface is also edited to show its
answer.

**Plans.** Each plan or one-shot has one silent message from when it starts,
edited whenever what it shows changes: finished tasks with their result lines,
running tasks with their host, and how many are left. When it
completes, a new, audible message lists its tasks and results. A dropped
plan only has its message edited. The setting `plan_messages` (`reports.md`)
replaces the plan's message with one silent message for each task's start and
finish (`task`), or with nothing (`off`); completions are sent in every mode.
A live message is left as it is while the mode is not `plan`, and edited again
once it is. A message that nears Telegram's limit drops its oldest finished
tasks, as a count.

**Quiet hours.** In the setting `quiet`'s span every message is still sent, but
silently, and scheduled reports wait for its end. The watcher (below) does not
read it.

**Stuck work.** One audible message goes out when an item becomes stuck
(`reports.md`), naming why and the command to run. The message is edited,
silently, when why changes and when it clears. An item that is stuck again for
the same reason within 30 minutes of clearing sends nothing until then. An
entry that a question covers sends nothing either: the question's message
tells it, silently if the item's alert has rung. An alert after you chose to
wait is silent too.

## Reports

Everything here is silent, and in the server host's time zone.

**Commands.** `/status`, `/progress` (the last 24 hours) and `/progress 12h`
(or `90m`, `7d`; at most 31 days) answer with the reports of `reports.md`; any
other command gets the list. Buttons refresh the message, switch its period
and open the dashboard. Refresh keeps the length of time, ending now. Under a
report that holds decisions the buttons send a new message, so none is lost.
Commands and taps count from the configured chat alone; anything else gets no
reply. Other text is ignored, and never answers a question. The server
registers the commands with the bot when it starts.

Reports are built apart from scans and polling, so a slow one delays no alert
or answer. A long one drops, in order, steps or results, sessions or tasks,
names or events, plans and last the slot rows, and says where it is whole.
Telegram refuses a button to an address it cannot resolve, such as a bare host
name: the address then goes in the text.

**Pinned status.** With `pinned_status` on, one message stays pinned and is
edited when the status changes, at most once a minute; its ages alone update
every five minutes. If the operator deletes it, a new one replaces it. Turning
the setting off unpins it. An initiative's waiting round has its own part.
Just after a start, a status waits up to two
minutes for the first read of the hosts.

**Schedules.** Each time in `progress_times` sends one report on the time since
the last, and each in `status_times` one status. One with nothing to tell is
skipped. Times missed while the server was down, or in quiet hours, make one
report over the whole gap. A new time already past that day waits for tomorrow.

**Decisions taken for you.** The day's first scheduled progress report ends
with the decisions (`unattended.md`) recorded since they were last sent: number,
item, question, choice, who decided and the cost to undo, newest first, and how
to overturn one. They go in a message of their own when they do not fit, when
the report has nothing else to tell, or at 09:00 when no progress report is
scheduled. The first reaches a day back. Overturned decisions are left out, as are
review rulings, which their tasks send. Decisions that do not fit their own
message are counted. A scheduled report leaves decisions out of its events; one
asked for lists them. Reserved questions alert at once.

## Pace

Delivery scans run every five seconds. Callback polling waits up to twenty
seconds, independently of scans and coordinator passes. Failed requests retry
with exponential backoff capped at one minute; Telegram's longer retry delay is
respected. Errors are logged without the token. Telegram failures never hold a
coordinator pass or an API write across a network request.

## Delivery state

The server database migrates on open to include a delivery table and polling
state. Pending entries are recorded before sending; successful sends record the
bot's message ID. The highest recorded update is the delivery cursor. Pending
entries remain eligible regardless of that cursor; an entry settled before its
send succeeds is retired, as is, with no edit, any entry that is no question.
Poll offsets persist too. Stuck alerts, by item and reason, and rounds have tables of
their own, holding the message, its text and when it cleared.

Followed plans have a table too. A plan's row is written when a scan first
finds it running and dropped once its end is told. It holds the plan's message
and which tasks' starts and finishes need telling no more. A plan that is over
and has no row is never told, so the first scan is silent on every plan over
by then. A plan message the operator deleted is sent again once, at the next
change; if that one is deleted too, none follows.

Backups include these tables; when changing storage or backups, load
`control-server.md`.

A scheduled report and the decisions are sent at most once. Their state
(`marks`) is saved before the send, and restored for a retry only when Telegram
refused it or was never reached. After a 5xx, a lost reply or a restart
mid-send neither is repeated: the next report covers that time too, and the
next decisions say some may be missing. The pinned message's ID is a mark as
well, so a restart edits the same one.

A normal restart neither resends recorded deliveries nor skips pending entries.
Every other delivery is at least once: if Telegram accepted a send but its response or the
local commit is lost, retrying can produce a duplicate alert. The Bot API has no
send idempotency key. This narrow failure window affects notifications;
question resolution remains exactly once through server request keys. Message
edits retry independently, so an uneditable old message cannot block later alerts
or answers. Presentation intent persists before callback polling advances.

## The watcher

The server cannot report its own death, so `engine watch --chat <id>` runs
outside it, on the Mac. Local `engine setup` on the Mac installs it as the
launchd agent `com.github.dinoderek.engine.watch`, once another host records
the server's `services` and Telegram is paired there. Setup copies that
host's chat into the agent's arguments and its bot token to
`~/.config/engine/watch-telegram-token` (mode 600), and never prints it.
Rerun setup after re-pairing or updating engine, which reloads the agent.

Every minute the watcher makes one authenticated call through the operator's
client, bounded at 30 seconds, so a listener whose commands hang counts as
down. Two failures in a row send one audible message, "Engine server
down", with `<host>`, since when, and the commands `engine server status` and
`engine server restart`, in the alerts' HTML header style. More failures send nothing more; the first
answer after that sends one "answers again" message. A message that fails to
send is retried on the next call. A failure more than two minutes after the
last one starts a new streak, as after the Mac sleeps. An `engine upgrade`
that keeps the server stopped for over a minute sends both messages too.

Outside legacy recovery it also recovers the outage (`recovery-classes.md`,
"Server"), sending, besides the two messages: "Engine server unit started"
when it starts the failed unit; in `advise`, "recovery recommends a start";
and at most one "recovery escalated" per outage, saying why. Each is retried
like the others.

It only sends, with no buttons: polling the bot would take the answers meant
for the server's own questions. Its streak and recovery live in
`~/.local/share/engine/watch.json`, so a restart of the watcher neither
repeats an alert or a start nor forgets a failure; its errors go to
`~/.local/share/engine/watch.log`.
