# An initiative's page and close

> **Owns:** the page an initiative keeps in its repository, who writes it and when, and how an initiative is closed and reopened. **Not here:** the initiative's other records and rights (`initiatives.md`), its session (`initiative-sessions.md`).

## The page

The page tells people without engine what an initiative is for and where it
stands. The server keeps its text, every version of it, and its path
(`initiative_page.go`). There is a page only with both; clearing the path ends
it and leaves the file.

**It never names engine or its work.** A text that holds the word engine, as a
word of its own in any case, or the ID of a plan, task or initiative the server
knows, deleted ones too, is refused with each find and its line. "Search
engine" is refused too: no rule can tell which engine a reader takes it for, and
another word is easy to find. "Engineer" and "engines" pass. A work name ends in
its ID, so it is found by that.

## Who writes the file

No session but a task's writes in the repository. The kickoff of the task that
ends a plan says to (`pageDue`): in plan delivery the acceptance task, in task
delivery the last task to start. If that last task is dropped afterwards, the
next plan writes the page, or the close removes it.

`engine initiative page <id> --write` does it (`page_write.go`):

- **What was written last** is the newest version of the page that a commit up
  to HEAD left in the file, found by hash. A merge that took one side's file
  leaves the other side out, so a text brought back by hand on the default branch
  goes unnoticed by a branch from before both. It needs no record on the server, so a merge no
  one reported still counts, and an unmerged branch does not.
- **Anything else in the file is someone's change.** It becomes a finding first,
  with the lines that differ and the commit to read. If that fails, nothing is
  written. A finding still open is not recorded twice.
- An uncommitted change, or a path that is or passes through a link, is refused.

A change to the path rule must keep it safe in a card and a shell command, and
keep out a repository's own files, such as agents' instructions: a page
replaces the file and a close removes it. One path has one page (`pathFree`).

## Closing

`engine initiative close` refuses and lists what stands in the way
(`inTheWay`). `--yes` passes all of it but open plans, and the record keeps what
it passed. Ideas are not in the way.

The statement about lasting rules (`engine initiative rules`) is the session's
word, not checked. It goes stale when a plan ends after it.

A closed initiative answers `closedReads` and refuses every change, and no plan
of it can be opened (`workable`), save while it is deleted: a restore names those. An ended one may still get its result and
lesson. Its session closes and its open round
is called off. A page is removed by a one-shot that waits for the operator's
approval, since only the operator starts work.

`engine initiative reopen` drops that one-shot unless it was approved, and says
what became of the page. It does not open the session.
