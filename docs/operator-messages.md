# Operator messages

> **Owns:** the principles every message to the operator and every renderer of one follow. **Not here:** the parts' names, limits and notice kinds (`internal/control/parts.go`), questions, holds and the inbox (`operator-inbox.md`), Telegram delivery (`telegram.md`), the dashboard (`dashboard.md`).

- **Every message has parts.** A lead (the question, or what happened), a
  recommendation, a detail (the evidence) and a next step, plus a notice kind,
  whose class says where the operator meets it (`reports.md`, "Stuck"). Only the lead is required.
- **The body is the join of the parts.** A reader that predates the parts
  still sees the whole text, so stored updates are never rewritten.
- **A message without parts renders from its body.** Renderers that derive
  parts use `PartsOf`: its first paragraph, cut at a word, is the lead and
  the rest is the detail.
- **Nothing is cut mid-text, only folded.** A renderer shows the lead,
  recommendation and next step, and folds the detail. Only a message past
  the whole-message limit is cut, with a pointer to the full text.
- **What interrupts needs the operator.** Any other message is routine and
  off by default (`notifications.md`).
- **One decision per question.** A question asks one thing, with choices
  short enough to read on a button.
- **Authors get words, the server enforces characters.** The skills give
  word limits; the server refuses a part over its character limit, naming
  the fix. The coordinator's own notices are not refused; they fold. Their lead
  is the one sentence the operator acts on; raw errors, output and lists go
  in the detail, a command to run in the next step.
- **A button counts only where engine put it.** It names a record by its ID, and
  a tap is checked against the message recorded with it. A message that no
  longer stands loses its buttons.
- **What outlives a message has its own.** A session started from an alert is
  followed, reached and closed in a separate message, which says its state and
  why it waits or failed (`assist-sessions.md`).
