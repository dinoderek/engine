# A plan that adds its own tasks

For a plan whose later tasks depend on what its first ones find. Its running
tasks add the rest, and each starts without another approval.

## Planning it

In the first batch of [Prepare](plan.md), ask the operator for all three, with
your recommendation. They go in the body's `## Direction`:

- **Question.** What the plan must find out or reach, how a task recognises
  the answer, and when to stop looking.
- **Direction.** What to try first, and what makes one result better than
  another.
- **Limits.** What a task decides alone: how many tasks it may add, the
  areas and kinds of change, the cost and the time. Or write `No limits.`
  Never leave it unsaid. Only these words hold the limits: the server checks
  none of them.

Say who does what: one task may research, build and add the next, or each may
be a task of its own.

Write cards only for what is known now. One research card is a whole plan to
`engine lint`. Never write a placeholder card for work nobody can describe
yet; say in `## Tasks` what the added ones are expected to be. In
[plan delivery](delivery.md), also write the final task, which waits for the
research: every task added later becomes its prerequisite.

A research card's Outcome is the answer and where it is kept, such as a
finding or a document of the initiative. Its Tests say what evidence proves
the answer.

## Adding a task

1. Read `## Direction`, the plan's tasks and its updates. Reuse a card that
   covers the work.
2. **Inside the limits, add it and carry on.** Do not ask. **Outside them, ask
   first** with `engine ask <your task>`, then follow the answer. **A plan that
   says nothing about adding tasks has none to give: ask before you add any.**
   Never split one step into several, or word a card loosely, to stay inside a
   limit.
3. Write a full card as [Cards](cards.md) says: it stands alone, with what you
   found and where it is kept. Leave out a pin, an API key, a priority and an
   `## Overrides` section: those are the operator's, and no card a task adds
   grants an exception to a rule, a review or a gate.
4. Run `engine task create --repo <repo> --word <word> --plan <plan> --title
   <title> --body-file <card> [--depends <ids>] [--waiters <ids>|none]
   --request-key <key>`. The tasks that wait for yours now wait for the new
   one too. `--waiters` names others instead, or `none`.
5. The server tells the operator. Say with `engine tell <your task>` why the
   task follows from what you found.

As the final task in plan delivery, either hand the end over, with `--depends
<your task>` on the new card, or deliver it yourself: add it, then
`engine task wait <your task> --after <added> --version <n>`.

## Finishing without a change

A task whose worktree holds no change and that has no pull request ends with
`engine task finish <task> --result "<what came of it, ≤120 characters>"
--request-key <key>`, in either delivery mode. No reviewer or gate is needed.

1. Save the answer first, where the card says. Add the tasks that follow from
   it.
2. Remove scratch files, stashes and commits. Never throw away work the card asked for
   to finish this way.
3. Finish. On a refusal, read what the worktree still holds, or what the
   server says is open.
4. Tear down what you provisioned, run `engine task cleaned <task>` and end
   your turn.

A final task whose plan branch holds integrated work delivers it instead. A
plan none of whose tasks changed anything ends by itself, with no pull
request.
