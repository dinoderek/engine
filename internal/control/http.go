package control

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// maxBody bounds a request, and maxGateBody a gate-submit's: a record of up
// to gate.MaxSize bytes, which its JSON string escapes.
const (
	maxBody     = 2 << 20
	maxGateBody = 3 * gate.MaxSize
)

// Handler exposes one versioned command endpoint. Storage errors stay server-side.
func Handler(service Service, operatorToken string, logf func(string, ...any)) http.Handler {
	uploads, reads := make(places, maxObservationUploads), make(places, maxObservationReads)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path != "/v1/command" {
			http.NotFound(w, r)
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		a, err := service.Authenticate(token, operatorToken)
		if err != nil {
			httpFailure(w, err, logf)
			return
		}
		req, leave, err := uploads.decode(w, r)
		defer leave()
		if err != nil {
			httpFailure(w, err, logf)
			return
		}
		if req.Op == OpObservationRead { // its place is kept until the reply is sent
			done, err := reads.enter()
			if err != nil {
				httpFailure(w, err, logf)
				return
			}
			defer done()
		}
		out, err := service.Execute(a, req)
		if err != nil {
			httpFailure(w, err, logf)
			return
		}
		if err = json.NewEncoder(w).Encode(out); err != nil && logf != nil {
			logf("write control response: %v", err)
		}
	})
}

// decodeRequest reads one JSON request of at most maxBody bytes, or
// maxGateBody for a gate-submit and maxObservationBody for an upload that
// opens as one; a longer one is a 413.
func decodeRequest(w http.ResponseWriter, r *http.Request, upload bool) (Request, error) {
	var req Request
	limit := int64(maxGateBody)
	if upload {
		limit = maxObservationBody
	}
	body := &counting{r: http.MaxBytesReader(w, r.Body, limit)}
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, requestProblem(err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		if _, long := errors.AsType[*http.MaxBytesError](err); long {
			return req, requestProblem(err)
		}
		return req, problem(400, "one JSON request is required")
	}
	if body.n > maxBody && req.Op != "gate-submit" && (!upload || req.Op != OpObservationSubmit) {
		return req, problem(413, "a request is at most %d bytes", maxBody)
	}
	return req, nil
}

// counting counts the bytes read through it.
type counting struct {
	r io.Reader
	n int64
}

func (c *counting) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// requestProblem is a request the server cannot decode. A field it does not
// know usually comes from a client newer than the server, so the error says
// to upgrade the server rather than leave a bare "invalid JSON".
func requestProblem(err error) error {
	if long, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return problem(413, "a request is at most %d bytes", long.Limit)
	}
	if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return problem(400, "invalid request JSON: this server does not know the field %s, which a newer client sends; upgrade engine serve to the client's build (engine version)", field)
	}
	return problem(400, "invalid request JSON")
}

func httpFailure(w http.ResponseWriter, err error, logf func(string, ...any)) {
	status, body := 500, map[string]string{"error": "control storage operation failed"}
	var p *Problem
	if errors.As(err, &p) {
		status, body["error"] = p.Status, p.Message
		if p.Reason != "" {
			body["reason"] = p.Reason
		}
	} else if logf != nil {
		logf("control operation: %v", err)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// Client communicates only with its configured endpoint, with a bounded request.
type Client struct {
	URL, Token string
	HTTP       *http.Client
}

// Call retries an uncertain delivery once using the same idempotency key.
func (c Client) Call(ctx context.Context, r Request) (Response, error) {
	if r.Op == "decisions" {
		return c.decisionPages(ctx, r)
	}
	if r.Op == OpFileList || r.Op == OpFileSuperseded || r.Op == OpMeasureList || r.Op == OpInitiative || r.Op == OpLoad {
		return c.recordPages(ctx, r)
	}
	return c.callPage(ctx, r)
}
func (c Client) callPage(ctx context.Context, r Request) (Response, error) {
	if _, err := Endpoint(c.URL); err != nil {
		return Response{}, err
	}
	if r.Key == "" {
		r.Key = Secret()
	}
	body, err := json.Marshal(r)
	if err != nil {
		return Response{}, err
	}
	var out Response
	for attempt := 0; attempt < 2; attempt++ {
		var retry bool
		out, retry, err = c.once(ctx, body)
		if err == nil || !retry || ctx.Err() != nil {
			return out, err
		}
	}
	return out, fmt.Errorf("%w (request key %s; retry with the same key)", err, r.RetryKey())
}

func (c Client) once(ctx context.Context, body []byte) (Response, bool, error) {
	return c.post(ctx, body, maxBody)
}

// post sends body once, reads a reply of at most limit bytes, and reports
// whether a failure may be worth another try.
func (c Client) post(ctx context.Context, body []byte, limit int64) (Response, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+"/v1/command", bytes.NewReader(body))
	if err != nil {
		return Response{}, false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if c.HTTP != nil {
		client = *c.HTTP
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		if client.Timeout == 0 {
			client.Timeout = 30 * time.Second
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Response{}, true, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var failure struct{ Error, Reason string }
		if err = json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&failure); err != nil || failure.Error == "" {
			failure.Error = http.StatusText(resp.StatusCode)
		}
		return Response{}, resp.StatusCode >= 500, &Problem{Status: resp.StatusCode, Message: failure.Error, Reason: failure.Reason}
	}
	var out Response
	if err = json.NewDecoder(io.LimitReader(resp.Body, limit)).Decode(&out); err != nil {
		return out, true, fmt.Errorf("read control response: %w", err)
	}
	return out, false, nil
}

// Endpoint refuses embedded credentials, URL arguments and unsupported transports.
func Endpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("server URL must be an http(s) origin without credentials or a path")
	}
	return u, nil
}

// ReadCredential refuses credentials exposed to other users.
func ReadCredential(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("credential must be a regular file readable only by its owner (chmod 600)")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(b))
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("credential must contain at least 32 non-whitespace characters")
	}
	return token, nil
}

func sameSecret(a, b string) bool {
	ah, bh := digest([]byte(a)), digest([]byte(b))
	return subtle.ConstantTimeCompare([]byte(ah), []byte(bh)) == 1
}
