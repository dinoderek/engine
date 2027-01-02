# An initiative's brief and documents

## Load one, in any session

`load <name>`: run `engine initiative load <name>`. It prints the brief and the
index of the initiative's documents, a line for each. Say in a line what
you loaded, then carry on with what you were asked.

- **Read nothing more until the work needs it.** The lines say what each document
  is for: `engine initiative file get <name> <document>`.
- **For a question, search:** `engine initiative search <name> <words>`, with two
  or three words that the source would use. Run the command of a hit that
  matters: it reads the version found. While the answer says "Incomplete",
  evidence may be missing.
- **You take nothing over.** The initiative keeps its own session, its plans and
  its rounds. You get no job there.
- Any session loads any initiative of its repository.
- What its plans gave: `engine initiative outcomes <name>`. Plans, ideas, open
  findings: `engine initiative show <name>`.

## Keep them

The initiative's own session [curates](curation.md). Any other that learns
something lasting adds a finding (`engine initiative finding <name> <text>`: one
fact and its source) or saves a document as below. A new conversation knows only
the brief and the index.

- **The brief** holds what every session needs: the goal, where it stands, what
  was decided and why, what is open. At most 1,000 words.
- **A document** holds what only some work needs: a design, findings at length,
  numbers and how they were taken. Which ones there are is yours to decide.
- **Give each a line:** `engine initiative file put <name> <document> <path>
  --about "<what it holds, and when to read it>"`. A later version keeps the line
  until you give another. A file without one, such as raw output, is only
  counted.
- **Save over the version you read:** `--version <n>`, which `file get` and `load`
  tell. When someone saved since, the save is refused and shows what they
  changed. Take that into your text, then save with the version it names. Never
  just repeat the save with that number.

## A documentation pull request

What should outlast the initiative belongs in the repository's own docs. The
initiative's session may open a pull request for it when it sees the need, for
documentation only: code is a plan's task.

1. Work in a worktree and on a branch made for it, by the repository's own
   command, never in your reading worktree.
2. Follow the `build` skill through its review and gate. That gate needs no
   asking.
3. Never name a plan, a task or the initiative in it.
4. **You cannot merge.** Once its checks are green, give the operator the link,
   and note it in the brief. Remove the worktree once it is merged or closed.
