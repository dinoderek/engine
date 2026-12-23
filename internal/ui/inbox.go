package ui

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// inboxPage is how many updates one inbox read returns; a full page means
// more may follow.
const inboxPage = 200

// maxInboxReads bounds how many pages one inbox request reads.
const maxInboxReads = 100

// Card kinds: a question needs an answer, a message only an acknowledgement.
const (
	cardQuestion = "question"
	cardMessage  = "message"
)

// InboxCard is one thing waiting for the operator: an open question or an
// unacknowledged message, with what the phone needs to act on it. Its body
// is plain text.
type InboxCard struct {
	TaskName    string             `json:"task_name,omitempty"`
	OneShot     bool               `json:"one_shot,omitempty"`
	Name        string             `json:"name,omitempty"`
	Update      int                `json:"update"`
	Kind        string             `json:"kind"`
	Item        string             `json:"item"`
	Title       string             `json:"title"`
	Repo        string             `json:"repo,omitempty"`
	RepoSlug    string             `json:"repo_slug,omitempty"`
	State       string             `json:"state,omitempty"`
	Task        string             `json:"task,omitempty"` // the task whose session asked a plan question
	Host        string             `json:"host,omitempty"` // the host a fleet question, which has no item, is about
	Author      string             `json:"author"`
	At          time.Time          `json:"at"`
	Class       string             `json:"class,omitempty"`
	Body        string             `json:"body"`
	Choices     []string           `json:"choices,omitempty"`
	Recommended *int               `json:"recommended,omitempty"`
	PR          string             `json:"pr,omitempty"`
	Latest      *control.UpdateRef `json:"latest,omitempty"`
	// Plan is the plan the card is about, itself or its task's, with its
	// title; PlanState is its status and Running whether it is coordinated.
	// TaskState is the state of the task the card is about, its item or the
	// asking session.
	Plan      string `json:"plan,omitempty"`
	PlanTitle string `json:"plan_title,omitempty"`
	PlanState string `json:"plan_state,omitempty"`
	Running   bool   `json:"running,omitempty"`
	TaskState string `json:"task_state,omitempty"`
	control.Parts
}

// InboxList is the Inbox tab: open questions, oldest first, then
// unacknowledged messages, oldest first, across repositories.
type InboxList struct {
	Cards     []InboxCard `json:"cards"`
	Questions int         `json:"questions"`
	Messages  int         `json:"messages"`
}

// inboxKinds are the updates a person reads as a message in the inbox.
// Acknowledgements and resolutions are records of an answer, not something
// to answer.
var inboxKinds = []string{"say", "ask", "reply", "ruling"}

// inboxList joins the operator's open updates with their items' titles, the
// repositories' names and the sessions' latest lines.
func inboxList(updates []control.Update, items, repos []control.Item, rows []control.SessionRow) InboxList {
	children := map[string]control.Item{}
	byID := map[string]control.Item{}
	for _, it := range items {
		byID[it.ID] = it
		if it.Kind == "task" {
			children[it.Plan] = it
		}
	}
	slugs := map[string]string{}
	for _, r := range repos {
		slugs[r.ID] = r.Slug
	}
	latest := map[string]*control.UpdateRef{}
	for _, r := range rows {
		latest[r.Item] = r.Latest
	}
	out := InboxList{Cards: []InboxCard{}}
	for _, u := range updates {
		if !slices.Contains(inboxKinds, u.Kind) {
			continue
		}
		it := byID[u.Item]
		c := InboxCard{Name: it.Name, Update: u.ID, Kind: cardMessage, Item: u.Item, Title: it.Title, Repo: it.Repo, RepoSlug: slugs[it.Repo],
			State: it.State, Task: u.Task, Author: u.Author, At: u.At, Body: u.Body, Parts: u.Parts}
		if task, ok := children[it.ID]; ok && it.OneShot {
			c.Name, c.Title, c.Task = task.Name, task.Title, task.ID
		}
		if u.RequiresReply {
			c.Kind, c.Class, c.Choices, c.Recommended = cardQuestion, u.Class, u.Choices, u.Recommended
		}
		if u.Host != "" {
			c.Host, c.Title = u.Host, "Host "+u.Host
		}
		// A plan question a task's session asked belongs to that session.
		session := u.Item
		if c.Task != "" {
			session = c.Task
		}
		c.PR = prLink(byID[session].PR)
		c.Latest = latest[session]
		placeCard(&c, it, byID[session], byID)
		out.Cards = append(out.Cards, c)
		if c.Kind == cardQuestion {
			out.Questions++
		} else {
			out.Messages++
		}
	}
	// Questions lead; each group keeps the server's order, oldest first.
	slices.SortStableFunc(out.Cards, func(a, b InboxCard) int {
		switch {
		case a.Kind == cardQuestion && b.Kind != cardQuestion:
			return -1
		case a.Kind != cardQuestion && b.Kind == cardQuestion:
			return 1
		}
		return a.Update - b.Update
	})
	return out
}

