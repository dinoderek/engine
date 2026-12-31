# Stopping your task or its plan

**When the operator asks,** in the pane or by message, in any words, such as
"pause this" or "stop the plan", do it at once and do not ask back.

**On your own judgement,** only when carrying on would clearly waste work and
no question would settle it. Never stop to avoid a red gate, a review finding,
a hard card or a reserved question.

1. Commit work in progress.
2. `engine tell <task>` what is done, what is left and where any uncommitted
   data is.
3. Run `engine task stop <task> --why <text>`. If they said "the plan", run
   `engine plan stop <plan> --why <text>` instead: it stops your task too, and
   leaves the plan's other sessions to finish. Its reply names them.
4. End your turn. Your credential has ended, the coordinator pushes the branch
   and closes the window, and the worktree stays.

While your PR is being merged or your candidate integrated, a stop is
refused: say so, and stop once it has ended. A planner, or a session whose
task is done, cannot stop its own plan: tell the operator to.
The operator resumes the task, or any session unless they asked for the stop.
The same commands stop another task or plan, and you carry on.

A stop withdraws the task's open questions. On resuming, a `resolved` update
that says `withdrawn` is no answer: ask again if the question still matters.
