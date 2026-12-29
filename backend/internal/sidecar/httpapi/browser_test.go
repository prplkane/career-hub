package httpapi

import (
	"careerhub.local/backend/internal/agent/browserapply"
	"careerhub.local/backend/internal/applications/daily"
	"context"
	"testing"
)

func TestBrowserScopesAndStrictPayloads(t *testing.T) {
	h, ui, spy := applicationFixture(t)
	agent, _ := AgentToken(h)
	var n int
	h.(*handler).application.Browser = func(_ context.Context, q browserapply.Request) (browserapply.Reply, error) {
		n++
		if q.JobID == "old" {
			return browserapply.Reply{}, daily.ErrBrowserTarget
		}
		return browserapply.Reply{Schema: 1, Command: q.Command, Result: "ok"}, nil
	}
	const root = "/api/agent/"
	response(t, h, request("GET", "/api/answer-memory", agent), 403)
	response(t, h, materialPost("/api/answer-memory", agent, `{"action":"forget","answer_id":"a","expected_revision":"b"}`), 403)
	response(t, h, materialPost("/api/daily-applications", agent, `{"action":"enable_browser","revision":0}`), 403)
	for _, route := range []string{"browser-submit", "browser-form/more", "remember-answer/", "browser-settings", "answer-memory"} {
		response(t, h, materialPost(root+route, agent, `{}`), 403)
	}
	for _, test := range []struct{ cmd, raw string }{
		{"browser-queue", `{"offset":0,"include_email":null}`},
		{"browser-queue", `{"include_email":false,"Include_Email":true,"offset":0}`},
		{"browser-start", `{"job_id":"a","url":"https://example.test/a"}`},
		{"browser-start", `{"job_id":"a","submit":true}`},
		{"browser-form", `{"job_id":"a","url":"u","fields":[{"label":"Shift","kind":"text","value":"x"}]}`},
		{"browser-form", `{"job_id":"a","url":"u","fields":[{"label":"Shift","Label":"Name","kind":"text"}]}`},
		{"browser-form", `{"job_id":"a","url":"u","fields":[{"label":"Shift","kind":"radio"}]}`},
		{"remember-answer", `{"confirmed":false,"entry":{"question":"Shift?","answer":"x"}}`},
		{"remember-answer", `{"confirmed":true,"entry":{"question":"Shift?","answer":"x","answer":"y"}}`},
		{"remember-answer", `{"confirmed":true,"entry":{"question":"Shift?","answer":"x","replace":true}}`},
	} {
		response(t, h, materialPost(root+test.cmd, agent, test.raw), 400)
	}
	for _, raw := range []string{`{"action":"load"}`, `{"action":"remember","question":"Shift?","value":"Evening"}`, `{"action":"edit","question":"Shift?"}`, `{"action":"forget","answer_id":"a"}`} {
		response(t, h, materialPost("/api/answer-memory", ui, raw), 400)
	}
	if n != 0 || len(spy.calls) != 0 {
		t.Fatal("invalid input reached an owner")
	}
	for cmd, raw := range map[string]string{
		"browser-queue":   `{"offset":0,"include_email":false}`,
		"browser-start":   `{"job_id":"a"}`,
		"browser-form":    `{"job_id":"a","url":"u","fields":[{"label":"Shift","kind":"radio","choices":["a","b"]}]}`,
		"remember-answer": `{"confirmed":true,"entry":{"question":"Shift?","answer":"x"}}`,
	} {
		response(t, h, request("GET", root+cmd, agent), 403)
		response(t, h, materialPost(root+cmd, ui, raw), 403)
		fromWeb := materialPost(root+cmd, agent, raw)
		fromWeb.Header.Set("Origin", "http://127.0.0.1:8766")
		response(t, h, fromWeb, 403)
		resp := response(t, h, materialPost(root+cmd, agent, raw), 200)
		if resp["command"] != cmd {
			t.Fatal("mismatched command")
		}
	}
	if n != 4 {
		t.Fatal("missing agent calls")
	}
	resp := response(t, h, materialPost(root+"browser-start", agent, `{"job_id":"old"}`), 409)
	if resp["error_code"] != "AGENT_BROWSER_JOB_MISMATCH" {
		t.Fatal("wrong failure code")
	}
	response(t, h, request("GET", "/api/answer-memory", ui), 200)
	response(t, h, materialPost("/api/answer-memory", ui, `{"action":"remember","confirmed":true,"question":"Shift?","value":"Evenings"}`), 200)
	if spy.calls[0] != "answers.load" || spy.calls[1] != "answers.remember" || len(spy.fields) != 2 {
		t.Fatal("memory operation malformed")
	}
}
