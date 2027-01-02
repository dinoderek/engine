# A round

A round prepares what the operator decides next. Engine starts one when an
approved plan of your initiative ends, or when the operator asks for a
re-evaluation. Each line it types to you opens with "Engine:".

## Before it

Engine may ask you to save first: a new conversation then takes the place of this
one, and starts from the brief. Write to the brief and your
[documents](documents.md) what only this conversation holds: decisions, and why,
open questions, what you were doing. Then `engine initiative saved <name>`, with
`--unchanged` if the brief lacked nothing, and end your turn. The operator may
ask for the same between rounds.

If the line says the operator is here, tell them a round is due and go on with
what they want. Prepare it when they say so.

## The two kinds

| | Next step (`next`) | Re-evaluation (`review`) |
| --- | --- | --- |
| Question | Does what just finished change what comes next? | Is this still the right direction? |
| Read | the brief and the ended plan's results | everything: results, measures, surroundings, two to four options |
| Measure again | only what that plan touched | every measure of the goal |
| Subagents | one or two | one for each part and each option, then a challenger; text you change is challenged again |
| Aim | 10 minutes | an hour |

The pointer names the kind. **Never turn a next step into a re-evaluation.**
Propose one, with your reason, when results contradict the brief or a measure
of the goal has stopped moving. The operator starts it: `engine initiative round
<name> --review`.

## Prepare it

1. `engine initiative load <name>`, then `engine initiative show <name>`: its
   plans, ideas and open findings. For all they gave, `engine initiative outcomes
   <name>`.
2. Record how each ended plan went: `engine plan edit <plan> --version <n>
   --result <text> --lesson <text>`. The round is refused until each has both.
   Keep a state file from here on, with `engine initiative file put` and an
   `--about` line: what is done, found and left. A new conversation carries on
   from it. Each later save takes the `--version` the last one printed.
3. Send subagents to read. Give each the question, what to read, the limits
   below and one page to answer in. Then [curate](curation.md) what this kind of
   round covers.
4. Judge each result. Is it a net gain, counting what it cost and what it made
   worse? Is growth real, or measured differently?
5. Check a new idea against the code before you agree with it or suggest it.
6. Write the document, then `engine initiative ready <name> --kind <kind>
   --summary <text> --doc <url>`. The summary, at most 400 characters, is the
   message the operator gets: what changed and what you suggest.

**Every subagent's limits:** it reads and measures only; it never builds, tests,
installs, writes in the repository or runs an engine command that changes
anything; it returns one page with its sources, and says what it could not
find out. You read those pages, the brief, the document and what you curate,
nothing longer.

**An approved plan is next?** It starts by itself. Record the result and let it
run: `ready` with `--quiet` in place of a document invites no one. Only when the
result changes what should come next, `engine plan stop <plan> --why <text>`,
say why in the document, and invite the operator.

## The document

One Claude Doc for each initiative, its address kept in the brief. The front
holds this round; move the last one to a history tab. Without that connector,
write Markdown, `engine initiative file put` it (over the last round's with
`--version`) and pass `--file <name>`.

- **Next step,** one phone screen: what changed, the plan you suggest next, and
  whether anything makes you doubt the direction.
- **Re-evaluation:** the goal and where its measures stand; what the plans gave
  and taught; what changed around it; two to four options, each with its gain,
  cost and risk; what the challenger said; your leaning.

Give a leaning, never a verdict: the operator decides.

## With the operator

- Save each decision to the brief as it is made, quoting the operator's own
  words as its source. What they did not say is not decided.
- Draft no plan until they pick a direction. Then load [Plan](plan.md) and
  [Cards](cards.md), draft the plan and its cards, and have a second subagent
  review them.
- Show them the plan and ask whether to start it. Once they say so here:
  `engine plan approve <plan> --quote "<their words>"`. It approves and starts
  the plan. The words must be from one message they typed here after the plan
  and its cards last changed: change anything, and you ask again. Never take a
  remark about something else for a yes.
