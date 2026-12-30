# Troubleshooting sessions

> **Owns:** the attended session engine opens beside a problem that needs the operator: its record and life, and how it is started, reached and closed from Telegram. **Not here:** the loop, host ops and window it shares with an initiative's session (`initiative-sessions.md`), other Telegram messages (`telegram.md`), what an alert groups (`notifications.md`).

A helper (`control.Assist`) is an attended session beside one thing that needs
the operator (`Intervention`: an alert, a question, or a host recovery gave up
on). The operator's `assist-start` op opens one, `assist-close` ends it, and
`assists` lists both. The loop of the kept sessions (`initiative-sessions.md`)
runs it through the same ops, on a separate record, and never resumes, types to
or replaces it.

- **Isolated:** its own window, worktree and conversation, named `assist-<id>`.
  It is no attempt, and its credential is one the server does not know: engine
  commands there are refused, and never fall back to the operator's.
- **One for each generation,** which tells a problem from its return.
  When the problem ends, what is not open stops; an open one stays.
- **Placed** on the affected host if it can take it, else the freest. It never
  probes a usage limit, and holds a slot until idle for `AssistPark`. Neither it
  nor a dispatch takes a slot taken since its fleet was read.
- **An unanswered launch** is asked for again in the same words for `AssistTry`.
  Its host is given up, or the end recorded, `AssistSettle` later: a late window
  would be nobody's.
- **Closed** by the operator, when its window ends, or after `AssistIdleLimit`
  idle and clean. A worktree with work in it is kept, and the operator told.
  Off `hosts.toml`, a close checks nothing.
- **Its kickoff** is clipped, redacted facts marked as data. It fits a tmux
  command: keep the bounds in `assist_kickoff.go`.

## From Telegram

An alert, and a question that needs an answer, has a **Start remote session**
button while its problem stands and has a repository to work in. A question
about a host offers help with the refused starts it covers, else with the host's
incident. The watcher's messages have no button: with the server down nothing
could open a session. Nor has the message of a problem that only waits on
another: the button is on the cause's.

- **A start button counts on one message, for one generation.** `telegram_starts`
  records both. A tap elsewhere, or with other data, is told that the button is
  out of date. Button data holds only a generation's or a helper's ID, never a
  host, a command or text. The server checks again that the problem stands, at
  the tap and before a host is asked.
- **The helper has a message of its own** (`telegram_assists`), silent, with the
  link and **Close session**. So an answered question or an edited alert loses
  its start button and takes no control of the helper away. Each pass edits
  it to the helper's state, until it says that the helper ended. A change of
  what a helper can be in needs its words in `helperMessage`.
- **A tap is repeated safely:** its request key comes from the callback's ID.
  Another tap while the helper is open finds the same one. It sends the
  helper's message again if the operator deleted it, and so does `/status`.
- **The link is the adapter's,** and only HTTPS. Without one the message gives
  the session's name in the harness's apps and the command for its window.
- **A tap asks for the helper only.** It answers no question and changes no
  task; closing keeps a worktree that holds work, and says where.
