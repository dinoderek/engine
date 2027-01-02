package checks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	engineSkill = "plugins/engine/skills/engine/SKILL.md"
	serverRef   = "plugins/engine/skills/engine/references/server.md"
	buildSkill  = "plugins/engine/skills/build/SKILL.md"
	hardStops   = "plugins/engine/skills/build/references/hard-stops.md"
	foreignRef  = "plugins/engine/skills/build/references/foreign-failures.md"
	reviewRef   = "plugins/engine/skills/build/references/review.md"
	recordsRef  = "plugins/engine/skills/build/references/review-records.md"
	stoppingRef = "plugins/engine/skills/engine/references/stopping.md"
	movingRef   = "plugins/engine/skills/engine/references/moving.md"
	deliveryRef = "plugins/engine/skills/engine/references/delivery.md"
	cardsRef    = "plugins/engine/skills/engine/references/cards.md"
	planRef     = "plugins/engine/skills/engine/references/plan.md"
	documentRef = "plugins/engine/skills/engine/references/documents.md"
	sessionRef  = "plugins/engine/skills/engine/references/initiative.md"
	planningRef = "plugins/engine/skills/engine/references/planning.md"
	roundsRef   = "plugins/engine/skills/engine/references/rounds.md"
	curationRef = "plugins/engine/skills/engine/references/curation.md"
	directedRef = "plugins/engine/skills/engine/references/self-directed.md"
)

// skillRule is one rule the skills must state: the file that owns it and the
// exact sentence, compared after whitespace is collapsed so line wrapping
// does not matter.
type skillRule struct{ file, sentence string }

