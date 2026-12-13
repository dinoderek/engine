package checks

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/devtools/internal/repo"
)

// DocBudgets is the docs registry: budgets, sets and the directories the doc
// rules skip.
const DocBudgets = "scripts/doc-budgets.tsv"

const (
	entryDoc        = "AGENTS.md"
	entryLink       = "CLAUDE.md"
	alwaysLoadSet   = "always-load"
	alwaysLoadTitle = "## Always load"
	onDemandTitle   = "## Load on demand"
)

// docSet is a combined word budget over docs loaded together.
type docSet struct {
	limit   int
	members []string
}

// docRules is the parsed docs registry.
type docRules struct {
	defaultBudget int
	budgets       map[string]int
	sets          map[string]docSet
	exempt        []string // prefixes whose Markdown is not a persistent doc
	ephemeral     []string // exempt prefixes that no file outside them may cite into
	budgetOnly    []string // exempt prefixes whose Markdown still has a word budget
}

// entrypoints are persistent docs that need no index row.
var entrypoints = map[string]bool{entryDoc: true, "README.md": true}

func parseDocRules(text string) (docRules, error) {
	r := docRules{budgets: map[string]int{}, sets: map[string]docSet{}}
	for _, row := range repo.Rows(text) {
		f := row.Fields
		bad := fmt.Errorf("%s:%d: malformed row", DocBudgets, row.Line)
		switch {
		case f[0] == "budget" && len(f) == 3:
			n, err := strconv.Atoi(f[2])
			if err != nil {
				return r, bad
			}
			if f[1] == "*" {
				r.defaultBudget = n
			} else {
				r.budgets[f[1]] = n
			}
		case f[0] == "set" && len(f) == 4:
			n, err := strconv.Atoi(f[2])
			if _, dup := r.sets[f[1]]; err != nil || dup {
				return r, bad
			}
			r.sets[f[1]] = docSet{limit: n, members: strings.Split(f[3], ",")}
		case f[0] == "exempt" && len(f) == 2:
			r.exempt = append(r.exempt, f[1])
		case f[0] == "ephemeral" && len(f) == 2:
			r.exempt = append(r.exempt, f[1])
			r.ephemeral = append(r.ephemeral, f[1])
		case f[0] == "budget-only" && len(f) == 2:
			r.exempt = append(r.exempt, f[1])
			r.budgetOnly = append(r.budgetOnly, f[1])
		default:
			return r, bad
		}
	}
	if r.defaultBudget == 0 {
		return r, fmt.Errorf("%s: no default budget row (budget\t*\t<words>)", DocBudgets)
	}
	return r, nil
}

func (r docRules) isExempt(file string) bool {
	return hasPrefix(file, r.exempt)
}

func (r docRules) isEphemeral(file string) bool {
	return hasPrefix(file, r.ephemeral)
}

func (r docRules) isBudgetOnly(file string) bool {
	return hasPrefix(file, r.budgetOnly)
}

func hasPrefix(file string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(file, p) {
			return true
		}
	}
	return false
}

func (r docRules) budget(doc string) int {
	if n, ok := r.budgets[doc]; ok {
		return n
	}
	return r.defaultBudget
}

// docsEnv is what the doc rules read: the persistent docs and every
// repository file, so cited paths are judged against the same tree in CI.
type docsEnv struct {
	Env
	rules    docRules
	files    []string
	docs     map[string]string // persistent doc -> text
	budgeted map[string]string // budget-only Markdown -> text
	lanes    map[string]bool
}

