# Engine permissions

> **Owns:** who may use control server commands and which records they may reach. **Not here:** shell, network or tool approvals imposed by the harness.

## Start with the repository

An initiative session, a planning conversation, a dispatched planner, a task
executor and a delegated research or planning session can all coordinate ordinary
work in their repository. A different plan, a different initiative or no
initiative makes no difference. Use your own session credential. A troubleshooting
window has no work credential and cannot issue server commands.

Read the target and its latest updates first. Use the current version for edits
and a fresh request key for each write. Reuse that key only for an identical
retry. Tell any session whose work you affected. An operation may still have
a prerequisite, such as a stopped plan, a clean branch or a current preview.

## Which session may act?

| Action | Who may act | Conditions |
| --- | --- | --- |
| Read ordinary cards, threads, files, findings, reviews and timelines | Any work session | Same repository. Private messages, notices and conversation details have additional checks. |
| Create or edit plans, cards, dependencies, priority, initiatives and documents | Any work session | Keep operator choices and agreed overrides. Use open work. |
| Preview or change a plan's delivery | Any work session | Run `engine plan preview`, resolve blockers, then use `engine plan delivery` with the returned version and snapshot. |
| Set repository delivery defaults, gates or other settings | Operator | Affects repository policy. A plan's own delivery remains editable separately. |
| Run or stop plans, stop, move or resume tasks, set waits, retry failed tasks | Any work session | Respect approval, pending questions and human decisions. Give a reason when stopping or moving work. |
| Resume a task held by recovery | Any work session | Use `engine task resume`. Host recovery controls remain privileged. |
| Drop a plan with an open planning conversation | Any work session | The drop closes that conversation, even in another initiative. The rules for dropping work still apply. |
| Drop or reopen work | Any work session | Give a reason when dropping approved work. Respect operator drops and protections against ending your own execution. |
| Transfer a task or change a plan's initiative | Any work session | A transfer across initiatives preserves a recovery hold. Keep operator placements. You cannot relink your own executing plan or relink a plan with an open planning conversation. |
| Delegate, read, stop or retry assignments | Any work session | The server must have delegation enabled. Placement gives no access to private conversation history. |
| Submit state, evidence, checkpoints or merge requests | The responsible execution | A retry of a failed task is shared work. A session cannot retry a failure imposed by the operator. |
| Record a verified plan approval | Any work session | Only the operator decides. Show them the plan and ask to start it. Use `engine plan approve <plan> --quote "<their words>"` only for that plan. The words must be verified, typed in your session after the last plan or card edit. If entry time is unknown, have the operator approve directly. |
| Open or close planning conversations | Any work session | Open one for an unapproved draft linked to an open initiative. Close by plan ID, or omit it to close your own. This grants no access to the conversation. |
| Hold a host quiet | Any work session | For measurements, use `engine host quiet <host> --for <duration> --why <text>` for up to three hours. This affects all repositories on the host. Quiet status shows the reason only to the holder and operator. Keep it suitable for the work thread, where the operator gets a notice. Use `--end` on your own hold. Kept holds last across resumes until closure, including a planning conversation closed by a drop. Other holds end with the attempt. The operator can end any hold. |
| Prepare initiative rounds | Main initiative session | Only for its own initiative. |
| Delete or restore work | Operator | A dispatched planner may delete its own unrun cards. |
| Change pins, API keys, host configuration, unattended settings, overrides or merge approvals | Operator | A session may ask for a decision. A plan approval never approves a merge. |

## Human decisions and private records

Keep operator stops, failures, drops, waits and answers in force. When the
operator just spoke to a session that stopped or dropped work, only the operator
or that session may undo it. An initiative's own main or planning session can
redirect an operator move within that initiative. A task may move itself under
the rules for its own execution. Only the operator can force a move or choose
another harness.

