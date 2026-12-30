package telegram

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// digestTime is when the decisions go out on days with no progress report
// scheduled, in the server host's time zone.
const digestTime = "09:00"

// hostsWait is how long after the loop starts a status may wait for the first
// read of the hosts, which with no work under way may never come.
const hostsWait = 2 * time.Minute

// Reports keeps the pinned status and sends what the schedules owe at now, on
// the server host's clock. The schedules wait out the quiet span, and with
// routine messages off they are passed over.
func (l *Loop) Reports(ctx context.Context, now time.Time) error {
	var settings control.ReportSettings
	var stored control.ReportState
	var pinned control.PinnedStatus
	if err := l.Service.Store.Read(ctx, func(tx *control.Tx) error {
		settings, stored, pinned = tx.ReportSettings(), tx.ReportState(), tx.PinnedStatus()
		return nil
	}); err != nil {
		return err
	}
	if l.began.IsZero() {
		l.began = now
	}
	pinErr := l.pinStatus(ctx, pinned, settings.PinnedStatus == control.PinnedOn, now)
	state := stored
	seen := cmp.Or(l.seen, now)
	l.seen = now
	state.Progress = state.Progress.Follow(settings.ProgressTimes, seen, now)
	state.Status = state.Status.Follow(settings.StatusTimes, seen, now)
	if state.Digest.Day == "" {
		digest, err := l.firstDigest(now)
		if err != nil {
			return errors.Join(pinErr, err)
		}
		state.Digest = digest
	}
	routine := settings.Routine()
	if !routine {
		state = passedOver(state, now)
	}
	if state != stored {
		if err := l.saveReports(ctx, state); err != nil {
			return errors.Join(pinErr, err)
		}
	}
	if !routine || settings.QuietAt(now) {
		return pinErr
	}
	state, statusErr := l.scheduledStatus(ctx, state, now)
	state, progressErr := l.scheduledProgress(ctx, state, now)
	if progressErr != nil {
		// The decisions may be in that report: they wait for its outcome.
		return errors.Join(pinErr, statusErr, progressErr)
	}
	return errors.Join(pinErr, statusErr, l.decisionDigest(ctx, state, now))
}

func (l *Loop) saveReports(ctx context.Context, s control.ReportState) error {
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error {
		tx.SaveReportState(s)
		return nil
	})
}

// outgoing is a scheduled message and what the stored state is around its
// send: was before it, sending while its outcome is unknown, and sent once
// Telegram took it.
type outgoing struct {
	was, sending, sent control.ReportState
	text               string
	keys               keyboard
}

// once sends o at most once: sending is stored before the send, so nothing
// repeats it. Only a send known to have failed brings was back, for the next
// pass to retry. It returns the state stored.
func (l *Loop) once(ctx context.Context, o outgoing) (control.ReportState, error) {
	if err := l.saveReports(ctx, o.sending); err != nil {
		return o.was, err
	}
	_, err := l.show(ctx, 0, o.text, o.keys)
	// What came of it is kept even when the server is stopping.
	ctx = context.WithoutCancel(ctx)
	// A 5xx may come from in front of Telegram, after it took the message.
	var refused *apiError
	if errors.As(err, &refused) && refused.Code < 500 || errors.Is(err, errUnreached) {
		return o.was, errors.Join(err, l.saveReports(ctx, o.was))
	}
	if err != nil {
		return o.sending, err
	}
	return o.sent, l.saveReports(ctx, o.sent)
}

// judged is s once what it owed at now is dealt with.
func judged(s control.ReportSchedule, now time.Time) control.ReportSchedule {
	s.Owed, s.Judged = false, now
	return s
}

// passedOver is s with each report due at now neither sent nor owed: once they
// are sent again, the next covers the time since the last one passed over. The
// decisions keep their cursor, so that they wait for the next progress report
// asked for, or digest sent.
func passedOver(s control.ReportState, now time.Time) control.ReportState {
	if day, owed := digestOwed(s, now); owed {
		s.Digest.Day = day
	}
	if s.Status.Due(now) {
		s.Status = judged(s.Status, now)
	}
	if s.Progress.Due(now) {
		s.Progress = judged(s.Progress, now)
		s.Progress.Covered = now
	}
	return s
}

