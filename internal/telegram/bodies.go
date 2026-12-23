package telegram

import (
	"html"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

// lines is text's lines, without a carriage return.
func lines(text string) []string {
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
}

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

// rulingStarts is the index of each line that opens a ruling.
func rulingStarts(all []string) []int {
	var starts []int
	for i, line := range all {
		if strings.HasPrefix(strings.TrimSpace(line), "Ruling (") {
			starts = append(starts, i)
		}
	}
	return starts
}

// rulingsMessage is a ruling digest: a short line before the rulings, the
// first ruling's labelled lines, and the rest folded. A message with no
// ruling shows as a generic one.
func rulingsMessage(u control.Update) (head, []section) {
	all := lines(u.Body)
	starts := rulingStarts(all)
	if len(starts) == 0 {
		return labelled("Rulings")(u)
	}
	h := about("Rulings", u)
	h.tail = []string{plural(len(starts), "ruling")}
	var body []section
	var rest []string
	switch pre := strings.TrimSpace(strings.Join(all[:starts[0]], "\n")); {
	case pre == "":
	case units(pre) <= control.LeadRunes:
		body = append(body, section{sep: "\n", text: pre})
	default:
		rest = append(rest, pre)
	}
	first, end := len(body), starts[0]
	for end < len(all) && end < starts[0]+4 && strings.TrimSpace(all[end]) != "" && (end == starts[0] || !strings.HasPrefix(strings.TrimSpace(all[end]), "Ruling (")) {
		body = append(body, labelledLine(all[end]))
		end++
	}
	if first > 0 {
		body[first].sep = "\n\n"
	}
	rest = append(rest, strings.Join(all[end:], "\n"))
	return h, append(body, folded(strings.Join(rest, "\n\n"))...)
}

// labelledLine shows a line's label in bold: up to its first colon, or a
// ruling's "Ruling (risk: …):" whole.
func labelledLine(line string) section {
	line = strings.TrimSpace(line)
	label, text, ok := strings.Cut(line, ": ")
	if strings.HasPrefix(line, "Ruling (") {
		label, text, ok = strings.Cut(line, "): ")
		label += ")"
	}
	if !ok {
		return section{sep: "\n", text: line}
	}
	return section{sep: "\n", open: "<b>" + html.EscapeString(label) + ":</b> ", text: text}
}

// planLines is how many task lines a plan's completion shows before it
// folds the rest.
const planLines = 12

// planMessage is a finished plan: one line per task with its PR, and past
// planLines the rest folded. Its first line, that every task is complete,
// is the header's to say.
func planMessage(u control.Update) (head, []section) {
	h := about("", u)
	h.label = "Plan " + h.who + " complete"
	if u.Snapshot != nil && u.Snapshot.DisplayTask != "" {
		h.label = "One-shot " + h.who + " complete"
	}
	h.who = ""
	var tasks []string
	for _, line := range lines(u.Body)[1:] {
		if line = strings.TrimSpace(line); line != "" {
			tasks = append(tasks, line)
		}
	}
	if len(tasks) == 0 {
		return h, parts(control.PartsOf(u), "")
	}
	h.tail = []string{plural(len(tasks), "task")}
	var body []section
	for _, task := range tasks[:min(len(tasks), planLines)] {
		body = append(body, section{sep: "\n", text: task})
	}
	if len(tasks) > planLines {
		body = append(body, folded(strings.Join(tasks[planLines:], "\n"))...)
	}
	return h, body
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
