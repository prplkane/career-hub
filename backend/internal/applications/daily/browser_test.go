package daily

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"careerhub.local/backend/internal/agent/browserapply"
)

func (f *fixtures) EmailLeads(context.Context) ([]browserapply.Candidate, error) {
	return []browserapply.Candidate{
		{Title: "Systems Engineer", Company: "Test Lead", URL: "https://jobs.lever.co/test/3?utm_source=alert"},
		{Title: "Other", URL: "https://internal.test/redirect?token=secret"},
	}, nil
}
func (f *fixtures) Remember(_ context.Context, q browserapply.Entry) (bool, error) {
	k := normalized(q.Question)
	if a := f.profile.Answers[k]; a != "" {
		if a != q.Answer {
			return false, ErrBrowserMemory
		}
		return false, nil
	}
	f.profile.Answers[k] = q.Answer
	return true, nil
}
func (f *fixtures) BrowserIntake(_ context.Context, c browserapply.Candidate, text string) (string, error) {
	id := fmt.Sprint(len(f.data) + 1)
	f.job(id, text)
	j := &f.data[len(f.data)-1]
	j.Company, j.Title, j.URL, j.Decision = c.Company, c.Title, c.URL, ""
	return id, nil
}

func browserRun(t *testing.T, s *Service, q browserapply.Request) browserapply.Reply {
	t.Helper()
	v, e := s.Browser(t.Context(), q)
	if e != nil {
		t.Fatalf("%s failed: %v", q.Command, e)
	}
	return v
}
func TestBrowserSessionIntakeAndLimit(t *testing.T) {
	f := fixture()
	s := f.service()
	list := browserapply.Request{Command: browserapply.Queue, IncludeEmail: true}
	if _, e := s.Browser(t.Context(), list); e != ErrBrowserOff {
		t.Fatal("permission required")
	}
	act(t, s, Request{Action: "configure", Settings: &Settings{Rolling: true, Limit: 1, Titles: "Engineer", Exclude: "Not This", Greenhouse: true}})
	act(t, s, Request{Action: "enable_browser"})
	if _, e := s.Browser(t.Context(), list); e != ErrBrowserEmail {
		t.Fatal("email access must be explicitly enabled in the app")
	}
	v := act(t, s, Request{Action: "enable_browser", IncludeEmail: true})
	if !v.BrowserEmail || !v.BrowserEnabled || v.Armed || v.Settings.Enabled {
		t.Fatal("permissions coupled")
	}
	if len(browserRun(t, s, browserapply.Request{Command: browserapply.Queue}).Items) != 0 {
		t.Fatal("mail not requested")
	}
	queue := browserRun(t, s, list)
	if len(queue.Items) != 1 || queue.Items[0].URL != "https://jobs.lever.co/test/3" {
		t.Fatal("email projection")
	}
	start := browserapply.Request{Command: browserapply.Start, URL: queue.Items[0].URL, Title: "Systems Engineer", Company: "Test Lead", Text: "Maintain reliable tools for other engineers on the team.\nHow did you hear about us?"}
	got := browserRun(t, s, start)
	if got.JobID == "" || *got.Remaining != 0 || f.prepared != 1 {
		t.Fatal("not prepared")
	}
	if browserRun(t, s, start).JobID != got.JobID || f.prepared != 1 {
		t.Fatal("not idempotent")
	}
	start.URL = "https://jobs.lever.co/test/4"
	if _, e := s.Browser(t.Context(), start); e != ErrBrowserLimit || len(f.data) != 1 {
		t.Fatal("quota before intake")
	}
	if len(browserRun(t, s, list).Items) != 1 {
		t.Fatal("duplicated lead")
	}
	if _, e := f.service().Browser(t.Context(), list); e != ErrBrowserOff {
		t.Fatal("permission survived restart")
	}
	act(t, s, Request{Action: "pause"})
	if _, e := s.Browser(t.Context(), list); e != ErrBrowserOff || f.sends+f.requests+f.recorded != 0 {
		t.Fatal("pause or external action")
	}
}

