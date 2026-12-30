package control

import (
	"regexp"
	"slices"
	"strings"
)

var (
	wordPattern  = regexp.MustCompile("^[a-z0-9]{2,16}$")
	shortPattern = regexp.MustCompile("^[a-z0-9]{2,8}$")
	workSuffix   = regexp.MustCompile("(?i)(?:^|-)([ptn][0-9]+)$")
	repoID       = regexp.MustCompile("(?i)^r[0-9]+$")
)

// WorkID recognizes a CLI work reference. Only the server verifies its prefix.
func WorkID(ref string) string {
	if m := workSuffix.FindStringSubmatch(ref); m != nil && Number(m[1]) > 0 {
		return strings.ToLower(m[1])
	}
	return ""
}

func (repo Item) shortName() string {
	if repo.Short != "" {
		return repo.Short
	}
	_, slug, _ := strings.Cut(repo.Slug, "/")
	var b strings.Builder
	for _, c := range strings.ToLower(slug) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
		if b.Len() == 8 {
			break
		}
	}
	if b.Len() == 0 && slug != "" {
		return repo.ID
	}
	return b.String()
}

// WorkName is a display name only. Durable identifiers use the original ID.
func WorkName(repo, item Item) string {
	short := repo.shortName()
	if short == "" {
		return item.ID
	}
	if item.Word != "" {
		short += "-" + item.Word
	}
	return short + "-" + item.ID
}

func (s Service) setShort(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	repo, ok := tx.Item(r.ID)
	if !ok || repo.Kind != "repo" {
		return Response{}, problem(404, "unknown repository")
	}
	if repo.Version != r.Version {
		return Response{}, problem(409, "version is %d", repo.Version)
	}
	if !shortPattern.MatchString(r.Item.Short) {
		return Response{}, problem(400, "short name requires 2–8 lowercase letters or digits")
	}
	if repoID.MatchString(r.Item.Short) {
		return Response{}, problem(409, "short name is reserved for repository IDs")
	}
	for _, other := range tx.ItemsByKindUnder("repo", "") {
		if other.ID != repo.ID && (other.shortName() == r.Item.Short || other.ID == r.Item.Short) {
			return Response{}, problem(409, "short name already in use")
		}
	}
	repo.Short = r.Item.Short
	repo.Version++
	tx.PutItem(repo)
	tx.AppendUpdate(a, Request{ID: repo.ID}, "short", repo.Short, s.now())
	return Response{Item: &repo}, nil
}

func resolveRepo(tx *Tx, ref *string) error {
	if *ref == "" || strings.Contains(*ref, "/") {
		return nil
	}
	key := strings.ToLower(*ref)
	if repoID.MatchString(key) {
		// Even an unallocated ID must never resolve to a different
		// repository before its own record is created.
		*ref = key
		return nil
	}
	found := ""
	for _, repo := range tx.ItemsByKindUnder("repo", "") {
		if repo.shortName() == key {
			if found != "" {
				return problem(400, "ambiguous repository %s, use its ID", key)
			}
			found = repo.ID
		}
	}
	if found != "" {
		*ref = found
	}
	return nil
}

func resolveWork(tx *Tx, a Actor, ref *string) error {
	id := WorkID(*ref)
	if id == "" {
		return nil
	}
	if initiativeRef.MatchString(id) && !readable(tx, a, id) {
		// The same whether there is one, and whether this is its name.
		return problem(403, "%s is outside this execution's scope", id)
	}
	if !strings.EqualFold(id, *ref) {
		item, ok := tx.Item(id)
		if !ok {
			return problem(404, "unknown item %s", id)
		}
		name := WorkName(tx.item(item.Repo), item)
		if name != strings.ToLower(*ref) {
			if !readable(tx, a, id) {
				return problem(403, "item outside execution scope")
			}
			return problem(400, "incorrect name for %s: use %s", id, name)
		}
	}
	*ref = id
	return nil
}

// foreignIDs are the operations whose ID names a host, an attempt or a run,
// never an item.
var foreignIDs = append([]string{"host-log", OpFleetQueue, "host-move", "host-pause", "host-resume", OpHostQuiet, OpHostQuietEnd, OpHostQuietShow, "attempt-reconcile", "archive-get"}, hostOps...)

