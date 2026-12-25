package telegram

import (
	"html"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

// fleetSituations name what a fleet question is about, by its first choice.
var fleetSituations = map[string]string{
	control.ChoiceWait:      "unreachable",
	control.ChoiceWaitReset: "at a usage limit",
	control.ChoiceWaitFix:   "refuses to launch",
}

// fleetMessage is a question about a host: the host and its situation in
// bold, the lead and a short line on its tasks, then one line per choice,
// saying what it does, as its button reads.
func fleetMessage(u control.Update) (head, []section) {
	h := head{label: "Host " + u.Host}
	if len(u.Choices) > 0 && fleetSituations[u.Choices[0]] != "" {
		h.label = u.Host + " " + fleetSituations[u.Choices[0]]
	}
	p := control.PartsOf(u)
	rest, said := choiceLines(p.Detail, u.Choices)
	if said == nil {
		_, body := questionMessage(u)
		return h, body
	}
	body := []section{{sep: "\n", text: p.Lead}}
	if list, more := listLine(rest); list != "" {
		body, rest = append(body, section{sep: "\n", text: list}), more
	}
	for i, s := range said {
		s.sep = "\n"
		if i == 0 {
			s.sep = "\n\n"
		}
		body = append(body, s)
	}
	return h, append(body, folded(rest)...)
}

// listLine splits off the short list that may open a fleet question's
// detail, "Tasks: …" or "Items: …", to show; the rest, such as the host's
// raw refusal, folds.
func listLine(detail string) (string, string) {
	first, rest, _ := strings.Cut(detail, "\n\n")
	first = strings.TrimSpace(first)
	if (!strings.HasPrefix(first, "Tasks: ") && !strings.HasPrefix(first, "Items: ")) || units(first) > control.LeadRunes {
		return "", detail
	}
	return first, strings.TrimSpace(rest)
}

// choiceLines finds, in a fleet question's detail, what each choice does:
// the text after "Wait:" for "Wait for it", up to the next choice's label.
// It returns the text before the first label and one line per choice, or
// nil when a choice has no label.
func choiceLines(detail string, choices []string) (string, []section) {
	type found struct{ at, end int }
	at := make([]found, len(choices))
	for i, choice := range choices {
		word, _, _ := strings.Cut(choice, " ")
		label := word + ": "
		j := strings.Index(detail, label)
		for j > 0 && !strings.HasSuffix(detail[:j], ". ") && !strings.HasSuffix(detail[:j], "\n") {
			next := strings.Index(detail[j+1:], label)
			if next < 0 {
				j = -1
				break
			}
			j += next + 1
		}
		if j < 0 {
			return "", nil
		}
		at[i] = found{j, j + len(label)}
	}
	first := len(detail)
	for _, f := range at {
		first = min(first, f.at)
	}
	out := make([]section, len(choices))
	for i, f := range at {
		end := len(detail)
		for _, g := range at {
			if g.at > f.at {
				end = min(end, g.at)
			}
		}
		out[i] = section{open: "<b>" + html.EscapeString(choices[i]) + ":</b> ", text: strings.TrimSpace(detail[f.end:end])}
	}
	return strings.TrimSpace(detail[:first]), out
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
