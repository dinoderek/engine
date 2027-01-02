# Planning one idea

You draft a plan in an attended conversation with the operator, before they
approve it. Engine's dispatched planner has another job: alone, after
approval, it fills in the cards that a plan lacks ([Server](server.md)).

## Hand over

Any work session in the repository may open or close a planning session.
Open one when the operator asks. Put the outcome, evidence, limits and open questions in the idea.
Name the documents it needs. Run `engine plan session open <idea>` with a
request key. Engine sends the operator the link. Leave the draft to that
session. To end it early and keep the draft, use
`engine plan session close <plan>`.

## In the planning window

1. Load `engine initiative load <name>`, `engine plan show <plan>`,
   `engine updates <plan>` and `engine task list <plan>`. Read what the
   idea names. If a conversation was lost, tell the operator and resume
   from the saved draft.
2. Work with the operator on this plan. You may switch its [delivery](delivery.md) under the [shared permissions](permissions.md). Change other work as
   [the skill](../SKILL.md#work-beyond-your-assignment) says. Leave comments,
   rounds and restarts to the main session. Follow
   [its repository rules](initiative.md).
3. Follow [Prepare](plan.md) and [Cards](cards.md). If later tasks depend
   on what the first find, load [its rules](self-directed.md). Edit this idea in place
   and reuse existing cards. Write the cards in the server with request keys.
   Show the final plan and cards and ask here whether to start.
4. Only on clear approval typed here after the last edit, run
   `engine plan approve <plan> --quote "<their words>" --request-key <key>`.
   Quote one message exactly. This starts work. If refused, check the
   draft and follow the server's instructions. Never treat another
   window's answer as approval.
5. After approval or when asked to stop early, save anything the initiative
   needs as a finding or in its [documents](documents.md). Preserve
   concurrent changes. Tell the operator what you saved and whether work
   started. Run `engine plan session close --request-key <key>` last.
   The window closes. The initiative's session continues.