// Canonicalize before hashing the request. Do not modify caller-owned slices
// or filters, which can be reused on retries.
func resolveNames(tx *Tx, a Actor, r *Request) error {
	switch r.Op {
	case "do", "cancel", "task-cancel", "reopen", "restore", "repo-short":
		if err := operator(a); err != nil {
			return err
		}
	case "drop":
		if err := directs(tx, a); err != nil {
			return err
		}
	}
	refs := []*string{&r.Item.Plan}
	if r.Item.Initiative != nil {
		link := *r.Item.Initiative
		r.Item.Initiative = &link
		refs = append(refs, &link.ID)
	}
	repos := []*string{&r.Item.Repo}
	switch r.Op {
	case "timeline-floor", "gate-report", "gate-runs", "repo-short", "repo-follow-ups", "repo-behind", "gates":
		repos = append(repos, &r.ID)
	case "list", "merge-queue", "unattended", "unattended-show":
		// A repository's short name may look like an initiative's ID.
		if id := WorkID(r.ID); id == "" || id == strings.ToLower(r.ID) && strings.HasPrefix(id, initiativePrefix) {
			repos = append(repos, &r.ID)
		}
		refs = append(refs, &r.ID)
	default:
		if !slices.Contains(foreignIDs, r.Op) {
			refs = append(refs, &r.ID)
		}
	}
	if r.Filter != nil {
		f := *r.Filter
		r.Filter = &f
		refs = append(refs, &f.Plan, &f.Task)
		repos = append(repos, &f.Repo)
	}
	for _, ref := range repos {
		if err := resolveRepo(tx, ref); err != nil {
			return err
		}
	}
	for _, list := range []*[]string{&r.Item.Depends, &r.Item.After, &r.IDs, &r.Waiters} {
		*list = slices.Clone(*list)
		for i := range *list {
			refs = append(refs, &(*list)[i])
		}
	}
	for _, ref := range refs {
		if err := resolveWork(tx, a, ref); err != nil {
			return err
		}
	}
	return nil
}

// Enrich only the outgoing response, after writing the receipt. Slim update
// snapshots omit the repository and word, even on older records.
// What another repository holds has no name to a session, only its ID.
func nameResponse(tx *Tx, out *Response, reads reach) {
	repos := map[string]Item{}
	links := map[string]linkNames{}
	name := func(i *Item) {
		if i == nil || i.Kind != "plan" && i.Kind != "task" && i.Kind != KindInitiative {
			return
		}
		repo, ok := repos[i.Repo]
		if !ok {
			repo = tx.item(i.Repo)
			repos[i.Repo] = repo
		}
		i.Name = WorkName(repo, *i)
		nameLink(tx, i, links)
		if p := i.Progress; p != nil {
			for i := range p.Waiting {
				w := &p.Waiting[i]
				w.ItemName = summaryName(tx, w.Item)
				w.TaskName = summaryName(tx, w.Task)
			}
		}

		for _, id := range i.After {
			name := id
			if reads.item(tx.item(id)) {
				name = summaryName(tx, id)
			}
			i.AfterNames = append(i.AfterNames, name)
		}
	}
	name(out.Item)
	for i := range out.Items {
		it := &out.Items[i]
		name(it)
	}
	nameUpdates(tx, out.Updates, name)
}

// NameUpdates gives each update's snapshot the display names its item has
// now, as a response's updates have them.
func (t *Tx) NameUpdates(updates []Update) { nameResponse(t, &Response{Updates: updates}, everything) }

func nameUpdates(tx *Tx, updates []Update, name func(*Item)) {
	var ids []string
	for _, u := range updates {
		if u.Snapshot != nil {
			ids = append(ids, u.Item)
		}
	}
	items := tx.ItemsByID(ids)
	for id, item := range items {
		name(&item)
		if item.OneShot {
			if tasks := tx.TasksOf(item); len(tasks) == 1 {
				task := tasks[0]
				name(&task)
				item.DisplayTask, item.DisplayName = task.ID, task.Name
			}
		}
		items[id] = item
	}
	for _, u := range updates {
		if snap := u.Snapshot; snap != nil {
			item := items[u.Item]
			snap.Name, snap.DisplayTask, snap.DisplayName = item.Name, item.DisplayTask, item.DisplayName
		}
	}
}
