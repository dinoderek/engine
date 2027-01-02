package control

import (
	"database/sql"
	"strconv"
)

// Only these fields can reach FTS. In particular neither a plan's card
// nor a task's updates, session state or private notices are inputs.
type knowledgeSource struct {
	Initiative, Kind, Name     string
	Version                    int
	Title, About, Body, Status string
	Hash                       string
	Size                       int64
}

func (t *Tx) knowledgeSource(in Item, kind, name string) knowledgeSource {
	var empty knowledgeSource
	if in.Kind != KindInitiative || in.Deleted != nil {
		return empty
	}
	src := knowledgeSource{Initiative: in.ID, Kind: kind, Name: name}
	switch kind {
	case "brief":
		if name != in.ID {
			return empty
		}
		src.Version, src.Title, src.Body, src.Status = in.Version, in.Title, in.Body, in.State
	case "document":
		f, hidden := t.initiativeFile(in.ID, name, 0)
		if hidden || f.Version == 0 {
			return empty
		}
		src.Version, src.Title, src.About, src.Hash, src.Size = f.Version, f.Name, f.About, f.Hash, f.Size
	case "finding":
		n, _ := strconv.Atoi(name)
		f, ok := t.InitiativeFinding(n)
		if !ok || f.Initiative != in.ID {
			return empty
		}
		src.Body, src.Status = f.Text, "open"
		if !f.Closed.IsZero() {
			src.Status = "closed"
		}
	case "plan", "task":
		return t.knowledgeWork(in, kind, name)
	default:
		return empty
	}
	return src
}

// standing orders sources before any match does: a higher one comes last.
func (s knowledgeSource) standing() int {
	if s.Kind == "finding" && s.Status == "closed" {
		return 1
	}
	return 0
}

// number orders equal matches of one kind, the newest first. A brief and a
// document have none.
func (s knowledgeSource) number() int {
	switch s.Kind {
	case "finding":
		n, _ := strconv.Atoi(s.Name)
		return n
	case "plan", "task":
		return Number(s.Name)
	}
	return 0
}

func (t *Tx) knowledgeWork(in Item, kind, name string) knowledgeSource {
	it := t.item(name)
	if it.Kind != kind || it.Deleted != nil || it.Repo != in.Repo {
		return knowledgeSource{}
	}
	p := it
	if kind == "task" {
		if it.State != "done" {
			return knowledgeSource{}
		}
		p = t.item(it.Plan)
	}
	if p.Kind != "plan" || p.Deleted != nil || p.Repo != in.Repo || p.Initiative == nil || p.Initiative.ID != in.ID {
		return knowledgeSource{}
	}
	body := it.Result
	if kind == "plan" {
		body = p.Initiative.Result + "\n" + p.Initiative.Lesson
	}
	return knowledgeSource{Initiative: in.ID, Kind: kind, Name: name, Version: it.Version, Title: it.Title, Body: body, Status: it.State}
}

const knowledgeBatch = 16

// Rowids seek within the existing secondary indexes. A REPLACE can
// move a row across the cursor, so only a pass with one revision certifies
// coverage. Even when writes continue we finish the pass, then catch up.
type knowledgeProgress struct {
	Revision, Pass, Phase      string
	File, Plan                 string
	Finding, Row, Task, Pruned int64
	Missing                    bool
	// Content changes with every change to what a search can find.
	Content string
	Retry   int64
}

func (t *Tx) nextSources(in Item, p *knowledgeProgress) []knowledgeSource {
	if in.Deleted != nil {
		p.Phase = "prune"
		return nil
	}
	switch p.Phase {
	case "":
		p.Phase = "finding"
		return []knowledgeSource{t.knowledgeSource(in, "brief", in.ID)}
	case "finding":
		var names []string
		t.rows(func(r *sql.Rows) error {
			if err := r.Scan(&p.Finding); err != nil {
				return err
			}
			names = append(names, strconv.FormatInt(p.Finding, 10))
			return nil
		}, "SELECT id FROM initiative_findings WHERE initiative=? AND id>? ORDER BY id LIMIT ?", in.ID, p.Finding, knowledgeBatch)
		if len(names) < knowledgeBatch {
			p.Phase = "document"
		}
		return t.projectSources(in, "finding", names)
	case "document":
		var name string
		t.rows(func(r *sql.Rows) error { return r.Scan(&name) },
			"SELECT name FROM initiative_files WHERE initiative=? AND name>? ORDER BY name LIMIT 1", in.ID, p.File)
		if name == "" {
			p.Phase = "plan"
			return nil
		}
		p.File = name
		return t.projectSources(in, "document", []string{name})
	default:
		return t.nextKnowledgeWork(in, p)
	}
}

func (t *Tx) projectSources(in Item, kind string, names []string) []knowledgeSource {
	var out []knowledgeSource
	for _, name := range names {
		if s := t.knowledgeSource(in, kind, name); s.Kind != "" {
			out = append(out, s)
		}
	}
	return out
}

func (t *Tx) nextKnowledgeWork(in Item, p *knowledgeProgress) []knowledgeSource {
	if p.Plan == "" {
		t.rows(func(r *sql.Rows) error { return r.Scan(&p.Row, &p.Plan) },
			"SELECT rowid,id FROM items INDEXED BY items_initiative WHERE "+linked+"=? AND "+linked+" IS NOT NULL AND rowid>? ORDER BY rowid LIMIT 1", in.ID, p.Row)
		if p.Plan == "" {
			p.Phase = "prune"
			return nil
		}
		return t.projectSources(in, "plan", []string{p.Plan})
	}
	var names []string
	t.rows(func(r *sql.Rows) error {
		var name string
		if err := r.Scan(&p.Task, &name); err != nil {
			return err
		}
		names = append(names, name)
		return nil
	}, "SELECT rowid,id FROM items INDEXED BY items_plan WHERE plan=? AND rowid>? ORDER BY rowid LIMIT ?", p.Plan, p.Task, knowledgeBatch)
	if len(names) < knowledgeBatch {
		p.Plan, p.Task = "", 0
	}
	return t.projectSources(in, "task", names)
}
