package httpapi

import (
	"context"
	"encoding/json"
	"testing"

	"careerhub.local/backend/internal/applications/daily"
)

func TestDailyRouteUIOnly(t *testing.T) {
	const path = "/api/daily-applications"
	h, ui, _ := applicationFixture(t)
	agent, ok := AgentToken(h)
	if !ok {
		t.Fatal("missing agent token")
	}
	var calls []string
	h.(*handler).application.Daily = func(_ context.Context, q daily.Request) (json.RawMessage, error) {
		calls = append(calls, q.Action)
		if q.Action == "answer" {
			return nil, daily.ErrChanged
		}
		return json.RawMessage(`{"accepted":true}`), nil
	}
	response(t, h, request("GET", path, agent), 403)
	response(t, h, materialPost(path, agent, `{"action":"run","revision":0}`), 403)
	response(t, h, request("GET", path+"?anything=1", ui), 404)
	response(t, h, appPut(path, ui, `{}`), 404)
	for _, bad := range []string{
		`{"action":"run","revision":null}`, `{"action":"run","revision":0,"recipient":"someone@example.test"}`,
		`{"action":"tick","action":"run","revision":0}`, `{"action":"run","revision":1.5}`,
		`{"action":"submit","revision":0}`, `{"action":"configure","revision":1,"settings":{"enabled":true,"extra":1}}`,
		`{"action":"arm","revision":1,"authorization":{"confirm":false,"confirm":true}}`,
		`{"action":"arm","revision":1,"authorization":{"sender":"test@example.test","password":"sample","rules":[{"company":"Example","recipient":"jobs@example.test"}],"Confirm":true,"confirm":false}}`,
		`{"action":"arm","revision":1,"authorization":{"sender":"test@example.test","password":"sample","rules":[{"company":"Example","Recipient":"jobs@example.test"}],"confirm":true}}`,
		`{"action":"answer","revision":1,"job_id":"x","answers":["\ud800"]}`,
		`{"action":"deliver","revision":1,"job_id":"x"}`, `{"action":"deliver","revision":1,"job_id":"x","confirmed_delivery":true,"to":"other@example.test"}`,
	} {
		response(t, h, materialPost(path, ui, bad), 400)
	}
	if len(calls) != 0 {
		t.Fatal("invalid request reached owner")
	}
	response(t, h, request("GET", path, ui), 200)
	response(t, h, materialPost(path, ui, `{"action":"run","revision":1}`), 200)
	response(t, h, materialPost(path, ui, `{"action":"answer","revision":1,"job_id":"x","answers":["test"]}`), 409)
	if len(calls) != 3 || calls[0] != "view" || calls[1] != "run" {
		t.Fatal("missing daily actions")
	}
}
