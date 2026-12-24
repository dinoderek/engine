package hostops

import (
	"slices"
	"testing"
)

// step is the request to integrate head on tip with evidence narrower than
// the full gate, of the trees both have.
func (p *planRemote) step(tip, head, form string) IntegrateRequest {
	p.t.Helper()
	return IntegrateRequest{Repo: "o/r", Remote: p.bare, Branch: planBranch, ExpectedTip: tip, Head: head, Form: form,
		Tree: p.git(p.work, "rev-parse", head+"^{tree}"), PriorTree: p.git(p.work, "rev-parse", tip+"^{tree}")}
}

func (p *planRemote) wantRefused(name string, r IntegrateRequest) {
	p.t.Helper()
	before := p.tip()
	got, err := Integrate(p.d, r)
	if err != nil || got.Code != IntegrateInvalid || p.tip() != before {
		p.t.Errorf("%s: %+v, %v, tip %s", name, got, err, p.tip())
	}
}

// An acceptance edit lands only as the one commit on the tested tip that its
// evidence names, and a documentation-only one only when Git says that it
// changes nothing but Markdown, on either side of a rename.
func TestAnAcceptanceEditIsCheckedAgainstWhatItClaims(t *testing.T) {
	t.Parallel()
	p := created(t)
	tip := p.change(p.main, planBranch, map[string]string{"docs/a.md": "one\n", "run.sh": "echo a long enough script\n"})
	docs := p.change(tip, "docs", map[string]string{"docs/a.md": "two\n", "NEW.MD": "x\n"})
	code := p.change(tip, "code", map[string]string{"docs/a.md": "two\n", "run.sh": "echo changed\n"})
	renamed := p.change(tip, "renamed", map[string]string{"run.sh": "", "run.md": "echo a long enough script\n"})
	twice := p.change(docs, "twice", map[string]string{"docs/a.md": "three\n"})
	docsOnly := func(head string) IntegrateRequest {
		r := p.step(tip, head, FormEdit)
		r.DocsOnly = true
		return r
	}
	p.wantRefused("docs-only with code", docsOnly(code))
	p.wantRefused("docs-only renamed from code", docsOnly(renamed))
	p.wantRefused("two commits", docsOnly(twice))
	wrong := docsOnly(docs)
	wrong.Tree = wrong.PriorTree
	p.wantRefused("another tested tree", wrong)
	wrong = docsOnly(docs)
	wrong.PriorTree = wrong.Tree
	p.wantRefused("another prior tree", wrong)

	probe := docsOnly(docs)
	probe.VerifyOnly = true
	got, err := Integrate(p.d, probe)
	wantIntegrated(t, got, err, IntegrateStale, tip)
	got, err = Integrate(p.d, docsOnly(docs))
	wantIntegrated(t, got, err, IntegrateDone, docs)
	got, err = Integrate(p.d, probe)
	wantIntegrated(t, got, err, IntegrateAlready, docs)

	next := p.change(docs, "next", map[string]string{"run.sh": "echo later\n"})
	got, err = Integrate(p.d, p.step(docs, next, FormEdit))
	wantIntegrated(t, got, err, IntegrateDone, next)

	// Found landed outside Engine, code never passes as documentation.
	outside := p.change(next, planBranch, map[string]string{"run.sh": "echo outside\n"})
	probe = p.step(next, outside, FormEdit)
	probe.DocsOnly, probe.VerifyOnly = true, true
	got, err = Integrate(p.d, probe)
	wantIntegrated(t, got, err, IntegrateStale, outside)
}

func TestADocumentationOnlySyncTakesInOnlyMarkdown(t *testing.T) {
	t.Parallel()
	p := created(t)
	tip := p.change(p.main, planBranch, map[string]string{"api/a": "one\n"})
	sync := func(name, main string) IntegrateRequest {
		tree := p.git(p.work, "merge-tree", "--write-tree", tip, main)
		r := p.step(tip, p.publish(p.git(p.work, "commit-tree", tree, "-p", tip, "-p", main, "-m", name), name), FormRefresh)
		r.RefreshBase, r.DocsOnly = main, true
		return r
	}
	docs := p.change(p.main, "main", map[string]string{"docs/b.md": "x\n"})
	good := sync("sync-docs", docs)
	p.wantRefused("code came in", sync("sync-code", p.change(docs, "main", map[string]string{"ui/b": "x\n"})))
	got, err := Integrate(p.d, good)
	wantIntegrated(t, got, err, IntegrateDone, good.Head)
}

func TestAnIncompleteStepIsRefused(t *testing.T) {
	t.Parallel()
	good := IntegrateRequest{ExpectedTip: judgedBase, Head: reviewed, Form: FormEdit, Tree: offTip, PriorTree: offTip, DocsOnly: true}
	if why := good.malformed(); why != "" {
		t.Fatal(why)
	}
	for name, edit := range map[string]func(*IntegrateRequest){
		"no tree":              func(r *IntegrateRequest) { r.Tree = "" },
		"no prior tree":        func(r *IntegrateRequest) { r.PriorTree = "" },
		"a refresh of nothing": func(r *IntegrateRequest) { r.Form = FormRefresh },
		"docs-only task":       func(r *IntegrateRequest) { r.Form = FormTask },
		"verify-only sync":     func(r *IntegrateRequest) { r.Form, r.DocsOnly, r.VerifyOnly = FormSync, false, true },
		"nothing new":          func(r *IntegrateRequest) { r.Head = r.ExpectedTip },
	} {
		r := good
		edit(&r)
		if r.malformed() == "" {
			t.Errorf("%s: %+v was taken", name, r)
		}
	}
}

// A delivery on less than the full gate must hold the base it names: the
// base branch being there is not enough.
func TestAPlanHeadMustHoldTheBaseItsEvidenceNames(t *testing.T) {
	t.Parallel()
	r := planBehindRequest(true)
	r.Behind, r.Plan.Base = nil, judgedBase
	for behind, code := range map[string]string{"1": CodeBehind, "0": CodeMerged} {
		s := behindMain(t, "OPEN", behind, judgedBase)
		view := s.run
		run := func(dir string, env []string, name string, args ...string) (string, error) {
			if name == "gh" && slices.Contains(args, "repos/o/r/git/commits/"+mergedAs) {
				return `{"tree":"` + reviewed + `","parent":"` + judgedBase + `"}`, nil
			}
			return view(dir, env, name, args...)
		}
		m, err := Merge(Deps{Run: run, Home: s.home}, r)
		if err != nil || m.Code != code || s.merged() != (code == CodeMerged) {
			t.Errorf("%s behind: %+v, %v", behind, m, err)
		}
	}
}