var skillRules = []skillRule{
	{engineSkill, "Plan and task IDs never appear in code, tests, docs, commit messages, PR titles or bodies."},
	{buildSkill, "Commit messages and PR bodies may, except in an engine server task"},
	{buildSkill, "Record every round's verdict, and your answer to each finding, in the PR body."},
	{buildSkill, "those edits keep the approval, so never review again for them or for the head they move."},
	{buildSkill, "Nothing else inherits it, and an optional finding never justifies other work or sets a hard stop aside."},
	{hardStops, "A question with a safe, reversible default is not a stop: take it and record it in the PR body; an engine server task also uses `engine tell`."},
	{hardStops, "Always pass `--class`, the class in lower case; for a pick, pass each option as a `--choice`, yours marked with `--recommend <index from 0>`."},
	{hardStops, "One decision per question. Give the class, the question (the lead, at most 30 words), your recommended answer, the evidence (at most 150 words), and choices of at most 4 words."},
	{hardStops, "An engine server task asks with `engine ask <id> <lead> --why <evidence>` instead"},
	{serverRef, "one `engine tell <task> --operator <digest>` of at most 4000 characters, its first paragraph the lead."},
	{serverRef, "**Ask on your own task by default:**"},
	{serverRef, "**A plan question needs a proved-red default branch:**"},
	{serverRef, "**Host problems are the coordinator's readiness job, not a question.**"},
	{serverRef, "at the head the full gate passed, even if the base moved since."},
	{serverRef, "Before pushing, run its `engine revalidate` command: it names the scope, `focused` or `full`, and the reason."},
	{serverRef, "run `engine task checkpoint <task>` before expensive stages."},
	{serverRef, "On `yield`, record the next step with `engine step` and end the turn. Resume there on wake, keeping every gate."},
	{deliveryRef, "For pending checks run `engine task final-wait <task> --pr <url> --head <plan-tip>` and end the turn on success."},
	{deliveryRef, "Require every named status green at that head, including contributors’."},
	{deliveryRef, "at the scope and base it names, then request again."},
	{serverRef, "again by the deadline (45–180 minutes based on passing gates)."},
	{serverRef, "**In strict mode only** (`behind_mode`, `engine repo show <repo>`), you may offer the tested head instead,"},
	{serverRef, "only if the reason is \"behind\", GitHub does not itself require an up-to-date branch, and either the last gate took over 45 minutes or this is the PR's second turn:"},
	{serverRef, "Request the merge only when `gh pr checks` shows nothing pending"},
	{serverRef, "never edit the PR body after `merge-ready`: it becomes the merge commit body."},
	{serverRef, "**Never say the operator agreed without citing the update that holds it.**"},
	{serverRef, "**except your worktree and branch, which the release removes**"},
	{serverRef, "The hook records a pick typed in the pane; do not re-post it. Other text is chat: load `hard-stops.md`, \"Chat in the pane\"."},
	{hardStops, "a choice's text, its number from 1, or a bare \"yes\", \"go\", \"ok\" or \"approved\" for the recommended one."},
	{hardStops, "**Any other text is chat:** the question stays open. Reply, then end your turn; do not act as if it were answered."},
	{hardStops, "Once their words settle it, run `engine answered <question> \"<decision>\" --quote \"<their words>\"`, quoting one message word for word, and carry on."},
	{hardStops, "Never use it for a question or an unclear remark: ask what they meant."},
	{serverRef, "Post every reviewer verdict, APPROVED or not, with `engine tell <task>`, and list each round in the PR body."},
	{serverRef, "never ask the operator to hold it. Commit everything, push your branch,"},
	{reviewRef, "The gate evidence in the PR body matches the CI run on the head."},
	{reviewRef, "No test is deleted or weakened and no skip is added without a Deviations entry."},
	{reviewRef, "Every operator attribution cites an update."},
	{reviewRef, "Mark each one `must-fix` or `optional`. Request changes only for `must-fix` findings."},
	{buildSkill, "Spawn a fresh reviewer that has not seen your work, in `review` mode, on the model and effort the kickoff names"},
	{buildSkill, "Repeat until `Verdict: APPROVED`. Stop only for a **Review** hard stop."},
	{hardStops, "**Review:** a finding you and the reviewer still disagree on after a round, or one that asks for a change against the card or its design."},
	{serverRef, "**One grade reaches the operator: `review`.**"},
	// A gate failure the task did not cause: proved, handled, and asked about
	// only where the fix would cross another hard stop.
	{buildSkill, "For a failure you did not cause, on the default branch too, load `references/foreign-failures.md` and handle it without asking."},
	{hardStops, "Handle a gate failure you did not cause by `foreign-failures.md`, which says when it is a stop."},
	{foreignRef, "Never merge on a red gate, and never loosen a gate or skip or weaken a test to get past one."},
	{foreignRef, "Without proof the failure is yours: fix it."},
	{foreignRef, "If the failure comes after approval, get the proof reviewed alone before you merge or integrate."},
	{foreignRef, "Rerun the failed gate once in the whole task. Green: request a repair, do not wait, and carry on. The same failure again is yours unless you now reproduce it without your change."},
	{foreignRef, "Name the fault, fix it and rerun once, touching only processes and files your session started or created."},
	{foreignRef, "Fix it in your candidate, whatever its size: a repair starts from the default branch, which does not have it."},
	{foreignRef, "the fix would weaken an assertion or loosen a gate;"},
	{foreignRef, "it would change product behaviour or a contract, or touch security or data;"},
	{foreignRef, "its repair has `failed`, or your base already holds a fix and it is back;"},
	{reviewRef, "A failure called foreign is proved (`foreign-failures.md`)."},
	// The review records steps: the reviewer submits its round, and the
	// executor disposes of it and attests, in task and plan delivery.
	{reviewRef, "In a server session, end the report with the fenced `engine-findings` block and submit it yourself with `engine review submit`."},
	{buildSkill, "In server sessions, follow [the review records workflow](references/review-records.md) for every round."},
	{serverRef, "**Reviewer verdicts.** Follow [the review records workflow](../../build/references/review-records.md) before requesting merge."},
	{deliveryRef, "Submit dispositions and attest through the candidate head before each `integrate` or final `merge-ready` request."},
	{recordsRef, "Give each reviewer the task and attempt from the kickoff, round number, reason,"},
	{recordsRef, "Use the kickoff's reviewer harness and the model and effort it names."},
	{recordsRef, "End that same report with exactly one fenced `engine-findings` block"},
	{recordsRef, "Before returning the report to the executor, run this command with the handoff's metadata and the actual reviewer identity."},
	{recordsRef, "run `engine review dispose <round-id> --file <path> --request-key <key>` with a JSON object."},
	{recordsRef, "Before each merge or integration request, attest each later commit covered by the approval, through the validated head."},
	// The task split: what earns a task of its own, and who writes the cards.
	{cardsRef, "**Split only for a reason:** work that can run in parallel; a distinct risk worth its own review (a migration, persisted data, a public surface); a different host capability or tier; or more than about 2000 added lines."},
	{cardsRef, "A card expected under about 400 added lines joins a neighbour, unless its risk, its host capability or acceptance is why it stands alone."},
	{cardsRef, "**No task exists only to document or trim for another's change.**"},
	{cardsRef, "In task delivery, a plan of about four tasks or fewer folds it into its last card; a larger plan, a plan whose tasks end in parallel, or a live or expensive proof, gets a final acceptance task."},
	{cardsRef, "Plan delivery always has one."},
	{cardsRef, "Aim for 800 to 2000."},
	{cardsRef, "A plan that will run `--after` others gets no cards in Prepare: the code will move, so its planner writes them."},
	{cardsRef, "A planner changes the split only where the code moved since Prepare, and tells the operator what changed (`engine tell <plan> --operator`)."},
	{engineSkill, "A planner writes them only for a plan approved without cards."},
	{planRef, "write the cards (`cards.md`, \"Breakdown\"), and tell the operator it is ready to approve."},
	{planRef, "The operator approves this split."},
	{cardsRef, "`## Tasks` opens with the repo's **task floor**"},
	{serverRef, "Leave new plans and tasks unpinned for automatic placement."},
	{serverRef, "An operator changing a pin supplies `--harness` and `--pin-reason`."},
	// A session's stop: at once when asked, rarely unasked, never as a way out.
	{serverRef, "**Stopping.** Asked to stop or pause, do it at once, as [Stopping](stopping.md) says."},
	{hardStops, "**Told to stop or pause,** there or by message, do not ask back: stop at once,"},
	{stoppingRef, "do it at once and do not ask back."},
	{stoppingRef, "only when carrying on would clearly waste work and no question would settle it. Never stop to avoid a red gate, a review finding, a hard card or a reserved question."},
	// A session's move: its own to make, for what the host lacks, never as a way out.
	{serverRef, "**Moving.** Needing another host, move yourself as [Moving](moving.md) says."},
	{hardStops, "An engine server task another host can run moves there instead (the `engine` skill's `moving.md`)."},
	{movingRef, "Never ask the operator to run the move, or whether you may:"},
	{movingRef, "Never move to avoid a red gate, a review finding, a busy host or a usage limit."},
	{movingRef, "Commit everything and push your branch. Uncommitted work stays behind."},
	// Other work of the repository: any session's to change, with care, but for
	// what the operator decided and what an execution says of itself.
	{engineSkill, "Your mode is your job, not a limit on access. Every session may read, edit and coordinate the ordinary work of its repository, in any plan or initiative or none, with the usual commands."},
	{engineSkill, "Crossing a group adds no approval, reason or flag. Do your assignment first."},
	{engineSkill, "Save over the version you read. On a conflict, keep the other change too."},
	{engineSkill, "If it affects a session at work, `engine tell <id> <text>`."},
	{engineSkill, "Approvals, the operator's stops and answers, overrides, pins, keys and repository settings stay theirs, by any route."},
	{engineSkill, "Only a task's own session reports its state, evidence and merge requests. Any session may retry a failed task (`--state todo`)."},
	{planningRef, "You draft a plan in an attended conversation with the operator, before they approve it. Engine's dispatched planner has another job: alone, after approval, it fills in the cards that a plan lacks"},
	// An initiative's documents: loaded by any session, which takes nothing
	// over, and saved by its own, which writes docs in the repository, not code.
	{engineSkill, "| `load <name>` | Any session that needs or adds to what an initiative knows | `references/documents.md` |"},
	{documentRef, "**Read nothing more until the work needs it.**"},
	{documentRef, "**You take nothing over.** The initiative keeps its own session, its plans and its rounds."},
	// What an initiative knows: anyone searches it and adds to it, its own
	// session alone curates, in a round or when asked, and settles nothing that
	// the evidence or the operator has not.
	{documentRef, "**For a question, search:** `engine initiative search <name> <words>`"},
	{documentRef, "The initiative's own session [curates](curation.md). Any other that learns something lasting adds a finding"},
	{sessionRef, "**Findings and documents:** keep them current in each round or when asked, as [Curation](curation.md) says."},
	{roundsRef, "Then [curate](curation.md) what this kind of round covers."},
	{curationRef, "The initiative's own session curates: in its [rounds](rounds.md), or when the operator asks."},
	{curationRef, "only the operator's quoted words make a decision."},
	{curationRef, "If refused, merge what changed, then save. A refused brief does not show what changed: read it again first."},
	{curationRef, "**Only then close the finding,**"},
	{curationRef, "Never `file rm` it: that hides the evidence."},
	{curationRef, "**What the evidence does not settle stays open.**"},
	{curationRef, "Never close one to tidy up."},
	{curationRef, "Curation adds no message, approval or round of its own."},
	{documentRef, "Never just repeat the save with that number."},
	{documentRef, "for documentation only: code is a plan's task."},
	{documentRef, "Follow the `build` skill through its review and gate."},
	{documentRef, "**You cannot merge.** Once its checks are green, give the operator the link,"},
	{sessionRef, "**Never write code in the repository:** that is a plan's task."},
	{sessionRef, "`engine initiative load <name>`: the brief, and the index of its documents."},
	{planningRef, "Never treat another window's answer as approval."},
	{planningRef, "Run `engine plan session close --request-key <key>` last."},
	// A plan whose tasks add tasks: what the operator settles while planning, and
	// what a task then does alone.
	{planRef, "Only for a plan whose tasks add tasks: load [its rules](self-directed.md) first."},
	{planningRef, "If later tasks depend on what the first find, load [its rules](self-directed.md)."},
	{cardsRef, "**Later tasks nobody can describe yet** get no card."},
	{serverRef, "**Adding tasks, or no change to land.** For either, load [the rules](self-directed.md) first."},
	{deliveryRef, "With no change to land, load [finishing](self-directed.md)."},
	{directedRef, "ask the operator for all three, with your recommendation. They go in the body's `## Direction`:"},
	{directedRef, "Or write `No limits.` Never leave it unsaid."},
	{directedRef, "**Inside the limits, add it and carry on.** Do not ask."},
	{directedRef, "**Outside them, ask first** with `engine ask <your task>`, then follow the answer."},
	{directedRef, "**A plan that says nothing about adding tasks has none to give: ask before you add any.**"},
	{directedRef, "Never split one step into several, or word a card loosely, to stay inside a limit."},
	{directedRef, "Never throw away work the card asked for to finish this way."},
	{directedRef, "A final task whose plan branch holds integrated work delivers it instead."},
	{roundsRef, "Engine may ask you to save first: a new conversation then takes the place of this one, and starts from the brief."},
}

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// missingSkillRules returns the rules whose sentence is absent from its file
// under root.
func missingSkillRules(root string) []string {
	var missing []string
	for _, r := range skillRules {
		b, err := os.ReadFile(filepath.Join(root, r.file))
		if err != nil || !strings.Contains(squash(string(b)), squash(r.sentence)) {
			missing = append(missing, r.file+": "+r.sentence)
		}
	}
	return missing
}

func TestSkillRulesPresent(t *testing.T) {
	if missing := missingSkillRules(filepath.Join("..", "..", "..")); len(missing) > 0 {
		t.Fatalf("skill rules missing:\n%s", strings.Join(missing, "\n"))
	}
}

func TestSkillRulesFailWhenASentenceIsRemoved(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	for i, r := range skillRules {
		t.Run(fmt.Sprintf("%d %s", i, r.file), func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range []string{engineSkill, serverRef, buildSkill, hardStops, foreignRef, reviewRef, recordsRef, deliveryRef, stoppingRef, movingRef, cardsRef, planRef, documentRef, sessionRef, roundsRef, curationRef, planningRef, directedRef} {
				b, err := os.ReadFile(filepath.Join(root, f))
				if err != nil {
					t.Fatal(err)
				}
				text := string(b)
				if f == r.file {
					text = strings.Replace(squash(text), squash(r.sentence), "", 1)
				}
				dst := filepath.Join(dir, f)
				if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(dst, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			missing := missingSkillRules(dir)
			if len(missing) == 0 || !strings.Contains(missing[0], r.sentence) {
				t.Fatalf("removing %q was not reported: %v", r.sentence, missing)
			}
		})
	}
}
