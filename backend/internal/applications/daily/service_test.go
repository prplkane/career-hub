package daily

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"careerhub.local/backend/internal/discovery"
	"careerhub.local/backend/internal/discovery/publicjobresolver"
)

type memoryFile struct {
	raw      []byte
	failWhen string
}

func (m *memoryFile) load(context.Context) (State, []byte, error) {
	if m.raw == nil {
		return initial(), nil, nil
	}
	var s State
	if json.Unmarshal(m.raw, &s) != nil {
		return State{}, nil, ErrUnavailable
	}
	return s, m.raw, nil
}
func (m *memoryFile) replace(_ context.Context, old, raw []byte) error {
	if !bytes.Equal(old, m.raw) || m.failWhen != "" && strings.Contains(string(raw), m.failWhen) {
		return ErrUnavailable
	}
	m.raw = bytes.Clone(raw)
	return nil
}

type fixtures struct {
	now                                 time.Time
	data                                []Source
	file                                memoryFile
	profile                             Facts
	prepared, recorded, sends, requests int
	delivery                            sendResult
	noRecord, broken                    bool
	pdf                                 string
	captures                            []discovery.CaptureRequest
	failedAt                            int
}

func fixture() *fixtures {
	return &fixtures{
		now:     time.Date(2026, 12, 28, 23, 56, 0, 0, time.FixedZone("example", 6*3600)),
		profile: Facts{Name: "Test Candidate", Email: "synthetic.sender@example.test", Fields: map[string]string{"given_name": "Test"}, Answers: map[string]string{"how did you hear about us": "Website"}},
		pdf:     "%PDF-1.7 synthetic resume", delivery: accepted,
	}
}
func (f *fixtures) job(id, body string) {
	f.data = append(f.data, Source{Job: Job{ID: id, Title: "Systems Engineer", Company: "Example Firm", Decision: "apply", Status: "captured", URL: "https://example.test/jobs/" + id}, Text: body, Digest: hash(body)})
}
func (f *fixtures) Jobs(context.Context) ([]Job, error) {
	var jobs []Job
	for _, s := range f.data {
		jobs = append(jobs, s.Job)
	}
	return jobs, nil
}
func (f *fixtures) Source(_ context.Context, id string) (Source, error) {
	for _, s := range f.data {
		if s.ID == id {
			return s, nil
		}
	}
	return Source{}, ErrUnavailable
}
func (f *fixtures) SubmittedOn(_ context.Context, id string) (string, error) {
	for _, s := range f.data {
		if s.ID == id && s.Applied {
			return f.now.Format(time.DateOnly), nil
		}
	}
	return "", ErrUnavailable
}
func (f *fixtures) Prepare(_ context.Context, j Source) error {
	for n, s := range f.data {
		if s.ID == j.ID {
			f.prepared++
			f.data[n].Status = "preparing"
			return nil
		}
	}
	return ErrUnavailable
}
func (f *fixtures) Facts(context.Context) (Facts, error) {
	if f.broken {
		return Facts{}, ErrUnavailable
	}
	return f.profile, nil
}
func (f *fixtures) PDF(context.Context, string) ([]byte, error) { return []byte(f.pdf), nil }
func (f *fixtures) Record(_ context.Context, id, resume, day string) error {
	if f.noRecord || (resume != "" && resume != "resume_a") || day != f.now.Format(time.DateOnly) {
		return ErrUnavailable
	}
	for n, j := range f.data {
		if j.ID == id {
			f.data[n].Applied = true
			f.data[n].Status = "applied"
			f.recorded++
			return nil
		}
	}
	return ErrUnavailable
}
func (f *fixtures) service() *Service {
	s := New("", nil, f)
	s.store = &f.file
	s.senderDomain = "example.test"
	s.now = func() time.Time { return f.now }
	s.send = func(_ context.Context, p *permission, to string, raw []byte) sendResult {
		if !strings.Contains(string(f.file.raw), `"status":"sending"`) || to != "jobs@example.test" || !strings.Contains(string(raw), "Resume.pdf") {
			panic("unverified send")
		}
		f.sends++
		return f.delivery
	}
	s.fetch = func(context.Context, string) (publicjobresolver.BoardForm, error) {
		f.requests++
		return publicjobresolver.BoardForm{}, ErrUnavailable
	}
	return s
}
func act(t *testing.T, s *Service, q Request) View {
	t.Helper()
	state, _, _ := s.store.load(t.Context())
	q.Revision = state.Revision
	raw, e := s.Run(t.Context(), q)
	if e != nil {
		t.Fatalf("%s: %v", q.Action, e)
	}
	var v View
	if json.Unmarshal(raw, &v) != nil {
		t.Fatal("invalid view")
	}
	return v
}
func TestBatchDayAndReview(t *testing.T) {
	f := fixture()
	f.job("one", "Why are you interested in this role?\nWhat shift can you work?\nPlease complete a coding test.")
	f.job("two", "Short description.")
	f.job("third", "Another job.")
	s := f.service()
	if v := act(t, s, Request{Action: "tick"}); v.Started != 0 || v.Armed || f.file.raw != nil {
		t.Fatal("opt in required")
	}
	cfg := Settings{Enabled: true, Limit: 2, Introduction: "I work on reliable software."}
	act(t, s, Request{Action: "configure", Settings: &cfg})
	v := act(t, s, Request{Action: "tick"})
	if !v.More || v.Today != "2026-12-28" || v.Items[0].Status != "review" || len(v.Items[0].Questions) != 3 {
		t.Fatal("expected one card with three prompts")
	}
	qs := v.Items[0].Questions
	if qs[0].Source != "draft" || !strings.Contains(qs[0].Answer, "Example Firm") || !qs[2].Action {
		t.Fatal("draft and employer task")
	}
	v = act(t, s, Request{Action: "tick"})
	if v.More || v.Started != 2 || v.Items[1].Status != "ready" {
		t.Fatal("review blocked unrelated work")
	}
	if _, e := s.Run(t.Context(), Request{Action: "skip", JobID: "one", Revision: v.Revision - 1}); e != ErrChanged {
		t.Fatal("stale review accepted")
	}
	act(t, s, Request{Action: "answer", JobID: "one", Answers: []string{qs[0].Answer, "Evenings", ""}})
	s = f.service()
	v = act(t, s, Request{Action: "run"})
	if v.Started != 2 || v.Items[0].Questions[1].Answer != "Evenings" || f.prepared != 2 {
		t.Fatal("restart lost progress or cap")
	}
	f.now = f.now.Add(7 * time.Minute)
	v = act(t, s, Request{Action: "tick"})
	if v.Started != 1 || len(v.Items) != 3 || v.Today != "2026-12-29" || f.prepared != 3 {
		t.Fatal("carryover consumed new day")
	}
	v = act(t, s, Request{Action: "answer", JobID: "one", Answers: []string{qs[0].Answer, "Evenings", "done"}})
	if v.Items[0].Status != "ready" || f.recorded != 0 || f.sends != 0 {
		t.Fatal("answers must never mark an application submitted")
	}
	f.data[0].Applied = true
	v = act(t, s, Request{Action: "refresh"})
	if v.Items[0].Status != "submitted" || v.Items[0].Submitted != "2026-12-29" || len(v.Items[0].Questions) != 0 {
		t.Fatal("expected history-confirmed completion today")
	}
	act(t, s, Request{Action: "pause"})
	f.now = f.now.Add(24 * time.Hour)
	f.job("four", "Fourth job.")
	v = act(t, s, Request{Action: "tick"})
	if v.Started != 0 || f.prepared != 3 {
		t.Fatal("pause ignored")
	}
}
func TestFiltersDuplicateAndBound(t *testing.T) {
	f := fixture()
	for n := range 8 {
		f.job(fmt.Sprint(n), "Example")
	}
	f.data[0].Decision = "consider"
	f.data[1].Decision = "skip"
	f.data[2].Title = "Senior Engineer"
	f.data[3].Status = "closed"
	f.data[4].URL = f.data[5].URL + "?utm_source=test#x"
	f.data[6].Applied = true
	f.data[7].Status = "preparing"
	s := f.service()
	for _, limit := range []int{-1, 0, MaxLimit + 1, 500} {
		if _, e := s.Run(t.Context(), Request{Action: "configure", Settings: &Settings{Limit: limit}}); e != ErrInvalid {
			t.Fatal("invalid daily limit")
		}
	}
	act(t, s, Request{Action: "configure", Settings: &Settings{Limit: 10, Titles: "developer, engineer", Exclude: "senior"}})
	v := act(t, s, Request{Action: "run"})
	if v.Items[0].JobID != "4" {
		t.Fatal("explicit intent should win")
	}
	v = act(t, s, Request{Action: "run"})
	if v.More || v.Started != 2 || v.Items[1].JobID != "0" {
		t.Fatal("excluded job or duplicate accepted")
	}
}
func TestConcurrentStartsAndInterruptedPreparation(t *testing.T) {
	f := fixture()
	f.job("one", "Available?")
	f.job("two", "Other.")
	s := f.service()
	v := act(t, s, Request{Action: "configure", Settings: &Settings{Enabled: true, Limit: 1}})
	f.file.failWhen = `"status":"review"`
	if _, err := s.Run(t.Context(), Request{Action: "tick", Revision: v.Revision}); err != ErrUnavailable {
		t.Fatal("simulated interruption")
	}
	f.file.failWhen = ""
	s = f.service()
	v = act(t, s, Request{Action: "tick"})
	if v.Started != 1 || f.prepared != 1 || v.Items[0].Status != "review" {
		t.Fatal("interrupted work must resume in place")
	}
	f.now = f.now.Add(24 * time.Hour)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			_, e := s.Run(t.Context(), Request{Action: "tick", Revision: v.Revision})
			if e != nil && e != ErrChanged {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if f.prepared != 2 || act(t, s, Request{Action: "view"}).Started != 1 {
		t.Fatal("concurrent start bypassed limit")
	}
}

func TestGroupedFormAndBackoff(t *testing.T) {
	f := fixture()
	f.job("one", "Details.")
	f.job("two", "More details.")
	for n := range f.data {
		f.data[n].URL = fmt.Sprintf("https://job-boards.greenhouse.io/example/jobs/%d", n+1)
	}
	s := f.service()
	act(t, s, Request{Action: "configure", Settings: &Settings{Limit: 5, Greenhouse: true}})
	act(t, s, Request{Action: "run"})
	v := act(t, s, Request{Action: "run"})
	if f.requests != 1 || v.Items[1].Reason != "provider" {
		t.Fatal("backoff ignored")
	}
	f.now = f.now.Add(16 * time.Minute)
	s.fetch = func(context.Context, string) (publicjobresolver.BoardForm, error) {
		return publicjobresolver.BoardForm{Questions: []publicjobresolver.BoardQuestion{
			{Label: "First name"}, {Label: "How did you hear about us?", Choices: []string{"Friend", "Website"}},
			{Label: "Do you require sponsorship?"}, {Label: "Why are you interested in this role?"},
		}}, nil
	}
	v = act(t, s, Request{Action: "retry", JobID: "one"})
	qs := v.Items[0].Questions
	// The backoff crossed midnight. Retrying yesterday's job must use zero of today's slots.
	if v.Today != "2026-12-29" || v.Started != 0 || len(v.Items) != 2 || f.prepared != 2 {
		t.Fatal("provider retry consumed a start")
	}
	if len(qs) != 4 || qs[0].Answer != "Test" || qs[1].Answer != "Website" || !qs[2].Action || qs[3].Answer != "" {
		t.Fatal("inaccurate autofill")
	}
	if _, e := s.Run(t.Context(), Request{Action: "answer", JobID: "one", Revision: v.Revision, Answers: []string{"Test", "not available", "yes", "Answer"}}); e != ErrInvalid {
		t.Fatal("invalid answers accepted")
	}
	v = act(t, s, Request{Action: "append", JobID: "one", Answers: []string{"Other questions?"}})
	if len(v.Items[0].Questions) != 5 {
		t.Fatal("additional prompts lost")
	}
	f.data[0].Digest = "changed"
	if _, e := s.Run(t.Context(), Request{Action: "answer", JobID: "one", Revision: v.Revision}); e != ErrChanged {
		t.Fatal("stale source")
	}
}