func TestBrowserFormReplaysChoicesMemoryAndManualHandoff(t *testing.T) {
	f := fixture()
	f.job("one", "We build tools for customer service teams.")
	f.data[0].URL = "https://jobs.lever.co/demo/one"
	s := f.service()
	act(t, s, Request{Action: "enable_browser"})
	browserRun(t, s, browserapply.Request{Command: browserapply.Start, JobID: "one"})
	scan := browserapply.Request{Command: browserapply.Form, JobID: "one", URL: "https://jobs.lever.co/demo/one/apply", Fields: []browserapply.Field{
		{Label: "First name *", Kind: "text"}, {Label: "How did you hear about us?", Kind: "select", Choices: []string{"Other", "Website"}},
		{Label: "Preferred shift?", Kind: "text"}, {Label: "Please complete the assessment", Kind: "manual"},
		{Label: "Salary expectations?", Kind: "text"}, {Label: "Why this company?", Kind: "textarea"},
	}}
	a := browserRun(t, s, scan)
	if len(a.Fields) != 6 || a.Fields[0].Value != "Test" || a.Fields[1].Value != "Website" || a.Fields[2].Action != "review" || a.Fields[3].Action != "on_site" || a.Fields[4].Action != "on_site" || a.Fields[5].Action != "review" {
		t.Fatal("bad field actions")
	}
	before := bytes.Clone(f.file.raw)
	browserRun(t, s, scan)
	if !bytes.Equal(before, f.file.raw) {
		t.Fatal("page replay wrote again")
	}
	v := act(t, s, Request{Action: "view"})
	if len(v.Items[0].Questions) != 6 || v.Started != 1 {
		t.Fatal("group or quota")
	}
	act(t, s, Request{Action: "answer", JobID: "one", Answers: []string{"Test", "Website", "Late", "done", "done", "User reviewed reason"}})
	f.profile.Fields = nil
	f.profile.Answers = nil
	b := browserRun(t, s, scan)
	if b.Fields[0].Value != "" || b.Fields[1].Value != "" || b.Fields[2].Value != "Late" || b.Fields[3].Value != "" || b.Fields[5].Value != "User reviewed reason" {
		t.Fatal("cached authority or lost review")
	}
	scan.Fields = []browserapply.Field{{Label: "Preferred shift?", Kind: "select", Choices: []string{"Morning", "Evening"}}}
	if browserRun(t, s, scan).Fields[0].Action != "on_site" {
		t.Fatal("forced a mismatched choice")
	}
	scan.Fields = append(scan.Fields, scan.Fields[0])
	browserRun(t, s, scan)
	v = act(t, s, Request{Action: "view"})
	if len(v.Items[0].Questions) != 7 || v.Items[0].Questions[2].Answer != "Late" {
		t.Fatal("erased previous answers or repeated task")
	}
	scan.URL = "https://jobs.lever.co/demo/two/apply"
	if _, e := s.Browser(t.Context(), scan); e != ErrBrowserTarget {
		t.Fatal("other posting accepted")
	}
	scan.URL = f.data[0].URL
	f.data[0].Digest = "changed"
	if _, e := s.Browser(t.Context(), scan); e != ErrBrowserTarget {
		t.Fatal("stale source")
	}
	if f.sends+f.requests+f.recorded != 0 {
		t.Fatal("external action")
	}
}

func TestBrowserAndLocalDedupeDifferentPostingPaths(t *testing.T) {
	for _, pair := range [][2]string{
		{"https://jobs.lever.co/company/one?lever-source=alert", "https://jobs.lever.co/company/one/apply"},
		{"https://jobs.ashbyhq.com/company/one/application", "https://jobs.ashbyhq.com/company/one?utm_source=feed"},
	} {
		f := fixture()
		f.job("one", "Example job")
		f.job("also-one", "Example job")
		f.data[0].URL = pair[0]
		f.data[1].URL = pair[1]
		s := f.service()
		act(t, s, Request{Action: "enable_browser"})
		list := browserRun(t, s, browserapply.Request{Command: browserapply.Queue})
		if len(list.Items) != 1 || list.Items[0].JobID != "one" {
			t.Fatal("duplicate offered")
		}
		browserRun(t, s, browserapply.Request{Command: browserapply.Start, JobID: "one"})
		v := act(t, s, Request{Action: "run"})
		if v.Started != 1 || len(v.Items) != 1 {
			t.Fatal("local batch repeated browser job")
		}
		// A consumed posting is still excluded after its receipt is gone.
		f.data[0].Status = "applied"
		if j, ok := initialCandidate(f, t); ok {
			t.Fatalf("applied listing offered as %s", j.ID)
		}
	}
}
func initialCandidate(f *fixtures, t *testing.T) (Job, bool) {
	jobs, _ := f.Jobs(t.Context())
	s := initial()
	return s.next(jobs)
}

func TestBrowserNoAutomaticDeliveryAndClosedShapes(t *testing.T) {
	f := fixture()
	f.job("one", "To apply, send your resume to jobs@example.test.")
	f.data[0].URL = "https://boards.greenhouse.io/example/jobs/134"
	s := f.service()
	act(t, s, Request{Action: "configure", Settings: &Settings{Enabled: true, Limit: 2, Greenhouse: true}})
	act(t, s, Request{Action: "enable_browser"})
	browserRun(t, s, browserapply.Request{Command: browserapply.Start, JobID: "one"})
	if f.requests+f.sends+f.recorded != 0 {
		t.Fatal("browser start dispatched")
	}
	q := browserapply.Request{Command: browserapply.Form, JobID: "one", URL: "https://job-boards.greenhouse.io/example/jobs/134"}
	for _, field := range []browserapply.Field{{Kind: "file", Label: "PDF"}, {Kind: "select", Label: "Vote", Choices: []string{"X", "x"}}, {Kind: "text", Label: strings.Repeat("x", 1001)}} {
		q.Fields = []browserapply.Field{field}
		if _, e := s.Browser(t.Context(), q); e != ErrInvalid {
			t.Fatal("bad form accepted")
		}
	}
	q.Fields = []browserapply.Field{{Kind: "text", Label: "Shift?"}}
	browserRun(t, s, q)
	for _, url := range []string{"http://example.test/path", "https://127.0.0.1/test", "https://user:pass@example.test/job", "https://demo.local/job", "https://demo.test/job?key=signed", "https://demo.test/job/../other", "https://example.test/job#access_token=abc"} {
		if browserURL(url) != "" {
			t.Fatal("accepted a private or ambiguous URL")
		}
	}
}
