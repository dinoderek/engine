package telegram

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/control"
)

// mark is how a slot's row draws a stretch, and what the key calls it.
type mark struct {
	draw rune
	name string
}

// marks are in the key's order. A character that is as much of two is the
// first of them. Phases a phone has no room to tell apart share one.
var marks = []mark{{'█', "working"}, {'▓', "review, gates or CI"}, {'▒', "waiting"}, {'·', "empty"}}

var phaseMarks = map[string]rune{
	control.PhaseWorking: '█', control.PhaseCleanup: '█',
	control.PhaseReviewing: '▓', control.PhaseGating: '▓', control.PhaseCI: '▓',
	control.PhaseOperator: '▒', control.PhaseLimited: '▒', control.PhaseQueued: '▒', control.PhaseIdle: '▒', control.PhaseGap: '▒',
}

// slots are the hosts' slots over the period, one row each, and the key.
func (p progressPage) slots() []section {
	if p.drop >= progressNoSlots {
		return nil
	}
	var names []string
	var lanes []control.ProgressRow
	for _, h := range p.r.Hosts {
		for i, row := range h.Rows {
			slot := fmt.Sprint(i + 1)
			if row.Extra {
				slot = "+"
			}
			names, lanes = append(names, clip(h.Host, hostRunes)+" "+slot), append(lanes, row)
		}
	}
	if len(lanes) == 0 {
		return nil
	}
	label := widest(names)
	width := slotColumns - label - 1
	rows := []string{strings.Repeat(" ", label+1) + p.scale(width)}
	used := map[rune]bool{}
	for i, lane := range lanes {
		drawn := p.lane(lane, width)
		for _, c := range drawn {
			used[c] = true
		}
		rows = append(rows, fmt.Sprintf("%-*s %s", label, names[i], drawn))
	}
	var key []string
	for _, m := range marks {
		if used[m.draw] {
			key = append(key, string(m.draw)+" "+m.name)
		}
	}
	return append(append([]section{heading("Slots")}, preformatted(rows)...), line(strings.Join(key, "  ")))
}

// scale is the period's start and end over a row of width characters: its
// days when it covers more than one.
func (p progressPage) scale(width int) string {
	layout := "15:04"
	if p.r.To.Sub(p.r.From) > 25*time.Hour {
		layout = "2 Jan"
	}
	from, to := p.r.From.In(p.zone).Format(layout), p.r.To.In(p.zone).Format(layout)
	return from + " " + strings.Repeat("─", max(0, width-2-utf8.RuneCountInString(from+to))) + " " + to
}

// lane is row in width characters, each what filled most of its share.
func (p progressPage) lane(row control.ProgressRow, width int) string {
	share := max(1, p.r.To.Sub(p.r.From)/time.Duration(width))
	cells := make([]map[rune]time.Duration, width)
	for i := range cells {
		cells[i] = map[rune]time.Duration{}
	}
	for _, s := range row.Sessions {
		for _, ph := range s.Phases {
			c, ok := phaseMarks[ph.Phase]
			if ph.Waiting || !ok {
				c = '▒'
			}
			for i := max(0, int(ph.From.Sub(p.r.From)/share)); i < width; i++ {
				start := p.r.From.Add(time.Duration(i) * share)
				if !start.Before(ph.To) {
					break
				}
				cells[i][c] += slices.MinFunc([]time.Time{start.Add(share), ph.To}, time.Time.Compare).Sub(slices.MaxFunc([]time.Time{start, ph.From}, time.Time.Compare))
			}
		}
	}
	var out strings.Builder
	for _, cell := range cells {
		var filled time.Duration
		for _, d := range cell {
			filled += d
		}
		cell['·'] = share - filled
		best := marks[0].draw
		for _, m := range marks[1:] {
			if cell[m.draw] > cell[best] {
				best = m.draw
			}
		}
		out.WriteRune(best)
	}
	return out.String()
}
