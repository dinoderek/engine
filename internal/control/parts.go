package control

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Parts are an operator message's optional parts: the lead (the question,
// or what happened), a recommendation, the folded detail (an ask's why) and
// a next step, with the notice kind that picks the message's template. A
// message's body stays the join of its parts (JoinParts), so a reader that
// predates them sees the whole text. Only ask and say take them.
type Parts struct {
	Lead      string `json:"lead,omitempty"`
	Recommend string `json:"recommend,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Next      string `json:"next,omitempty"`
	// Notice is the message's kind, one of NoticeKinds; the update's own
	// kind (ask, say) says only how it was written.
	Notice string `json:"notice,omitempty"`
}

// The character limits of a message's parts and of a whole message to the
// operator. Authors get words (the skills say how many); the server counts
// characters, about seven a word.
const (
	LeadRunes      = 220
	RecommendRunes = 150
	DetailRunes    = 1100
	NextRunes      = 120
	MessageRunes   = 4000
)

// The notice kinds: one per kind of operator message, each rendered by its
// own template.
const (
	NoticeQuestion      = "question"
	NoticeFleetQuestion = "fleet-question"
	NoticeRulings       = "rulings"
	NoticeWarning       = "warning"
	NoticeSession       = "session"
	NoticePlanComplete  = "plan-complete"
	NoticeHost          = "host"
	NoticeGeneric       = "generic"
	NoticeCleanup       = "cleanup"
	NoticeStuck         = "stuck"
)

// The classes of notice: where the operator meets one.
const (
	// ClassQuestion is asked: it is in the inbox until it is resolved.
	ClassQuestion = "question"
	// ClassCommentary is read in the thread of the item it is about.
	ClassCommentary = "commentary"
	// ClassStuck is commentary on a condition StuckItems shows for as long as
	// it lasts, so nothing depends on the notice being read.
	ClassStuck = "stuck"
	// ClassHost is read in its host's log.
	ClassHost = "host"
)

// NoticeClasses is every notice kind's class. A producer picks its kind by
// it: a condition that only the operator ends is NoticeStuck and has a stuck
// reason, and a host's trouble is NoticeHost and names the host.
var NoticeClasses = map[string]string{
	NoticeQuestion: ClassQuestion, NoticeFleetQuestion: ClassQuestion,
	NoticeRulings: ClassCommentary, NoticeWarning: ClassCommentary, NoticeSession: ClassCommentary,
	NoticePlanComplete: ClassCommentary, NoticeGeneric: ClassCommentary, NoticeCleanup: ClassCommentary,
	NoticeStuck: ClassStuck,
	NoticeHost:  ClassHost,
}

// NoticeClass is the class of a notice of kind; one with no kind, as an
// agent's message is, is commentary.
func NoticeClass(kind string) string { return cmp.Or(NoticeClasses[kind], ClassCommentary) }

// PlanCompleteLead opens the coordinator's notice on a plan whose every task
// is done; each line after it is a task and its PR.
const PlanCompleteLead = "Every task is complete."

// NoticeKinds are the notice kinds a message may carry, a closed set.
var NoticeKinds = []string{NoticeQuestion, NoticeFleetQuestion, NoticeRulings, NoticeWarning,
	NoticeSession, NoticePlanComplete, NoticeHost, NoticeGeneric, NoticeCleanup, NoticeStuck}

// written reports whether p holds any text part.
func (p Parts) written() bool {
	return p.Lead != "" || p.Recommend != "" || p.Detail != "" || p.Next != ""
}

// partLimits are the text parts in order, with their names and limits.
func (p Parts) partLimits() []struct {
	name, text string
	limit      int
} {
	return []struct {
		name, text string
		limit      int
	}{{"lead", p.Lead, LeadRunes}, {"recommend", p.Recommend, RecommendRunes},
		{"detail", p.Detail, DetailRunes}, {"next", p.Next, NextRunes}}
}

// messageFields checks the fields only a message takes: a question's
// (questionFields), the merge it offers (mergeHeadField) and its parts
// (partFields).
func messageFields(a Actor, r Request) error {
	if err := questionFields(r); err != nil {
		return err
	}
	if err := mergeHeadField(r); err != nil {
		return err
	}
	return partFields(a, r)
}

// partFields checks a request's message parts: only ask and say carry them,
// a message with parts has a lead and no body of its own, each part fits its
// limit, and the notice kind is one of NoticeKinds. The coordinator's own
// notices carry raw errors and output, so no limit refuses them: a renderer
// folds what is long.
func partFields(a Actor, r Request) error {
	if r.Op != "ask" && r.Op != "say" {
		if r.Parts != (Parts{}) {
			return problem(400, "only ask and say take message parts or a notice kind")
		}
		return nil
	}
	if r.Notice != "" && !slices.Contains(NoticeKinds, r.Notice) {
		return problem(400, "notice %q is not a notice kind; use one of: %s", r.Notice, strings.Join(NoticeKinds, ", "))
	}
	if !r.written() {
		return nil
	}
	if r.Body != "" {
		return problem(400, "a message with parts takes no body: the server joins them")
	}
	if strings.TrimSpace(r.Lead) == "" {
		return problem(400, "a message with parts needs a lead")
	}
	for _, part := range r.partLimits() {
		n := utf8.RuneCountInString(part.text)
		if n <= part.limit || a.Role == "coordinator" {
			continue
		}
		if part.name == "lead" {
			return problem(400, "lead has %d characters; the limit is %d: keep the question in the lead and move the rest into the why (`engine ask --why`)", n, part.limit)
		}
		return problem(400, "%s has %d characters; the limit is %d", part.name, n, part.limit)
	}
	return nil
}

// messageBody is an ask's or a say's body: the join of its parts when it has
// them. An agent's or the operator's message to the operator is refused over
// MessageRunes; the coordinator's notices fold whatever they carry.
func messageBody(a Actor, r Request) (string, error) {
	body := r.Body
	if r.written() {
		body = JoinParts(r.Parts)
	}
	if n := utf8.RuneCountInString(body); r.Recipient == "operator" && a.Role != "coordinator" && n > MessageRunes {
		return "", problem(400, "a message to the operator has %d characters; the limit is %d: the thread keeps the rest, so send the evidence on the task without --operator", n, MessageRunes)
	}
	return body, nil
}

// JoinParts is the body of a message with parts: each part present as its
// own paragraph, the lead first, then the recommendation and the detail,
// then the next step.
func JoinParts(p Parts) string {
	var paras []string
	for _, para := range []string{p.Lead, label("Recommend: ", p.Recommend), p.Detail, label("Next: ", p.Next)} {
		if para = strings.TrimSpace(para); para != "" {
			paras = append(paras, para)
		}
	}
	return strings.Join(paras, "\n\n")
}

func label(name, text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return name + text
}

// paragraphBreak is a blank line, which may hold spaces or tabs.
var paragraphBreak = regexp.MustCompile(`\n[ \t]*\n`)

// PartsOf is the parts a renderer shows for u: its own when it was written
// with them, else parts derived from its body. A derived lead is the body's
// first paragraph on one line, cut at a word boundary to LeadRunes with an
// ellipsis; the cut-off words and the other paragraphs are the detail, so
// nothing is lost, only folded.
func PartsOf(u Update) Parts {
	if u.written() {
		return u.Parts
	}
	out := Parts{Notice: u.Notice}
	text := strings.TrimSpace(strings.ReplaceAll(u.Body, "\r\n", "\n"))
	if text == "" {
		return out
	}
	first, rest := text, ""
	if loc := paragraphBreak.FindStringIndex(text); loc != nil {
		first, rest = text[:loc[0]], strings.TrimSpace(text[loc[1]:])
	}
	lead, over := cutAtWord(strings.Join(strings.Fields(first), " "), LeadRunes)
	out.Lead = lead
	if over != "" {
		out.Lead += "…"
		rest = strings.TrimSpace("…" + over + "\n\n" + rest)
	}
	out.Detail = rest
	return out
}

// cutAtWord cuts s, one line, to fit limit runes with room for an ellipsis:
// at the last space that fits, or mid-word when one word is longer than
// that. It returns the kept text and what was cut off, without the space
// between them.
func cutAtWord(s string, limit int) (string, string) {
	runes := []rune(s)
	if len(runes) <= limit {
		return s, ""
	}
	keep := limit - 1
	if i := strings.LastIndex(string(runes[:keep+1]), " "); i > 0 {
		head := s[:i]
		return head, s[i+1:]
	}
	return string(runes[:keep]), string(runes[keep:])
}
