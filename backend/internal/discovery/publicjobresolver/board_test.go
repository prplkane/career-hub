package publicjobresolver

import (
	"strings"
	"testing"
)

func TestBoardSnapshot(t *testing.T) {
	const raw = `{"jobs":[{"id":123,"title":"Engineer","location":{"name":"Remote"},"absolute_url":"https://boards.greenhouse.io/example/jobs/123?ref=drop","updated_at":"2026-12-24T00:00:00Z","content":"&lt;p&gt;Build tools.&lt;/p&gt;&lt;script&gt;untrusted&lt;/script&gt;"},{"id":345,"absolute_url":"https://other.example.test/jobs/345","title":"Another role"}],"meta":{"total":2}}`
	list, err := parseBoardListing(t.Context(), []byte(raw), "example")
	if err != nil || list.Total != 2 || list.Invalid != 1 || len(list.Jobs) != 1 {
		t.Fatalf("wrong snapshot: %v", err)
	}
	job := list.Jobs[0]
	if job.ID != "123" || job.Title != "Engineer" || job.Text != "Build tools." || len(job.SHA256) != 64 || job.URL != "https://job-boards.greenhouse.io/example/jobs/123" {
		t.Fatal("posting fields or provenance")
	}
	for _, bad := range []string{strings.Replace(raw, "345", "123", 1), strings.Replace(raw, `"total":2`, `"total":3`, 1), `{"jobs":[]}`, `{"jobs":null,"meta":{"total":0}}`} {
		if _, e := parseBoardListing(t.Context(), []byte(bad), "example"); e == nil {
			t.Fatal("partial or duplicate snapshot accepted")
		}
	}
	for _, token := range []string{"../bad", "https://example.test", "t?a", "x%2fy", "example:443", "", "a/b"} {
		if ValidBoardToken(token) {
			t.Fatal("bad token")
		}
	}
}
