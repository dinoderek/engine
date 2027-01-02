# Curating what an initiative knows

The initiative's own session curates: in its [rounds](rounds.md), or when the
operator asks. Others contribute ([Documents](documents.md)). A reader with no
history must find what holds now, and why.

## Look at

| When | What |
| --- | --- |
| Next step | findings and documents that are new since the last round, and what the ended plan touched |
| Re-evaluation | also the brief, older decisions, and documents that repeat or contradict each other or are out of date |
| Asked | what the operator names |

Search for each question (`engine initiative search <name> <words>`) before you
open anything, then read only the hits that matter.

## For each thing

1. **Write it where it belongs.** Prefer the document that covers the subject to
   a new one. Cite each source, as `notes/cache.md` version 3 or finding 12. Keep
   who disagrees, and why. Call a proposal a proposal: only the operator's quoted
   words make a decision.
2. **Save it** over the version you read. If refused, merge what changed, then
   save. A refused brief does not show what changed: read it again first.
3. **Only then close the finding,** naming the version you saved:
   `engine initiative finding <name> --close <finding> --why <text> --file
   <document> --version <n>`, or `--brief <n>`. For one that a plan took in,
   `--why` names the plan.
4. **Mark a document that another replaces,** once you have read both:
   `engine initiative file supersede <name> <document> --version <n> --by
   <document> --by-version <n> --why <text>`. Never `file rm` it: that hides the
   evidence.

**What the evidence does not settle stays open.** Leave the finding open and give
both sides, with their sources, in the brief's open issues. Put it to the
operator, in the round's document, only when what comes next depends on it. Never
close one to tidy up.

**The brief** keeps the direction, the decisions and the open issues. Move detail
into a document and name it there.

## Stop and carry on

The round's state file says which findings and document versions you have
reviewed, and which conflicts are left. Save it after each thing. Outside a round,
keep one too. To carry on, read it, then check what was done since: `engine
initiative finding <name> --show <finding>` and `engine initiative file
superseded <name>`. A second close or mark is refused, and changes nothing.

A wrong mark is undone: `engine initiative file unsupersede <name> <document>
--mark <number> --why <text>`. A finding closed wrongly stays closed: add a new
one that names it.

Say in the round's document what you settled and what stays open. Curation adds
no message, approval or round of its own.