The operator inbox is privileged. Private conversation text, round details,
cleanup notices and session links have narrower visibility than the cards.
Use a shared finding or document to communicate a result. A session may record
a human answer only through the checks for that conversation. Never substitute
another credential.

## Diagnose a refusal

- For a version or snapshot conflict, reread the target and preview again.
- For a workflow blocker, resolve the named condition. An approval needed
  before dispatch does not prevent editing a draft.
- For a permission refusal, check the repository, execution identity and
  protected decision. Ask the operator only for authority you lack.

Use `engine updates <id>` to see who changed an item. The server records
cross-group access, access denials, delegation, planning opens and closes,
quoted approvals, quiet hold changes, task resumes and drops in
`session-access` logs. Look for the attempt, operation, targets and result.
A replay is the receipt of an earlier write. Only a committed request changed
records. The log excludes request text and credentials.

## Server operation index

These are API names. A CLI command may use several. The class is the first
check. Individual commands also check their target, fields and state.
**Read** and **work** are shared in the repository. **Self** requires the
responsible execution. **Narrow** grants only the exceptions described above.
**Privileged** excludes all work sessions and includes internal coordinator
operations. The last two rows identify additional checks and the retry exception.

<!-- LINT.IfChange(session_access) -->

| Class or exception | Operations or effective class |
| --- | --- |
| narrow | approve, delete, host-quiet, host-quiet-end, host-quiet-show |
| privileged | archive-get, archive-list, assignment-claim, assist-close, assist-start, assists, attempt-reconcile, balance-change, balance-show, claim, complete-external, decide, decisions, decisions-seen, deleted, do, fleet-queue, gate-adoption, gate-observations-get, gate-report, gate-runs, gates, host-log, host-move, host-pause, host-resume, host-status, inbox, incident-action, incident-apply, incident-close, incident-escalate, incident-open, incident-progress, incident-round-end, incident-round-start, incident-verify, initiative-close, initiative-list, initiative-reopen, initiative-round, initiative-session-attach, initiative-session-close, initiative-session-open, initiative-session-restart, initiative-settings, initiative-settings-change, merge-approve, outage-report, override, overturn, overview, plan-detail, plan-finish, progress, recovery-hold, recovery-move, recovery-pause, recovery-restart, recovery-status, recovery-unpause, repo-behind, repo-follow-ups, repo-short, report-settings, report-settings-change, resolve, restore, session-view, status, summary, unattended, upgrade |
| read | assignment-get, assignment-list, assignment-show, attempts, change-preview, get, initiative, initiative-brief, initiative-file-get, initiative-file-list, initiative-file-superseded, initiative-finding-get, initiative-load, initiative-measure-list, initiative-outcomes, initiative-page, initiative-search, list, merge-queue, plan-view, review-export, review-metrics, reviews, timeline, timeline-export, timeline-floor, unattended-show, updates |
| self | answered, ask, assignment-checkpoint, assignment-fail, assignment-finish, assignment-resume, assignment-wait, checkpoint, cleaned, final-extend, final-release, final-turn, final-wait, follow-up, gate-observations-submit, gate-submit, initiative-ready, initiative-saved, integrate-request, merge-extend, merge-request, pane-input, review-dispose, review-submit, state, step, task-finish |
| work | assignment-retry, assignment-spawn, assignment-stop, cancel, conversion-preview, create, delivery, drop, edit, initiative-file-put, initiative-file-restore, initiative-file-rm, initiative-file-supersede, initiative-file-unsupersede, initiative-finding, initiative-finding-close, initiative-measure-add, initiative-measure-target, initiative-page-edit, initiative-rules, plan-session-close, plan-session-open, priority, reopen, reply, run, say, stop, task-cancel, task-move, task-resume, task-stop, task-wait |
| Kept session checks | initiative-ready, initiative-saved, pane-input, reply, say, step |
| Retry a failed task | work |

<!-- LINT.ThenChange(../../../../../internal/control/access.go:session_access) -->
