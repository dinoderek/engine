# The page, and closing

## The page

An initiative may keep one page in its repository for people without engine:
what it is for, what has changed, what comes next. Ask the operator whether they
want one, and at which path.

- Read it: `engine initiative page <name>`.
- Set it: `engine initiative page <name> --file <path|-> --version <n>`, with the
  version you read, and `--path <path in the repository>`. An empty `--path=`
  ends it.
- **Never name engine, a plan, a task or an initiative in it.** The server
  refuses the word and every ID, and says where. Say what was done instead.
- You never write the file. The task that ends a plan does, in its PR. So bring
  the text up to date before you hand a plan over, and say in it only what will
  be true once that plan is merged.
- A finding that someone else changed the page quotes their lines. Take what is
  right into the text, then close the finding. The next plan writes it back.

## Closing

Only the operator closes. When the goal is met or given up, get it ready:

1. Give each ended plan its result and lesson.
2. Close each finding that the brief or a plan took in.
3. Check that every lasting rule this work led to is in the repository's
   permanent docs. Add one that is missing by a documentation pull request
   ([Documents](documents.md)). Then say where they are, or that there are none: `engine initiative
   rules <name> <text>`. Say it again if a plan ends later.
4. Tell the operator that `engine initiative close <name>` closes it, that this
   conversation ends with it, and that they approve the removal of the page.
