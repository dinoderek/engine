package telegram

import (
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

type button struct {
	Text  string `json:"text"`
	Data  string `json:"callback_data"`
	Style string `json:"style,omitempty"`
}
type keyboard struct {
	Rows [][]button `json:"inline_keyboard"`
}

func clip(text string, limit int) string {
	r := []rune(text)
	if len(r) <= limit {
		return text
	}
	return string(r[:limit-1]) + "…"
}

func callbackData(id, index int) string { return fmt.Sprintf("q:%d:%d", id, index) }
func parseCallback(data string) (int, int, bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 3 || parts[0] != "q" || len(data) > 64 {
		return 0, 0, false
	}
	id, e1 := strconv.Atoi(parts[1])
	index, e2 := strconv.Atoi(parts[2])
	return id, index, e1 == nil && e2 == nil && id > 0 && index >= 0 && index < 6
}

// coordinator is the coordinator's author name on the updates it writes.
const coordinator = "coordinator"

// fromAgent reports whether a session wrote u, not the coordinator or the
// operator.
func fromAgent(u control.Update) bool { return u.Author != coordinator && u.Author != "operator" }

// template is how one notice kind renders: its header's icon, and from the
// update its header and the sections that follow it.
type template struct {
	icon   string
	render func(u control.Update) (head, []section)
}

// templates holds one template per notice kind (control.NoticeKinds).
var templates = map[string]template{
	control.NoticeQuestion:      {iconQuestion, questionMessage},
	control.NoticeFleetQuestion: {iconHost, fleetMessage},
	control.NoticeRulings:       {iconInfo, rulingsMessage},
	control.NoticeWarning:       {iconAttention, labelled("Warning")},
	control.NoticeSession:       {iconAttention, labelled("Session")},
	control.NoticePlanComplete:  {iconDone, planMessage},
	control.NoticeHost:          {iconHost, labelled("Host")},
	control.NoticeGeneric:       {iconInfo, labelled("Notice")},
	control.NoticeCleanup:       {iconInfo, labelled("Cleanup")},
}

// kindOf picks u's template. A question's fields decide it: one about a
// host, with no item, is a fleet question. Otherwise the notice kind u was
// written with decides; without one, its author and fields do: an agent's
// message holding rulings is a ruling digest, the coordinator's note on a
// host is a host notice, and its note on a plan that opens with
// control.PlanCompleteLead is the plan's completion.
func kindOf(u control.Update) string {
	switch {
	case u.RequiresReply && u.Item == "" && u.Host != "":
		return control.NoticeFleetQuestion
	case u.RequiresReply:
		return control.NoticeQuestion
	case templates[u.Notice].render != nil:
		return u.Notice
	case u.Author != coordinator:
		if fromAgent(u) && len(rulingStarts(lines(u.Body))) > 0 {
			return control.NoticeRulings
		}
		return control.NoticeGeneric
	case u.Item == "" && u.Host != "":
		return control.NoticeHost
	case u.Snapshot != nil && u.Snapshot.Kind == "plan" && strings.HasPrefix(u.Body, control.PlanCompleteLead):
		return control.NoticePlanComplete
	}
	return control.NoticeGeneric
}

// headerLimit is the most characters a header shows; the title is cut to
// fit it.
const headerLimit = 80

// head is a message's one-line header: the template's icon, a bold label,
// then what it is about (the item or host, and the title) and any tail.
type head struct {
	label, who, title string
	tail              []string
}

// about is the default header for u: label, then its item and title. An
// item with no title shows its ID alone; a message with no item names its
// host, and with neither the label stands alone.
func about(label string, u control.Update) head {
	h := head{label: label, who: u.Item}
	if u.Item == "" {
		h.who = u.Host
	}
	if u.Snapshot != nil {
		if u.Snapshot.Name != "" {
			h.who = u.Snapshot.Name
		}
		if u.Snapshot.DisplayName != "" {
			h.who = u.Snapshot.DisplayName
		}
		h.title = strings.Join(strings.Fields(u.Snapshot.Title), " ")
	}
	return h
}

func (h head) section(icon string) section {
	text := func(title string) string {
		var pieces []string
		if s := strings.TrimSpace(h.who + " " + title); s != "" {
			pieces = append(pieces, s)
		}
		pieces = append(pieces, h.tail...)
		if len(pieces) == 0 {
			return ""
		}
		return " · " + strings.Join(pieces, " · ")
	}
	s := section{open: icon + " <b>" + html.EscapeString(h.label) + "</b>", text: text(h.title)}
	if over := visible(s) - headerLimit; over > 0 && h.title != "" {
		title := ""
		if room := units(h.title) - over; room > 1 {
			title = cutUnits(h.title, room)
		}
		s.text = text(title)
	}
	return s
}

// render is u's message, within limit characters: its template's header
// and sections and, for a message sent on its own, the dashboard link. A
// message over limit is cut and ends with a pointer to the whole text.
func render(u control.Update, dashboard string, limit int, alone bool) string {
	t := templates[kindOf(u)]
	h, body := t.render(u)
	sections := append([]section{h.section(t.icon)}, body...)
	var link []section
	if alone && dashboard != "" {
		link = []section{{sep: "\n\n", text: dashboard, code: true}}
	}
	reserve := 0
	for _, s := range link {
		reserve += visible(s)
	}
	sections, cut := fit(sections, limit-reserve, pointer(u, dashboard, limit))
	if !cut {
		sections = append(sections, link...)
	}
	return join(sections)
}

// pointer ends a cut message: where the whole text is.
func pointer(u control.Update, dashboard string, limit int) section {
	where := "read it whole with `engine inbox`"
	if u.Item != "" {
		where = "read it whole with `engine updates " + u.Item + "`"
	}
	if dashboard != "" {
		where = "the whole message is on the dashboard: " + dashboard
	}
	return section{sep: "\n\n", text: "Cut at " + strconv.Itoa(limit) + " characters; " + where}
}

// labelled is a template that shows a message's parts under a fixed label.
func labelled(label string) func(control.Update) (head, []section) {
	return func(u control.Update) (head, []section) {
		return about(label, u), parts(control.PartsOf(u), "")
	}
}

// parts shows a message's lead, recommendation (or recommend, when it has
// none) and next step, and folds its detail.
func parts(p control.Parts, recommend string) []section {
	if p.Recommend != "" {
		recommend = p.Recommend
	}
	var out []section
	if p.Lead != "" {
		out = append(out, section{sep: "\n", text: p.Lead})
	}
	if recommend != "" {
		out = append(out, section{sep: "\n\n", open: "<b>Recommend:</b> ", text: recommend})
	}
	if p.Next != "" {
		out = append(out, section{sep: "\n\n", open: "Next: <code>", text: p.Next, close: "</code>", code: true})
	}
	return append(out, folded(p.Detail)...)
}

// folded is detail in an expandable blockquote, or nothing.
func folded(detail string) []section {
	if detail = strings.TrimSpace(detail); detail == "" {
		return nil
	}
	return []section{{sep: "\n\n", open: "<blockquote expandable>", text: detail, close: "</blockquote>"}}
}

// questionMessage is a question under its hard-stop class, recommending its
// recommended choice unless it recommends in words.
func questionMessage(u control.Update) (head, []section) {
	label := "Question"
	if u.Class != "" {
		label = strings.ToUpper(u.Class[:1]) + u.Class[1:]
	}
	recommend := ""
	if r := u.Recommended; r != nil && *r >= 0 && *r < len(u.Choices) {
		recommend = u.Choices[*r]
	}
	return about(label, u), parts(control.PartsOf(u), recommend)
}

// question is u's message and its buttons, one per choice.
func question(u control.Update, dashboard string) (string, keyboard) {
	keys := keyboard{Rows: [][]button{}}
	for i, choice := range u.Choices {
		b := button{Text: choice, Data: callbackData(u.ID, i)}
		switch {
		case u.Recommended != nil && *u.Recommended == i:
			b.Style = "success"
		case danger(u, choice):
			b.Style = "danger"
		}
		keys.Rows = append(keys.Rows, []button{b})
	}
	return render(u, dashboard, MessageLimit, true), keys
}

// danger reports whether choice, on a question the coordinator asked, stops
// or moves work: its first word is Stop or Move. An agent's choices are its
// own words, so none of them is.
func danger(u control.Update, choice string) bool {
	word, _, _ := strings.Cut(choice, " ")
	return u.Author == coordinator && (word == "Stop" || word == "Move")
}

// info is an informational entry of a digest.
func info(u control.Update, dashboard string) string {
	return render(u, dashboard, entryLimit, false)
}

// digestTitle opens a digest; entryLimit keeps one entry, acknowledged, in
// a digest of its own.
const digestTitle = iconInfo + " <b>Engine notices</b>"

var entryLimit = MessageLimit - units(plain(digestTitle)) - units("\n\n✓ ")

// digest joins informational entries into one message, each acknowledged
// one marked with a leading check.
func digest(rows []control.TelegramDelivery) string {
	text := digestTitle
	for _, d := range rows {
		text += "\n\n"
		if d.Settled {
			text += "✓ "
		}
		text += stored(d.Text)
	}
	return text
}

// digestFits reports whether rows fit one digest once every entry is
// acknowledged.
func digestFits(rows []control.TelegramDelivery) bool {
	settled := make([]control.TelegramDelivery, len(rows))
	for i, d := range rows {
		settled[i] = d
		settled[i].Settled = true
	}
	return units(plain(digest(settled))) <= MessageLimit
}

// telegramLimit is the most characters Telegram accepts in a message.
const telegramLimit = 4096

// answered is a delivered question with its answer's status, buttons gone:
// the status cut to the room Telegram leaves after the question.
func answered(text, status string) string {
	text = stored(text)
	room := telegramLimit - units(plain(text)) - units("\n\n"+iconDone+" ")
	if units(status) > room {
		status = cutUnits(status, room)
	}
	return text + "\n\n" + iconDone + " " + html.EscapeString(status)
}
