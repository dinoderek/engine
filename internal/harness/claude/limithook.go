package claude

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

type limitEvent struct {
	Event        string          `json:"hook_event_name"`
	Error        string          `json:"error"`
	ResetsAt     json.RawMessage `json:"resets_at"`
	Details      json.RawMessage `json:"error_details"`
	Notification string          `json:"notification_type"`
	SessionID    string          `json:"session_id"`
}

// recordLimit is the `limit` entry: it keeps the run's limit marker
// (LimitFile) and records each stop's complete input in the run's
// limits.jsonl. No run directory means this is not an engine run. Claude
// Code resumes a limited session itself (autoContinueAtUsageLimit, left on),
// so a prompt or its auto-resume notification clears the marker.
func recordLimit(in io.Reader, dir string, now time.Time) error {
	if dir == "" {
		return nil
	}
	var raw json.RawMessage
	if err := json.NewDecoder(in).Decode(&raw); err != nil {
		return err
	}
	var e limitEvent
	if err := json.Unmarshal(raw, &e); err != nil {
		return err
	}
	if session.ForeignConversation(dir, e.SessionID) {
		return nil // a child process's limit is not the window's
	}
	file := filepath.Join(dir, LimitFile)
	switch e.Event {
	case "StopFailure":
		if e.Error != "rate_limit" && e.Error != "billing_error" {
			return nil
		}
		r := Limit{Since: now.Unix(), ResetsAt: limitReset(e, raw, dir, now), Error: e.Error}
		if err := logLimit(dir, r, raw); err != nil {
			return err
		}
		return replaceLimit(file, r)
	case "UserPromptSubmit":
		return removeLimit(file)
	case "Notification":
		return notifyLimit(file, e.Notification)
	}
	return nil
}

// limitReset is a usage stop's reset: the hook's own value, then its
// details', then the newest quota reading's, then a "resets <time>" in the
// stop's message, read in now's zone (the host's) as the next such time.
// Zero is unknown.
func limitReset(e limitEvent, raw json.RawMessage, dir string, now time.Time) int64 {
	if reset := resetTime(e.ResetsAt); reset > 0 {
		return reset
	}
	var details struct {
		ResetsAt json.RawMessage `json:"resets_at"`
	}
	if json.Unmarshal(e.Details, &details) == nil {
		if reset := resetTime(details.ResetsAt); reset > 0 {
			return reset
		}
	}
	if reset := quotaReset(dir); reset > 0 {
		return reset
	}
	return messageReset(raw, now)
}

// quotaReset is the latest reset of an exhausted window in the run's quota
// reading, else the five-hour window's, else zero.
func quotaReset(dir string) int64 {
	var q quotaReading
	data, _ := os.ReadFile(filepath.Join(dir, session.QuotaFile))
	if json.Unmarshal(data, &q) != nil {
		return 0
	}
	var reset int64
	for _, w := range q.Windows {
		if w.Used >= 100 {
			reset = max(reset, w.ResetsAt)
		}
	}
	if reset == 0 {
		reset = q.Windows["five_hour"].ResetsAt
	}
	return reset
}

func notifyLimit(file, kind string) error {
	switch kind {
	case "quota_auto_resume_fired":
		return removeLimit(file)
	case "quota_auto_resume_stale", "quota_auto_resume_disabled":
		data, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		var r Limit
		if err := json.Unmarshal(data, &r); err != nil {
			return err
		}
		r.Notification = kind
		return replaceLimit(file, r)
	}
	return nil
}

func removeLimit(file string) error {
	err := os.Remove(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func replaceLimit(file string, r Limit) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".limit-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err = tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

func logLimit(dir string, r Limit, raw json.RawMessage) error {
	f, err := os.OpenFile(filepath.Join(dir, "limits.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(struct {
		Limit
		Input json.RawMessage `json:"input"`
	}{r, raw})
	return errors.Join(err, f.Close())
}

// resetTime accepts epoch seconds or an explicit timestamp. An unfamiliar
// reset value leaves the quota fallback available and the raw input logged.
func resetTime(raw json.RawMessage) int64 {
	var seconds int64
	if json.Unmarshal(raw, &seconds) == nil {
		return max(seconds, 0)
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		return max(seconds, 0)
	}
	if at, err := time.Parse(time.RFC3339, value); err == nil {
		return max(at.Unix(), 0)
	}
	return 0
}
