package reconcile

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// What engine does before it points a session to a round, step by step.
func TestDecideRound(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	// at is a round step was done for, d ago, in an idle session older than it
	// whose operator left hours ago.
	at := func(step string, d time.Duration, changes ...func(*Round)) Round {
		r := Round{Now: now, Attempt: "a1", Began: ago(48 * time.Hour), Opened: ago(48 * time.Hour), Spoke: ago(5 * time.Hour), Idle: true, Compacts: true, Clears: true, Conversation: "c1",
			Round: control.Round{Number: 1, Conversation: "c1", Due: ago(24 * time.Hour), Step: step}}
		if step != "" {
			r.Round.Attempt, r.Round.StepAt = "a1", ago(d)
		}
		for _, change := range changes {
			change(&r)
		}
		return r
	}
	saved := func(r *Round) { r.Round.Saved = ago(0) }
	upgraded := func(r *Round) { r.Upgraded = true }
	rehosts := func(r *Round) { r.Rehosts = true }
	busy := func(r *Round) { r.Idle = false }
	again := func(r *Round) { r.Round.Again = true }
	fresh := func(r *Round) { r.Began = ago(time.Hour) }
	another := func(r *Round) { r.Attempt = "a2" }
	spoke := func(d time.Duration) func(*Round) { return func(r *Round) { r.Spoke = ago(d) } }
	compacted := func(r *Round) { r.Compaction = ago(time.Minute) }
	spoken := func(r *Round) { r.Round.Spoken = true }
	clearless := func(r *Round) { r.Clears = false }
	neither := func(r *Round) { r.Clears, r.Compacts = false, false }
	cleared := func(r *Round) { r.Conversation = "c2" }
	opened := func(r *Round) { r.Opened = ago(0) }
	// A restart is the operator's ask, who may be there.
	restart := func(r *Round) {
		r.Round.Number, r.Round.Kind, r.Round.Due, r.Spoke = 0, control.RoundOfRestart, ago(10*time.Minute), ago(5*time.Minute)
	}
	const m = time.Minute
	for name, c := range map[string]struct {
		r    Round
		do   string
		note bool
	}{
		"due":                             {r: at("", 0), do: RoundAskSave},
		"due, busy":                       {r: at("", 0, busy), do: RoundWait},
		"due, talking":                    {r: at("", 0, spoke(59*m)), do: RoundPoint},
		"due, quiet for an hour":          {r: at("", 0, spoke(time.Hour)), do: RoundAskSave},
		"due, a new conversation":         {r: at("", 0, fresh), do: RoundMove},
		"due, opened for it":              {r: at("", 0, func(r *Round) { r.Began = r.Round.Due }), do: RoundMove},
		"saving":                          {r: at(control.RoundSaving, m), do: RoundWait},
		"saving, the operator came":       {r: at(control.RoundSaving, m, spoke(0)), do: RoundPoint},
		"saved, busy":                     {r: at(control.RoundSaving, m, saved, busy), do: RoundWait},
		"saved":                           {r: at(control.RoundSaving, m, saved), do: RoundClear},
		"saved, it cannot clear":          {r: at(control.RoundSaving, m, saved, clearless), do: RoundCompact},
		"saved, then they spoke":          {r: at(control.RoundSaving, 2*time.Hour, saved, spoken), do: RoundAskSave},
		"saved, then spoken, to compact":  {r: at(control.RoundSaving, 2*time.Hour, saved, spoken, clearless), do: RoundAskSave},
		"saved, then spoken, upgraded":    {r: at(control.RoundSaving, 2*time.Hour, saved, spoken, upgraded), do: RoundAskSave},
		"saved, then spoken, rehosted":    {r: at(control.RoundSaving, 2*time.Hour, saved, spoken, rehosts), do: RoundAskSave},
		"restarted, then spoken":          {r: at(control.RoundRestarting, 2*time.Hour, saved, spoken, opened), do: RoundAskSave},
		"cleared, then spoken":            {r: at(control.RoundMoving, m, saved, spoken), do: RoundMove},
		"saved, no command":               {r: at(control.RoundSaving, m, saved, neither), do: RoundMove},
		"cleared by the operator":         {r: at(control.RoundSaving, m, cleared), do: RoundMove},
		"clearing":                        {r: at(control.RoundClearing, 14*m), do: RoundWait},
		"clearing, between the two":       {r: at(control.RoundClearing, m, func(r *Round) { r.Conversation = "" }), do: RoundWait},
		"clearing, from an older record":  {r: at(control.RoundClearing, m, func(r *Round) { r.Round.Conversation = "" }), do: RoundWait},
		"clearing, busy":                  {r: at(control.RoundClearing, m, cleared, busy), do: RoundWait},
		"clearing, the operator came":     {r: at(control.RoundClearing, m, spoke(m)), do: RoundPoint},
		"clearing for too long":           {r: at(control.RoundClearing, RoundCompacts), do: RoundMove, note: true},
		"cleared":                         {r: at(control.RoundClearing, m, cleared), do: RoundMove},
		"saved, upgraded":                 {r: at(control.RoundSaving, m, saved, upgraded), do: RoundRestart},
		"saved, another host":             {r: at(control.RoundSaving, m, saved, upgraded, rehosts), do: RoundRehost},
		"never saved":                     {r: at(control.RoundSaving, RoundSaves), do: RoundMove, note: true},
		"never saved, upgraded":           {r: at(control.RoundSaving, RoundSaves, upgraded), do: RoundRestart},
		"never saved, another host":       {r: at(control.RoundSaving, RoundSaves, rehosts), do: RoundMove, note: true},
		"compacting":                      {r: at(control.RoundCompacting, 14*m), do: RoundWait},
		"compacting, still":               {r: at(control.RoundCompacting, m, compacted, busy), do: RoundWait},
		"compacted":                       {r: at(control.RoundCompacting, m, compacted), do: RoundMove},
		"compacting, only an earlier one": {r: at(control.RoundCompacting, m, compacted, func(r *Round) { r.Round.Compaction = r.Compaction }), do: RoundWait},
		"compacting for too long":         {r: at(control.RoundCompacting, RoundCompacts), do: RoundMove},
		"compacting, the operator came":   {r: at(control.RoundCompacting, m, compacted, spoke(m)), do: RoundPoint},
		"restarting, not closed":          {r: at(control.RoundRestarting, m), do: RoundRestart},
		"restarted":                       {r: at(control.RoundRestarting, m, saved, opened), do: RoundClear},
		"restarted, it cannot clear":      {r: at(control.RoundRestarting, m, saved, opened, clearless), do: RoundMove},
		"restarted, never saved":          {r: at(control.RoundRestarting, m, opened), do: RoundMove, note: true},
		"moving":                          {r: at(control.RoundMoving, m), do: RoundMove},
		"moving for too long":             {r: at(control.RoundMoving, RoundMoves), do: RoundPoint, note: true},
		"pointing":                        {r: at(control.RoundPointing, m), do: RoundPoint},
		"a new conversation, moving":      {r: at(control.RoundMoving, m, fresh), do: RoundMove},
		"a new conversation, pointing":    {r: at(control.RoundPointing, m, fresh), do: RoundPoint},
		"begun":                           {r: at(control.RoundBegun, m), do: RoundWait},
		"begun, opened again":             {r: at(control.RoundBegun, m, opened), do: RoundPoint},
		"begun, opened again, busy":       {r: at(control.RoundBegun, m, busy, opened), do: RoundWait},
		"begun, more ended":               {r: at(control.RoundBegun, m, again), do: RoundPoint},
		"begun, more ended, busy":         {r: at(control.RoundBegun, m, again, busy), do: RoundWait},
		"begun in a lost conversation":    {r: at(control.RoundBegun, m, another), do: RoundMove},
		"saving in a lost conversation":   {r: at(control.RoundSaving, m, another), do: RoundMove},
		"pointing in a lost conversation": {r: at(control.RoundPointing, m, another), do: RoundMove},
		"moving, long ago, in a lost one": {r: at(control.RoundMoving, time.Hour, another), do: RoundMove},

		"a restart":                              {r: at("", 0, restart), do: RoundAskSave},
		"a restart, busy":                        {r: at("", 0, restart, busy), do: RoundWait},
		"a restart, saving":                      {r: at(control.RoundSaving, m, restart), do: RoundWait},
		"a restart, saved":                       {r: at(control.RoundSaving, m, restart, saved), do: RoundClear},
		"a restart, saved, it cannot clear":      {r: at(control.RoundSaving, m, restart, saved, clearless), do: RoundCompact},
		"a restart, they spoke since it saved":   {r: at(control.RoundSaving, 3*m, restart, saved, spoken), do: RoundAskSave},
		"a restart, they spoke as it was opened": {r: at(control.RoundRestarting, 2*m, restart, opened, saved, spoken), do: RoundAskSave},
		"a restart, never saved":                 {r: at(control.RoundSaving, RoundSaves, restart), do: RoundGiveUp},
		"a restart, never saved, upgraded":       {r: at(control.RoundSaving, RoundSaves, restart, upgraded), do: RoundGiveUp},
		"a restart, cleared":                     {r: at(control.RoundClearing, m, restart, cleared), do: RoundMove},
		"a restart, pointing":                    {r: at(control.RoundPointing, m, restart), do: RoundPoint},
		"a restart, in a lost conversation":      {r: at(control.RoundSaving, m, restart, another), do: RoundMove},
	} {
		if do, note := DecideRound(c.r); do != c.do || (note != "") != c.note {
			t.Errorf("%s: %s, %q, want %s", name, do, note, c.do)
		}
	}
}