// awaitsHosts is whether r was read just after a start, before the hosts were,
// and so lacks the slots and the work ready to start.
func (l *Loop) awaitsHosts(r control.StatusReport, now time.Time) bool {
	return r.HostsAt.IsZero() && now.Sub(l.began) < hostsWait
}

// scheduledStatus sends the status report when one is due, unless nothing is
// going on.
func (l *Loop) scheduledStatus(ctx context.Context, was control.ReportState, now time.Time) (control.ReportState, error) {
	if !was.Status.Due(now) {
		return was, nil
	}
	r, err := l.readStatus()
	if err != nil {
		return was, err
	}
	if l.awaitsHosts(r.StatusReport, now) {
		return was, nil
	}
	next := was
	next.Status = judged(was.Status, now)
	if len(r.Running)+len(r.Stuck)+len(r.Next) == 0 {
		return next, l.saveReports(ctx, next)
	}
	return l.once(ctx, outgoing{was: was, sending: next, sent: next, text: statusMessage(r, l.Dashboard, now.Location()), keys: statusKeys(l.Dashboard)})
}

// scheduledProgress sends the progress report when one is due, over the time
// since the last, unless nothing happened. It takes in the decisions owed when
// they fit whole. Decisions are told by the digest alone, so the report never
// lists one itself.
func (l *Loop) scheduledProgress(ctx context.Context, was control.ReportState, now time.Time) (control.ReportState, error) {
	if !was.Progress.Due(now) {
		return was, nil
	}
	from := was.Progress.Covered
	if from.IsZero() {
		from = now.Add(-control.ProgressPeriod)
	}
	if now.Sub(from) > longest {
		from = now.Add(-longest)
	}
	r, err := l.readProgress(from)
	if err != nil {
		return was, err
	}
	r.Events = slices.DeleteFunc(r.Events, func(e control.ProgressEvent) bool { return e.Kind == control.ProgressDecision })
	o := outgoing{was: was, sending: was, keys: progressKeys(r, l.Dashboard, tapProgress)}
	o.sending.Progress = judged(was.Progress, now)
	o.sending.Progress.Covered = from // the next covers it again, unless it arrives
	o.sent = o.sending
	o.sent.Progress.Covered = r.To
	if uneventful(r) {
		return o.sent, l.saveReports(ctx, o.sent)
	}
	body := progressSections(r, l.Dashboard, now.Location())
	o.text = join(body)
	if day, owed := digestOwed(was, now); owed {
		taken, newest, err := l.decisionsAfter(was.Digest)
		if err != nil {
			return was, err
		}
		decisions, whole := decisionSections(taken, l.Dashboard, was.Digest.Unconfirmed)
		decisions = slices.Concat(body, []section{{text: "\n\n"}}, decisions)
		if len(taken) > 0 && whole && size(decisions) <= MessageLimit {
			o.text, o.keys = join(decisions), progressKeys(r, l.Dashboard, tapNew)
			o.sending.Digest = control.DecisionDigest{Day: day, Cursor: newest, Unconfirmed: true}
			o.sent.Digest = control.DecisionDigest{Day: day, Cursor: newest}
		}
	}
	return l.once(ctx, o)
}

// uneventful is whether nothing happened in r's period: no work, no session,
// and no event but one that was under way throughout.
func uneventful(r control.ProgressReport) bool {
	for _, h := range r.Hosts {
		for _, row := range h.Rows {
			if len(row.Sessions) > 0 {
				return false
			}
		}
	}
	return len(r.Delivered) == 0 && r.Counts == control.ProgressCounts{} &&
		!slices.ContainsFunc(r.Events, func(e control.ProgressEvent) bool { return !e.Earlier || !e.Open })
}

// digestOwed is the day whose decisions are owed at now, and whether they
// are: once a day, from its first progress report, or from digestTime when no
// progress report is scheduled.
func digestOwed(s control.ReportState, now time.Time) (string, bool) {
	times := s.Progress.Times
	if times == control.TimesNone {
		times = digestTime
	}
	day := control.LastTime(times, now).Format(time.DateOnly)
	return day, day > s.Digest.Day
}
