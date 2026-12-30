package telegram

import (
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/queueview"
)

const (
	tapQueue       = "r:q:"
	tapPinnedQueue = "r:q:new"
)

func (l *Loop) readQueue() (control.FleetQueue, error) {
	out, err := l.Service.Execute(operator, control.Request{Op: control.OpFleetQueue})
	if err != nil {
		return control.FleetQueue{}, err
	}
	return *out.FleetQueue, nil
}

// queueLine is the status's line on the queue, which a failed read leaves
// unknown rather than empty.
func (l *Loop) queueLine() string {
	q, err := l.readQueue()
	if err != nil {
		l.log(err)
		return "Queue · unavailable"
	}
	return queueSummary(q)
}

// queueSummary leaves out ages, so that of elapsed time only the coordinator's
// view going stale changes the pinned status.
func queueSummary(q control.FleetQueue) string {
	count := func(list string, shown int) int { return shown + q.More[list] }
	waiting := len(q.Turns)
	for _, t := range q.Turns {
		if t.Place == 0 {
			waiting--
		}
	}
	turns := fmt.Sprintf("%d waiting for turns", waiting)
	if q.More["turns"] > 0 {
		turns = fmt.Sprintf("%d turn entries", count("turns", len(q.Turns)))
	}
	return fmt.Sprintf("Queue · %s · %d ready · %d blocked · %s · %s · %s",
		q.Pass.State, count("ready", len(q.Ready)), count("blocked", len(q.Blocked)), turns,
		plural(count("integrations", len(q.Integrations)), "integration"), plural(count("merges", len(q.Merges)), "merge"))
}

// Each tap reads the current queue. If it shrank, show its last page.
func queueAnswer(q control.FleetQueue, zone *time.Location, requested int) reportAnswer {
	blocks := queueview.Blocks(q, zone)
	header := strings.TrimSpace(blocks[0].Text)
	pages := queuePages(blocks[1:], MessageLimit-units(header)-40)
	n := min(requested, len(pages))
	if len(pages) > 1 {
		header += fmt.Sprintf(" · %d/%d", n, len(pages))
	}
	key := func(text string, page int) button {
		return button{Text: text, Data: tapQueue + strconv.Itoa(page)}
	}
	rows := [][]button{{key("Refresh", n), {Text: "Status", Data: tapStatus}, {Text: "Progress", Data: tapProgress + "1440"}}}
	var nav []button
	if n > 1 {
		nav = append(nav, key("Previous", n-1))
	}
	if n < len(pages) {
		nav = append(nav, key("Next", n+1))
	}
	if len(nav) > 0 {
		rows = append(rows, nav)
	}
	return reportAnswer{text: html.EscapeString(header + "\n" + pages[n-1]), keys: keyboard{Rows: rows}}
}

// Keep each item with its reasons and next actions. Repeat the enclosing
// host and repository on a continuation, and fold only an oversized item.
func queuePages(blocks []queueview.Block, limit int) []string {
	var pages []string
	var page strings.Builder
	used := 0
	for _, b := range blocks {
		text := strings.TrimSuffix(b.Text, "\n")
		n := units(text)
		if used > 0 && used+1+n > limit {
			pages = append(pages, page.String())
			page.Reset()
			used = 0
		}
		if used == 0 {
			text = joined("\n", b.Context, strings.TrimSpace(text))
			n = units(text)
			if n > limit {
				const pointer = "\nRead the full row with engine queue"
				text = cutUnits(text, limit-units(pointer)) + pointer
				n = units(text)
			}
		} else {
			page.WriteByte('\n')
			used++
		}
		page.WriteString(text)
		used += n
	}
	return append(pages, page.String())
}