// placeCard fills in the plan and task a card is about, from its item and
// the item whose session it belongs to.
func placeCard(c *InboxCard, it, session control.Item, byID map[string]control.Item) {
	if session.Kind == "task" {
		c.TaskState = session.State
		c.TaskName = session.Name
	}
	plan := it.ID
	if it.Kind != "plan" {
		plan = it.Plan
	}
	if p, ok := byID[plan]; ok && p.Kind == "plan" {
		c.OneShot = p.OneShot
		c.Plan, c.PlanTitle, c.PlanState, c.Running = p.ID, p.Title, cmp.Or(p.Status, p.State), p.Coordinating
	}
}

// prLink is a pull request URL the page may link: absolute http or https.
func prLink(s string) string {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

// inbox loads the Inbox tab. Like every view it falls back to its last
// success, marked stale, when the control server fails.
func (u *upstream) inbox(ctx context.Context) (Envelope, int) {
	return u.inboxFrom(ctx, u.newRead())
}

// inboxFrom reads the inbox from the overview when the server has one and
// the inbox fits in it, else from the inbox pages.
func (u *upstream) inboxFrom(ctx context.Context, read *overviewRead) (Envelope, int) {
	return u.view(ctx, "inbox", func(ctx context.Context) (any, error) {
		got, ok, err := read.get(ctx)
		if err != nil {
			return nil, err
		}
		if ok && len(got.Updates) < inboxPage {
			repos, rest := splitRepos(got.Items)
			return inboxList(got.Updates, rest, repos, got.Sessions), nil
		}
		return u.inboxPages(ctx, got)
	})
}

// inboxPages reads the inbox 200 updates at a time, then the titles and the
// session rows its cards need.
func (u *upstream) inboxPages(ctx context.Context, overview control.Response) (any, error) {
	var updates []control.Update
	for cursor, reads := 0, 0; ; reads++ {
		if reads == maxInboxReads {
			return nil, &control.Problem{Status: 502, Message: "inbox too long to show"}
		}
		page, err := u.call(ctx, control.Request{Op: "inbox", After: cursor})
		if err != nil {
			return nil, err
		}
		updates = append(updates, page.Updates...)
		if len(page.Updates) < inboxPage {
			break
		}
		cursor = page.Updates[len(page.Updates)-1].ID
	}
	if len(updates) == 0 {
		return inboxList(nil, nil, nil, nil), nil
	}
	if len(overview.Items) > 0 {
		return u.joinPages(ctx, updates, overview)
	}
	var lists [3][]control.Item
	for i, kind := range []string{"task", "plan", "repo"} {
		got, err := u.call(ctx, control.Request{Op: "list", State: kind})
		if err != nil {
			return nil, err
		}
		lists[i] = got.Items
	}
	sessions, err := u.call(ctx, control.Request{Op: "session-view"})
	if err != nil {
		return nil, err
	}
	return inboxList(updates, append(lists[0], lists[1]...), lists[2], sessions.Sessions), nil
}

// A full overview already has every managed task. Fetch only missing
// subjects of later pages, keeping unrelated card bodies out of the reply.
func (u *upstream) joinPages(ctx context.Context, updates []control.Update, overview control.Response) (any, error) {
	repos, items := splitRepos(overview.Items)
	known := map[string]bool{"": true}
	for _, it := range overview.Items {
		known[it.ID] = true
	}
	for _, update := range updates {
		for _, id := range []string{update.Item, update.Task} {
			if known[id] {
				continue
			}
			known[id] = true
			got, err := u.call(ctx, control.Request{Op: "get", ID: id})
			if err != nil {
				return nil, err
			}
			if got.Item != nil {
				items = append(items, *got.Item)
			}
		}
	}
	return inboxList(updates, items, repos, overview.Sessions), nil
}
