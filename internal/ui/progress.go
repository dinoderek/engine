package ui

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// progress reads the progress report of a period, whose bounds are written as
// engine report progress takes them.
func (u *upstream) progress(w http.ResponseWriter, r *http.Request) {
	req := control.Request{Op: control.OpProgress}
	for _, bound := range []struct {
		name  string
		value *time.Time
	}{{"since", &req.Since}, {"until", &req.Until}} {
		at, ok := control.PeriodTime(r.URL.Query().Get(bound.name), u.now())
		if !ok {
			reply(w, 400, Envelope{Error: bound.name + " must be a date, an RFC 3339 time or an age such as 12h"})
			return
		}
		*bound.value = at
	}
	env, status := u.fresh(r.Context(), func(ctx context.Context) (any, error) {
		got, err := u.call(ctx, req)
		if err == nil && got.Progress == nil {
			err = errors.New("the control server sent no progress")
		}
		return got.Progress, err
	})
	reply(w, status, env)
}

func (u *upstream) status(w http.ResponseWriter, r *http.Request) {
	env, status := u.fresh(r.Context(), func(ctx context.Context) (any, error) {
		got, err := u.call(ctx, control.Request{Op: control.OpStatus})
		if err == nil && got.Status == nil {
			err = errors.New("the control server sent no status")
		}
		return got.Status, err
	})
	reply(w, status, env)
}

func (u *upstream) reportSettings(w http.ResponseWriter, r *http.Request) {
	env, status := u.fresh(r.Context(), func(ctx context.Context) (any, error) {
		got, err := u.call(ctx, control.Request{Op: control.OpReportSettings})
		if err == nil && got.ReportSettings == nil {
			err = errors.New("the control server sent no report settings")
		}
		return got.ReportSettings, err
	})
	reply(w, status, env)
}
