# Moving your task to another host

**When the work needs another host,** or the operator asks for one, move
yourself. Never ask the operator to run the move, or whether you may: they are
told, and can undo it. The work needs another host when this one lacks a
capability, tool or system the card depends on and that host has it. Never move
to avoid a red gate, a review finding, a busy host or a usage limit.

`~/.config/engine/hosts.toml` lists the hosts and their capabilities, and
`~/.config/engine/host` names yours.

1. Commit everything and push your branch. Uncommitted work stays behind.
2. `engine tell <task>` what is done, what is left and what to do there first.
   The next session starts from this and the branch, not your conversation.
3. Run `engine task move <task> --host <host> --why <text>`.
4. End your turn. Your credential has ended, the coordinator closes the window,
   and a new session resumes the task there once a slot is free.

A refusal changes nothing, and you keep working. It says why: an open question
to settle first, a merge or integration to wait for, or a host that cannot take
the task. Moving back to a host the task ran on, or on after the operator or another
session moved it, needs the operator's word since that move: ask with `--reserved hands`, then move
yourself. Only the operator changes the harness.

Another task moves by the same command, `--host` optional, while you carry on.
