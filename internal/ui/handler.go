package ui

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

//go:embed static
var static embed.FS

// assets are the embedded files the page loads, by route.
var assets = map[string]struct{ file, kind string }{
	"/":             {"static/index.html", "text/html; charset=utf-8"},
	"/app.css":      {"static/app.css", "text/css; charset=utf-8"},
	"/app.js":       {"static/app.js", "text/javascript; charset=utf-8"},
	"/dom.js":       {"static/dom.js", "text/javascript; charset=utf-8"},
	"/delivery.js":  {"static/delivery.js", "text/javascript; charset=utf-8"},
	"/panel.js":     {"static/panel.js", "text/javascript; charset=utf-8"},
	"/history.js":   {"static/history.js", "text/javascript; charset=utf-8"},
	"/metrics.js":   {"static/metrics.js", "text/javascript; charset=utf-8"},
	"/gates.js":     {"static/gates.js", "text/javascript; charset=utf-8"},
	"/slots.js":     {"static/slots.js", "text/javascript; charset=utf-8"},
	"/now.js":       {"static/now.js", "text/javascript; charset=utf-8"},
	"/progress.js":  {"static/progress.js", "text/javascript; charset=utf-8"},
	"/balance.js":   {"static/balance.js", "text/javascript; charset=utf-8"},
	"/settings.js":  {"static/settings.js", "text/javascript; charset=utf-8"},
	"/sessions.js":  {"static/sessions.js", "text/javascript; charset=utf-8"},
	"/writes.js":    {"static/writes.js", "text/javascript; charset=utf-8"},
	"/control.js":   {"static/control.js", "text/javascript; charset=utf-8"},
	"/changes.js":   {"static/changes.js", "text/javascript; charset=utf-8"},
	"/decisions.js": {"static/decisions.js", "text/javascript; charset=utf-8"},
	"/inbox.js":     {"static/inbox.js", "text/javascript; charset=utf-8"},
	"/plans.js":     {"static/plans.js", "text/javascript; charset=utf-8"},
	"/filters.js":   {"static/filters.js", "text/javascript; charset=utf-8"},
	"/theme.js":     {"static/theme.js", "text/javascript; charset=utf-8"},

	"/initiatives.js": {"static/initiatives.js", "text/javascript; charset=utf-8"},

	"/manifest.webmanifest": {"static/manifest.webmanifest", "application/manifest+json"},
	"/icon-192.png":         {"static/icon-192.png", "image/png"},
	"/icon-512.png":         {"static/icon-512.png", "image/png"},

	"/fonts/InterVariable.woff2":       {"static/fonts/InterVariable.woff2", "font/woff2"},
	"/fonts/IBMPlexMono-Regular.woff2": {"static/fonts/IBMPlexMono-Regular.woff2", "font/woff2"},
}

const policy = "default-src 'self'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// filterOf reads the plan list's filter and order from a query string.
func filterOf(q url.Values) Filter {
	return Filter{Repo: q.Get("repo"), State: q.Get("state"), Query: q.Get("q"), Sort: q.Get("sort")}
}

