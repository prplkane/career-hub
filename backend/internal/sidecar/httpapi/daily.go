package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"careerhub.local/backend/internal/applications/daily"
)

// This path is local UI only. It is intentionally absent from the extension
// and agent route lists. No URL, destination or content comes from a tick.
func (h *handler) serveDaily(w http.ResponseWriter, r *http.Request) {
	if h.application.Daily == nil || r.URL.RawQuery != "" || r.URL.ForceQuery || r.Method != "POST" && r.Method != "GET" {
		sendError(w, 404, "RESOURCE_NOT_FOUND", "Route not found")
		return
	}
	q := daily.Request{Action: "view"}
	if r.Method == "POST" {
		q = daily.Request{}
		fields, code, _ := materialJSONCheckedLimit(r, func(raw []byte) bool {
			if !applicationScalarJSON(raw) || !uniqueJobDetailsJSON(raw) {
				return false
			}
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			return d.Decode(&q) == nil
		}, 512<<10)
		if code != "" || !validDailyFields(q.Action, fields) {
			sendError(w, 400, "DAILY_INVALID", "Invalid daily application request")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	// Daily serializes its own work. Do not hold the shared HTTP reader lock
	// while waiting for the public board or the SMTP server.
	h.applicationCallUnlocked(w, ctx, http.StatusOK, func() (*ApplicationOutcome, *ApplicationError) {
		raw, err := h.application.Daily(ctx, q)
		if err != nil {
			code := "DAILY_UNAVAILABLE"
			switch err {
			case daily.ErrChanged, daily.ErrAuthorization, daily.ErrCapacity, daily.ErrInvalid:
				code = err.Error()
			}
			return &ApplicationOutcome{}, &ApplicationError{Code: code}
		}
		return &ApplicationOutcome{Result: raw}, nil
	})
}

// encoding/json also accepts case-insensitive struct field names. Require
// the exact wire keys so a second spelling can never override a toggle.
func exactDailyObject(raw json.RawMessage, keys ...string) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != len(keys) || !materialKeys(fields, keys...) {
		return nil
	}
	for _, value := range fields {
		if string(value) == "null" {
			return nil
		}
	}
	return fields
}

func validDailyFields(action string, fields map[string]json.RawMessage) bool {
	keys := []string{"action", "revision"}
	switch action {
	case "configure":
		keysForSettings := []string{"enabled", "limit", "titles", "exclude", "greenhouse", "resume_id", "introduction"}
		// Accept the original calendar-only shape or the exact new one.
		if exactDailyObject(fields["settings"], keysForSettings...) == nil &&
			exactDailyObject(fields["settings"], append(keysForSettings, "rolling")...) == nil {
			return false
		}
		keys = append(keys, "settings")
	case "arm":
		auth := exactDailyObject(fields["authorization"], "sender", "password", "rules", "confirm")
		var rules []json.RawMessage
		if auth == nil || json.Unmarshal(auth["rules"], &rules) != nil || len(rules) == 0 || len(rules) > 10 {
			return false
		}
		for _, rule := range rules {
			if exactDailyObject(rule, "company", "recipient") == nil {
				return false
			}
		}
		keys = append(keys, "authorization")
	case "check_board":
		if exactDailyObject(fields["filter"], "token", "company", "titles", "exclude", "location") == nil {
			return false
		}
		keys = append(keys, "filter")
	case "run", "refresh", "tick", "disarm", "pause", "forget_board", "disable_board", "enable_board", "disable_browser":
	case "enable_browser":
		keys = append(keys, "include_email")
	case "answer", "append":
		keys = append(keys, "job_id", "answers")
	case "deliver":
		keys = append(keys, "job_id", "confirmed_delivery")
	case "confirm":
		keys = append(keys, "job_id", "confirmed_submitted")
	case "skip", "retry", "confirmed_unsent":
		keys = append(keys, "job_id")
	default:
		return false
	}
	if len(fields) != len(keys) || !materialKeys(fields, keys...) {
		return false
	}
	for _, value := range fields {
		if string(value) == "null" {
			return false
		}
	}
	return true
}
