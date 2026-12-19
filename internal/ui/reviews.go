package ui

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

type dashboardRound struct {
	control.ReviewRound
	ReportHTML string `json:"report_html"`
}

type dashboardReviews struct {
	Rounds []dashboardRound      `json:"rounds"`
	Audits []control.ReviewAudit `json:"audits"`
}

func reviewView(got control.Response) dashboardReviews {
	view := dashboardReviews{Rounds: make([]dashboardRound, 0, len(got.Reviews)), Audits: got.Audits}
	for _, round := range got.Reviews {
		html := RenderMarkdown(round.Report)
		round.Report = ""
		view.Rounds = append(view.Rounds, dashboardRound{ReviewRound: round, ReportHTML: html})
	}
	return view
}

func registerReviewReads(mux *http.ServeMux, up *upstream) {
	mux.HandleFunc("GET /api/tasks/{id}/reviews", up.taskHistory("reviews"))
	mux.HandleFunc("GET /api/tasks/{id}/timeline", up.taskHistory("timeline"))
	mux.HandleFunc("GET /api/review-metrics", up.metrics)
}

func (u *upstream) taskHistory(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !itemID(id, 't') {
			reply(w, 404, Envelope{Error: "unknown task"})
			return
		}
		env, status := u.fresh(r.Context(), func(ctx context.Context) (any, error) {
			got, err := u.call(ctx, control.Request{Op: op, ID: id})
			switch {
			case err != nil:
				return nil, err
			case op == "reviews":
				return reviewView(got), nil
			case got.Timeline == nil:
				return nil, errors.New("the control server sent no timeline")
			default:
				return got.Timeline, nil
			}
		})
		reply(w, status, env)
	}
}

func (u *upstream) metrics(w http.ResponseWriter, r *http.Request) {
	filter, err := metricsFilter(r.URL.Query())
	if err != nil {
		reply(w, 400, Envelope{Error: err.Error()})
		return
	}
	env, status := u.fresh(r.Context(), func(ctx context.Context) (any, error) {
		got, err := u.call(ctx, control.Request{Op: "review-metrics", Filter: &filter})
		if err == nil && got.Metrics == nil {
			err = errors.New("the control server sent no review metrics")
		}
		return got.Metrics, err
	})
	reply(w, status, env)
}

func metricsFilter(q url.Values) (control.ReviewFilter, error) {
	f := control.ReviewFilter{Repo: q.Get("repo"), Plan: q.Get("plan"), Model: q.Get("model")}
	for _, bound := range []struct {
		name  string
		value *time.Time
	}{{"since", &f.Since}, {"until", &f.Until}} {
		if date := q.Get(bound.name); date != "" {
			t, err := time.Parse(time.DateOnly, date)
			if err != nil {
				return f, errors.New(bound.name + " must be a date (YYYY-MM-DD)")
			}
			*bound.value = t
		}
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && !f.Since.Before(f.Until) {
		return f, errors.New("the start date must be before the end date")
	}
	return f, nil
}