// Docs enforces the doc rules: word budgets (budget-only Markdown included),
// links and cited paths, the Owns/Not here header, index completeness, lane
// citations, and no tracker or ephemeral references in docs or code.
func Docs(e Env) int {
	const lane = "docs-check"
	d, err := loadDocs(e)
	if err != nil {
		return e.fail(lane, err)
	}
	problems := d.budgetProblems()
	problems = append(problems, d.indexProblems()...)
	problems = append(problems, d.entryLinkProblems()...)
	for _, doc := range sortedDocs(d.docs) {
		problems = append(problems, headerProblems(doc, d.docs[doc])...)
		problems = append(problems, d.citationProblems(doc, d.docs[doc])...)
		problems = append(problems, d.laneProblems(doc, d.docs[doc])...)
	}
	refs, err := d.referenceProblems()
	if err != nil {
		return e.fail(lane, err)
	}
	problems = append(problems, refs...)
	return e.report(lane, problems, fmt.Sprintf("%d docs follow the doc rules", len(d.docs)))
}

func loadDocs(e Env) (docsEnv, error) {
	d := docsEnv{Env: e, docs: map[string]string{}, budgeted: map[string]string{}, lanes: map[string]bool{"for": true}}
	text, err := os.ReadFile(filepath.Join(e.Root, DocBudgets))
	if err != nil {
		return d, err
	}
	if d.rules, err = parseDocRules(string(text)); err != nil {
		return d, err
	}
	if d.files, err = repo.Files(e.Run, e.Root); err != nil {
		return d, err
	}
	for _, f := range d.files {
		if !strings.HasSuffix(f, ".md") {
			continue
		}
		into := d.docs
		// A draft stays rule-free even under a budget-only prefix.
		switch {
		case d.rules.isBudgetOnly(f) && !d.rules.isEphemeral(f):
			into = d.budgeted
		case d.rules.isExempt(f):
			continue
		}
		body, err := os.ReadFile(filepath.Join(e.Root, f))
		if err != nil {
			return d, err
		}
		into[f] = string(body)
	}
	registry, err := os.ReadFile(filepath.Join(e.Root, "scripts/lanes.tsv"))
	if err != nil {
		return d, err
	}
	for _, row := range repo.Rows(string(registry)) {
		d.lanes[row.Fields[0]] = true
	}
	return d, nil
}

