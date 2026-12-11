package control

import (
	"strings"
	"time"
)

// NoticeOf is the parts of a coordinator notice or fleet question: its
// notice kind, the lead (the one sentence the operator acts on), the detail
// (raw errors, command output and lists, which a renderer folds) and the next
// step (a command to run). A notice's detail is never refused for length.
func NoticeOf(kind, lead, detail, next string) Parts {
	return Parts{Notice: kind, Lead: lead, Detail: detail, Next: next}
}

// NoticeText is the parts of a notice written as text: its first paragraph
// is the lead and the rest the detail.
func NoticeText(kind, text string) Parts {
	lead, detail, _ := strings.Cut(strings.TrimSpace(text), "\n\n")
	return NoticeOf(kind, strings.TrimSpace(lead), strings.TrimSpace(detail), "")
}

// Paragraphs joins the non-empty texts as paragraphs, for a notice's detail.
func Paragraphs(texts ...string) string {
	var out []string
	for _, text := range texts {
		if text = strings.TrimSpace(text); text != "" {
			out = append(out, text)
		}
	}
	return strings.Join(out, "\n\n")
}

// AppendMessage records the next update with parts p, its body their join:
// how the coordinator writes its notices and fleet questions straight into
// the records, as the server does for ask and say.
func (t *Tx) AppendMessage(a Actor, r Request, kind string, p Parts, now time.Time) Update {
	r.Parts = p
	return t.AppendUpdate(a, r, kind, JoinParts(p), now)
}
