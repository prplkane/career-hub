package publicjobresolver

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"testing"
)

const greenhouseJob = "https://job-boards.greenhouse.io/example/jobs/123?ref=ignored#part"
const formFixture = `{"id":123,"questions":[
 {"required":true,"label":"First name","fields":[{"type":"input_text"}]},
 {"required":false,"label":"Optional","fields":[{"type":"input_text"}]},
 {"required":true,"label":"Resume","fields":[{"type":"input_file"},{"type":"textarea"}]},
 {"required":true,"label":"Preferred office?","fields":[{"type":"multi_value_single_select","values":[{"label":"Remote"},{"label":"Local"}]}]}],
 "data_compliance":[{"requires_consent":true}]}`

func TestGreenhouseOriginAndForm(t *testing.T) {
	calls, closes := 0, 0
	tx := transport{lookup: publicLookup, one: func(_ context.Context, x target, _ netip.Addr) (*http.Response, func(), *Error) {
		calls++
		if !x.jsonBoard || x.host != "boards-api.greenhouse.io" || x.scheme != "https" || x.request != "/v1/boards/example/jobs/123?questions=true" {
			t.Fatal("unexpected board request")
		}
		return fakeResponse(200, http.Header{"Content-Type": {"application/json; charset=utf-8"}}, formFixture), func() { closes++ }, nil
	}}
	for _, bad := range []string{"http://boards.greenhouse.io/x/jobs/1", "https://boards.greenhouse.io.invalid/x/jobs/1", "https://x:@boards.greenhouse.io/x/jobs/1", "https://boards.greenhouse.io/a%2Fb/jobs/1", "https://boards.greenhouse.io/x/jobs/1/application", "https://127.0.0.1/x/jobs/1", "https://boards.greenhouse.io/x/jobs/0"} {
		if _, e := tx.greenhouse(t.Context(), bad); e == nil {
			t.Error("accepted untrusted board")
		}
	}
	form, e := tx.greenhouse(t.Context(), greenhouseJob)
	if e != nil || calls != 1 || closes != 1 || len(form.Questions) != 3 || !form.AdditionalSteps || !form.Questions[1].OnSite || len(form.Questions[2].Choices) != 2 {
		t.Fatalf("invalid form: %v", e)
	}
}
func TestGreenhouseResponseGuards(t *testing.T) {
	cases := []struct {
		code        int
		media, body string
	}{
		{302, "application/json", formFixture}, {429, "application/json", formFixture}, {503, "application/json", formFixture},
		{200, "text/html", formFixture}, {200, "application/json", "{}"}, {200, "application/json", strings.Repeat("x", MaxResponseBytes+1)},
		{200, "application/json", strings.Replace(formFixture, "123", "124", 1)}, {200, "application/json", strings.Replace(formFixture, "required", "renamed", 1)},
	}
	for _, tc := range cases {
		calls := 0
		tx := transport{lookup: publicLookup, one: func(context.Context, target, netip.Addr) (*http.Response, func(), *Error) {
			calls++
			return fakeResponse(tc.code, http.Header{"Content-Type": {tc.media}, "Location": {"https://example.test/redirect"}}, tc.body), func() {}, nil
		}}
		if _, err := tx.greenhouse(t.Context(), greenhouseJob); err == nil || calls != 1 {
			t.Error("unexpected response or retry")
		}
	}
	tx := transport{lookup: func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}}
	if _, e := tx.greenhouse(t.Context(), greenhouseJob); e == nil {
		t.Fatal("private address accepted")
	}
}
