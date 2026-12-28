package controlrun

// pageKickoff tells the task that ends a plan to refresh the page of
// initiative, or is "" when the plan's initiative keeps none.
func pageKickoff(initiative string) string {
	if initiative == "" {
		return ""
	}
	write := "engine initiative page " + initiative + " --write"
	return " This task ends its plan, whose initiative keeps a page in this repository for people without engine. " +
		"Before you ask for the review, commit your work and run " + write + " in the worktree, then commit the file it names. " +
		"It writes the page where it differs, and first records as a finding what anyone else changed there. Never edit that file by hand. " +
		"After each merge of the base branch run it again. If the merge conflicts in that file, take the base's side, commit the merge, then run it."
}
