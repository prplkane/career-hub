package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"careerhub.local/backend/internal/agent/browserapply"
	"careerhub.local/backend/internal/applications/daily"
)

func browserCommand(path string) string {
	cmd, ok := strings.CutPrefix(path, "/api/agent/")
	if ok && browserapply.Command(cmd) {
		return cmd
	}
	return ""
}

// The owner-only client can ask for one page plan. The renderer can manage
// the bank, but cannot run these commands or grant itself a CLI token.
func (h *handler) serveBrowserAgent(w http.ResponseWriter, r *http.Request, cmd string) {
	if h.application.Browser == nil || r.Method != http.MethodPost || r.URL.RawQuery != "" || r.URL.ForceQuery {
		sendError(w, 404, "RESOURCE_NOT_FOUND", "Route not found")
		return
	}
	if !h.isAgentToken(r.Header.Get(CapabilityHeader)) {
		sendError(w, 403, "AGENT_BROWSER_DISABLED", "Use the local agent client")
		return
	}
	q := browserapply.Request{Command: cmd}
	_, code, _ := materialJSONCheckedLimit(r, func(raw []byte) bool {
		return applicationScalarJSON(raw) && uniqueJobDetailsJSON(raw) && json.Unmarshal(raw, &q) == nil && browserShape(raw, q)
	}, browserapply.MaxBody)
	if code != "" {
		sendError(w, 400, "AGENT_BROWSER_INVALID", "Invalid browser request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	h.applicationCallUnlocked(w, ctx, http.StatusOK, func() (*ApplicationOutcome, *ApplicationError) {
		reply, e := h.application.Browser(ctx, q)
		if e != nil {
			code := "AGENT_BROWSER_UNAVAILABLE"
			switch e {
			case daily.ErrBrowserOff, daily.ErrBrowserEmail, daily.ErrBrowserTarget, daily.ErrBrowserLimit, daily.ErrBrowserMemory:
				code = e.Error()
			case daily.ErrInvalid:
				code = "AGENT_BROWSER_INVALID"
			case daily.ErrChanged:
				code = "AGENT_BROWSER_CHANGED"
			case daily.ErrCapacity:
				code = "AGENT_BROWSER_CAPACITY"
			}
			return &ApplicationOutcome{}, &ApplicationError{Code: code}
		}
		raw, e := json.Marshal(reply)
		if e != nil || len(raw) > browserapply.MaxReply {
			return &ApplicationOutcome{}, &ApplicationError{Code: "AGENT_BROWSER_UNAVAILABLE"}
		}
		return &ApplicationOutcome{Result: raw}, nil
	})
}

func browserShape(raw []byte, q browserapply.Request) bool {
	switch q.Command {
	case browserapply.Queue:
		return exactDailyObject(raw, "include_email", "offset") != nil
	case browserapply.Start:
		if q.JobID != "" {
			return exactDailyObject(raw, "job_id") != nil
		}
		return exactDailyObject(raw, "url", "title", "company", "text") != nil
	case browserapply.Remember:
		fields := exactDailyObject(raw, "entry", "confirmed")
		return q.Confirmed && exactDailyObject(fields["entry"], "question", "answer") != nil
	case browserapply.Form:
		fields := exactDailyObject(raw, "job_id", "url", "fields")
		var rows []json.RawMessage
		if q.JobID == "" || json.Unmarshal(fields["fields"], &rows) != nil || len(rows) == 0 || len(rows) != len(q.Fields) {
			return false
		}
		for i, row := range rows {
			keys := []string{"kind", "label"}
			if kind := q.Fields[i].Kind; kind == "select" || kind == "radio" {
				keys = append(keys, "choices")
			}
			if exactDailyObject(row, keys...) == nil {
				return false
			}
		}
		return true
	}
	return false
}

func (h *handler) serveAnswerMemory(w http.ResponseWriter, r *http.Request) {
	if h.application.Helper == nil || r.URL.RawQuery != "" || r.URL.ForceQuery || (r.Method != http.MethodGet && r.Method != http.MethodPost) {
		sendError(w, 404, "RESOURCE_NOT_FOUND", "Route not found")
		return
	}
	op := "answers.load"
	payload := map[string]any{}
	if r.Method == http.MethodPost {
		_, code, _ := materialJSONCheckedLimit(r, func(raw []byte) bool {
			if !applicationScalarJSON(raw) || !uniqueJobDetailsJSON(raw) || json.Unmarshal(raw, &payload) != nil {
				return false
			}
			keys := []string{"action", "answer_id", "expected_revision"}
			switch payload["action"] {
			case "remember":
				if payload["confirmed"] != true || exactDailyObject(raw, "action", "confirmed", "question", "value") == nil {
					return false
				}
				op = "answers.remember"
				delete(payload, "confirmed")
				return true
			case "edit":
				op = "answers.edit"
				keys = append(keys, "question", "value_kind", "value")
			case "forget":
				op = "answers.delete"
			default:
				return false
			}
			return exactDailyObject(raw, keys...) != nil
		}, 16<<10)
		if code != "" {
			sendError(w, 400, "APPLICATION_ANSWER_INVALID", "Invalid saved answer")
			return
		}
		delete(payload, "action")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	h.applicationCallUnlocked(w, ctx, http.StatusOK, func() (*ApplicationOutcome, *ApplicationError) {
		return h.application.Helper(ctx, op, payload)
	})
}