func sortedDocs(docs map[string]string) []string {
	names := make([]string, 0, len(docs))
	for name := range docs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func inSet(doc string, members []string) bool {
	for _, m := range members {
		if doc == m || (strings.HasSuffix(m, "/") && strings.HasPrefix(doc, m)) {
			return true
		}
	}
	return false
}

// budgetProblems checks the budget of each doc and budget-only file, and
// every set's combined budget, and prints the counts so a passing run shows
// the headroom.
func (d docsEnv) budgetProblems() []string {
	var problems []string
	budgeted := make(map[string]string, len(d.docs)+len(d.budgeted))
	for _, m := range []map[string]string{d.docs, d.budgeted} {
		for doc, text := range m {
			budgeted[doc] = text
		}
	}
	for _, doc := range sortedDocs(budgeted) {
		words, limit := len(strings.Fields(budgeted[doc])), d.rules.budget(doc)
		fmt.Fprintf(d.Out, "docs-check: %5d / %5d words  %s\n", words, limit, doc)
		if words > limit {
			problems = append(problems, fmt.Sprintf("%s: %d words, over its %d-word budget; split or trim it", doc, words, limit))
		} else {
			d.warnNearBudget(doc, words, limit)
		}
	}
	for _, doc := range sortedDocs(budgetDocs(d.rules.budgets)) {
		if _, ok := budgeted[doc]; !ok {
			problems = append(problems, fmt.Sprintf("%s: budget row for %s, which is neither a persistent doc nor budget-only", DocBudgets, doc))
		}
	}
	for _, name := range sortedSetNames(d.rules.sets) {
		set := d.rules.sets[name]
		total := 0
		for doc, text := range d.docs {
			if inSet(doc, set.members) {
				total += len(strings.Fields(text))
			}
		}
		fmt.Fprintf(d.Out, "docs-check: %5d / %5d words  set %s\n", total, set.limit, name)
		if total > set.limit {
			problems = append(problems, fmt.Sprintf("set %s: %d words, over its %d-word budget", name, total, set.limit))
		} else {
			d.warnNearBudget("set "+name, total, set.limit)
		}
		for _, m := range set.members {
			if !anyDoc(d.docs, m) {
				problems = append(problems, fmt.Sprintf("set %s: member %s is not a persistent doc", name, m))
			}
		}
	}
	return problems
}

// warnShare is the share of a budget, in percent, at which docs-check warns
// without failing, so a split is planned before an edit is blocked.
const warnShare = 90

// warnNearBudget prints a warning for a doc or set at or above warnShare of
// its budget. It never fails the check.
func (d docsEnv) warnNearBudget(name string, words, limit int) {
	if limit > 0 && words*100 >= limit*warnShare {
		fmt.Fprintf(d.Out, "docs-check: warning: %s at %d%% of its %d-word budget; plan a split or a cut\n", name, words*100/limit, limit)
	}
}

func budgetDocs(budgets map[string]int) map[string]string {
	docs := make(map[string]string, len(budgets))
	for doc := range budgets {
		docs[doc] = ""
	}
	return docs
}

func sortedSetNames(sets map[string]docSet) []string {
	names := make([]string, 0, len(sets))
	for n := range sets {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func anyDoc(docs map[string]string, member string) bool {
	for doc := range docs {
		if inSet(doc, []string{member}) {
			return true
		}
	}
	return false
}

// section returns the lines of text under heading, up to the next "## ".
func section(text, heading string) string {
	_, rest, ok := strings.Cut(text, "\n"+heading+"\n")
	if !ok {
		return ""
	}
	if i := strings.Index(rest, "\n## "); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// sectionDocs lists the persistent docs a section of the entry doc cites.
func (d docsEnv) sectionDocs(heading string) map[string]bool {
	cited := map[string]bool{}
	for _, line := range prose(section(d.docs[entryDoc], heading)) {
		for _, c := range citations(line.text) {
			if doc := path.Clean(c.target); strings.HasSuffix(doc, ".md") {
				cited[doc] = true
			}
		}
	}
	return cited
}

// indexProblems checks that the entry doc routes to every persistent doc, and
// that its always-load list matches the always-load set.
func (d docsEnv) indexProblems() []string {
	if _, ok := d.docs[entryDoc]; !ok {
		return []string{entryDoc + " is missing: it is the single agent entrypoint"}
	}
	always := d.sectionDocs(alwaysLoadTitle)
	onDemand := d.sectionDocs(onDemandTitle)
	var problems []string
	for _, doc := range sortedDocs(d.docs) {
		if !entrypoints[doc] && !always[doc] && !onDemand[doc] {
			problems = append(problems, fmt.Sprintf("%s is in neither %q nor %q in %s: add a load trigger", doc, alwaysLoadTitle, onDemandTitle, entryDoc))
		}
	}
	set, ok := d.rules.sets[alwaysLoadSet]
	if !ok {
		return append(problems, fmt.Sprintf("%s: no %q set", DocBudgets, alwaysLoadSet))
	}
	always[entryDoc] = true
	for doc := range always {
		if !inSet(doc, set.members) {
			problems = append(problems, fmt.Sprintf("%s is listed under %q but is not in the %s set", doc, alwaysLoadTitle, alwaysLoadSet))
		}
	}
	for _, m := range set.members {
		if !always[m] {
			problems = append(problems, fmt.Sprintf("%s is in the %s set but not listed under %q", m, alwaysLoadSet, alwaysLoadTitle))
		}
	}
	sort.Strings(problems)
	return problems
}

// entryLinkProblems checks that CLAUDE.md is a symlink to the entry doc.
func (d docsEnv) entryLinkProblems() []string {
	target, err := os.Readlink(filepath.Join(d.Root, entryLink))
	if err != nil || path.Clean(target) != entryDoc {
		return []string{entryLink + " must be a symlink to " + entryDoc}
	}
	return nil
}