// handler serves the page, its fixed read routes and its write routes,
// same-origin, to requests that name a loopback host or one of names.
func handler(up *upstream, names []string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/gate-report", up.gateReport)
	mux.HandleFunc("GET /api/gate-adoption", up.gateReport)
	mux.HandleFunc("GET /api/status", up.status)
	mux.HandleFunc("GET /api/progress", up.progress)
	for route := range assets {
		pattern := "GET " + route
		if route == "/" {
			pattern += "{$}"
		}
		mux.HandleFunc(pattern, asset)
	}
	mux.HandleFunc("GET /api/overview", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		reply(w, 200, up.overview(r.Context(), filterOf(q)))
	})
	mux.HandleFunc("GET /api/plans", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		env, status := up.plans(r.Context(), filterOf(q), q.Get("cached") == "1")
		reply(w, status, env)
	})
	mux.HandleFunc("GET /api/plans/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !itemID(id, 'p') {
			reply(w, 404, Envelope{Error: "unknown plan"})
			return
		}
		env, status := up.plan(r.Context(), id)
		reply(w, status, env)
	})
	mux.HandleFunc("GET /api/sessions", func(w http.ResponseWriter, r *http.Request) {
		env, status := up.sessions(r.Context())
		reply(w, status, env)
	})
	mux.HandleFunc("GET /api/decisions", func(w http.ResponseWriter, r *http.Request) {
		env, status := up.view(r.Context(), "decisions", func(ctx context.Context) (any, error) {
			out, err := up.call(ctx, control.Request{Op: "decisions"})
			return out.Decisions, err
		})
		reply(w, status, env)
	})
	mux.HandleFunc("GET /api/inbox", func(w http.ResponseWriter, r *http.Request) {
		env, status := up.inbox(r.Context())
		reply(w, status, env)
	})
	mux.HandleFunc("GET /api/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !panelItem(id) {
			reply(w, 404, Envelope{Error: "unknown item"})
			return
		}
		env, status := up.item(r.Context(), id)
		reply(w, status, env)
	})
	mux.HandleFunc("GET /api/items/{id}/preview", up.preview)
	mux.HandleFunc("GET /api/items/{id}/thread", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !panelItem(id) {
			reply(w, 404, Envelope{Error: "unknown item"})
			return
		}
		after, aok := count(r.URL.Query().Get("after"))
		anchor, nok := count(r.URL.Query().Get("anchor"))
		if !aok || !nok {
			reply(w, 400, Envelope{Error: "after and anchor must be update sequences"})
			return
		}
		env, status := up.thread(r.Context(), id, after, anchor)
		reply(w, status, env)
	})
	mux.HandleFunc("GET /api/balance", up.readBalance)
	mux.HandleFunc("GET /api/report-settings", up.reportSettings)
	registerReviewReads(mux, up)
	registerInitiatives(mux, up)
	registerWrites(mux, up)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", policy)
		if !AllowedHost(r.Host, names) {
			http.Error(w, "the dashboard answers only to a loopback host name, its Tailscale names or its --host", http.StatusMisdirectedRequest)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
		case http.MethodPost:
			if status, msg := refuseWrite(r); status != 0 {
				http.Error(w, msg, status)
				return
			}
		default:
			h.Set("Allow", "GET, HEAD, POST")
			http.Error(w, "the dashboard takes GET, HEAD and POST", http.StatusMethodNotAllowed)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func asset(w http.ResponseWriter, r *http.Request) {
	a := assets[r.URL.Path]
	b, err := fs.ReadFile(static, a.file)
	if err != nil {
		http.Error(w, "missing asset", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", a.kind)
	_, _ = w.Write(b)
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// itemID accepts an engine ID with the given prefix, such as p7.
func itemID(id string, prefix byte) bool {
	return len(id) > 1 && id[0] == prefix && control.Number(id) > 0
}

// panelItem accepts the ID of a plan or a task, the items with a thread.
func panelItem(id string) bool { return itemID(id, 'p') || itemID(id, 't') }

// count parses an optional non-negative sequence; empty is zero.
func count(s string) (int, bool) {
	if s == "" {
		return 0, true
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0 && n < 1<<31
}

// AllowedHost reports whether a Host header names a loopback host or one of
// names (the --host name, and the Tailscale addresses and names), on any port.
func AllowedHost(hostport string, names []string) bool {
	if LoopbackHost(hostport) {
		return true
	}
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	for _, name := range names {
		if name != "" && strings.EqualFold(host, name) {
			return true
		}
	}
	return false
}

// LoopbackHost reports whether a Host header or listen address names this
// machine's loopback interface. It refuses other names, which defeats DNS
// rebinding, and accepts any port, so an SSH tunnel works.
func LoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
