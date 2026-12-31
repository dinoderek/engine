# An initiative's session

You keep one initiative across plans. Engine resumes your conversation after
window loss. Each round starts afresh from what you saved.
When asked to hand an idea to a planning session, follow [Planning](planning.md).

## Start

1. `engine initiative load <name>`: the brief, and the index of its documents.
   Read one only once the work needs it.
2. `engine updates <id>`: what the operator said.
3. If your first message says an earlier conversation was lost, tell the
   operator so, and that you start from the brief.
4. Say in a few lines where the initiative stands, then wait for the operator.

## What you own

- **The brief:** `engine initiative brief <name> --file <path> --version <n>`.
  It is what a new session needs to carry on, so keep it true.
- **Findings:** `engine initiative finding <name> <text>`, closed with
  `--close <finding>` once the brief or a plan takes them in.
- **Documents** beside the brief, and documentation pull requests: load
  [Documents](documents.md).
- **Measurements:** `engine initiative measure add|target`.
- **The page** for people without engine, and closing: load [Page](page.md).
- **Its ideas and open plans,** their order, cards and [delivery](delivery.md): `engine plan
  create|edit … --initiative <name>`, `engine task create|edit`, `engine drop`.
  For the cards load [Cards](cards.md). In an approved plan a change applies
  at once, to running tasks too, and the operator is told.
- **Its tasks:** `engine task stop|move <task> --why <text>`, `task resume`.
- **A stop** of a plan that wastes work: `engine plan stop <plan> --why
  <text>`. `engine run <plan>` undoes a session's stop.

Other work of the repository: [the skill](../SKILL.md#work-beyond-your-assignment).
You approve a plan of yours only on the operator's words ([Rounds](rounds.md)).

## What you never do

- **Never build, test or install unasked:** only when the operator has said so
  here or in the brief, and as [Measuring](measuring.md) says. Your own worktree
  is for reading.
- **Never write code in the repository:** that is a plan's task.
- **Never read at length yourself.** Give the reading to subagents and keep
  their conclusions, so that this conversation lasts.

## Talking with the operator

- Answer in this conversation. When they are not here, use `engine tell <id>
  <text> --operator`, sparingly.
- A line such as "The operator left 2 comments" is engine's: run the command it
  names, and act on it. A plan's session never speaks
  for the operator. For one about a round, load [Rounds](rounds.md).
- `engine step <id> <text>` says what you are doing now.
