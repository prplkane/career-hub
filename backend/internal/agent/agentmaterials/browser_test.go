package agentmaterials

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"careerhub.local/backend/internal/agent/browserapply"
)

func TestBrowserClientChecksScopeAndReplies(t *testing.T) {
	const form = `{"job_id":"one","url":"https://example.test/one","fields":[{"label":"Shift","kind":"radio","choices":["Day","Night"]}]}`
	const expected = `{"schema_version":1,"command":"browser-form","result":"ready","job_id":"one","remaining":0,"fields":[{"index":1,"action":"fill","source":"saved","value":"Day"}]}`
	for _, c := range []struct{ name, reply, code string }{
		{"disabled", "", "AGENT_MATERIAL_CAPABILITY_REQUIRED"},
		{"valid", expected, ""},
		{"changed job", strings.Replace(expected, "one", "two", 1), "AGENT_BROWSER_RESPONSE_INVALID"},
		{"unavailable option", strings.Replace(expected, "Day", "Friday", 1), "AGENT_BROWSER_RESPONSE_INVALID"},
		{"wrong index", strings.Replace(expected, "index\":1", "index\":0", 1), "AGENT_BROWSER_RESPONSE_INVALID"},
		{"private review", strings.Replace(expected, "fill", "review", 1), "AGENT_BROWSER_RESPONSE_INVALID"},
		{"extra data", strings.Replace(expected, "{", `{"extra":"sensitive",`, 1), "AGENT_BROWSER_RESPONSE_INVALID"},
		{"wrong draft", strings.Replace(expected, "saved", "draft", 1), "AGENT_BROWSER_RESPONSE_INVALID"},
	} {
		t.Run(c.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Career-Hub-Token") != "test-session" {
					t.Error("missing token")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "GET /api/session":
					flag := 0
					if c.reply != "" {
						flag = 1
					}
					fmt.Fprintf(w, `{"client":"browser","capabilities":{"browser_applications":%d}}`, flag)
				case "POST /api/agent/browser-form":
					if c.reply == "" {
						t.Error("request without capability")
					}
					var value browserapply.Request
					if json.NewDecoder(r.Body).Decode(&value) != nil || value.JobID != "one" {
						t.Error("invalid request")
					}
					fmt.Fprint(w, c.reply)
				default:
					t.Error("unexpected local call")
				}
			}))
			defer server.Close()
			client := &Client{origin: server.URL, http: server.Client(), token: "test-session"}
			got, e := client.Run(context.Background(), Request{Command: browserapply.Form, Payload: []byte(form)})
			if e != nil && (e.Code != c.code || len(got) != 0) || e == nil && (c.code != "" || string(got) != expected) {
				t.Fatal("unexpected result")
			}
		})
	}
	in := browserapply.Request{Command: browserapply.Remember}
	out := browserapply.Reply{Schema: 1, Command: in.Command, Result: "remembered", Fields: []browserapply.Decision{{Value: "unexpected"}}}
	if validBrowserReply(in, out) {
		t.Fatal("receipt leaked answers")
	}
}
