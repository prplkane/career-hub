package daily

import (
	"context"
	"strings"
	"testing"
	"time"

	"careerhub.local/backend/internal/discovery/publicjobresolver"
)

func TestSupportedExamplesAndDuplicateFields(t *testing.T) {
	f := fixture()
	f.job("one", "The team uses SQL and Java.\nWhy are you interested in this company?\nWhat would you bring to this role?\nOffice?")
	f.profile.Experience = []Experience{
		{Company: "Archive", Role: "Engineer", Archived: true, Technologies: []string{"Java"}, Proof: []string{"Migrated Java services for a large team."}},
		{Company: "Evidence", Role: "Developer", Technologies: []string{"SQL"}, Proof: []string{"Designed Java data structures for a team.", "Built SQL reports for 12 operations teams."}},
	}
	form := publicjobresolver.BoardForm{Questions: []publicjobresolver.BoardQuestion{
		{Label: "Office?", Choices: []string{"East", "West"}}, {Label: "Office?", Choices: []string{"Home", "Remote"}},
	}}
	questions, incomplete := collect(f.data[0], Settings{}, f.profile, form)
	if incomplete || len(questions) != 4 || questions[1].Choices[0] != "Home" {
		t.Fatal("lost a required field or duplicated a prompt")
	}
	for _, q := range questions[2:] {
		if q.Source != "draft" || !strings.Contains(q.Answer, "I built SQL reports for 12 operations teams.") || !strings.Contains(q.Evidence, "Evidence") || strings.Contains(q.Answer, "Java") {
			t.Fatal("draft not grounded in an active matching proof point")
		}
	}
	f.data[0].Text = "We use Java.\nWhat can you bring to this role?"
	questions, _ = collect(f.data[0], Settings{}, f.profile, publicjobresolver.BoardForm{})
	if questions[0].Answer != "" || questions[0].Evidence != "" || questions[0].Source != "you" {
		t.Fatal("invented answer from archived or unsupported experience")
	}
}

func TestManualConfirmationAndSourceChanges(t *testing.T) {
	f := fixture()
	f.job("one", "Start date?")
	s := f.service()
	act(t, s, Request{Action: "configure", Settings: &Settings{Limit: 5, Rolling: false}})
	v := act(t, s, Request{Action: "run"})
	confirmation := Request{Action: "confirm", JobID: "one", Revision: v.Revision}
	if _, e := s.Run(t.Context(), confirmation); e != ErrInvalid {
		t.Fatal("missing confirmation")
	}
	confirmation.Confirmed = true
	if _, e := s.Run(t.Context(), confirmation); e != ErrChanged {
		t.Fatal("unanswered question")
	}
	v = act(t, s, Request{Action: "answer", JobID: "one", Answers: []string{"Next month"}})
	confirmation.Revision = v.Revision
	f.data[0].Digest = "different"
	if _, e := s.Run(t.Context(), confirmation); e != ErrChanged || f.recorded > 0 {
		t.Fatal("changed job")
	}
	f.data[0].Digest = v.Items[0].Digest
	f.now = f.now.Add(time.Hour)
	v = act(t, s, confirmation)
	if f.sends > 0 || f.recorded != 1 || v.Started != 0 || v.Items[0].Status != "submitted" || v.Items[0].Submitted != v.Today || len(v.Items[0].Questions) > 0 {
		t.Fatal("confirmation, privacy or rollover")
	}
	confirmation.Revision = v.Revision
	if _, e := s.Run(t.Context(), confirmation); e != ErrChanged || f.recorded != 1 {
		t.Fatal("duplicate")
	}
}

func TestGreenhouseDuplicateAndSkipRollover(t *testing.T) {
	f := fixture()
	f.job("one", "Role")
	f.job("two", "Role")
	f.data[0].URL = "https://boards.greenhouse.io/firm/jobs/125?gh_src=a"
	f.data[1].URL = "https://job-boards.greenhouse.io/firm/jobs/125/?tracking=abc#apply"
	s := f.service()
	act(t, s, Request{Action: "configure", Settings: &Settings{Limit: 5, Rolling: false}})
	if v := act(t, s, Request{Action: "run"}); v.More || v.Started != 1 {
		t.Fatal("duplicate counted")
	}
	act(t, s, Request{Action: "skip", JobID: "one"})
	f.now = f.now.Add(time.Hour)
	if v := act(t, s, Request{Action: "run"}); v.Started != 0 || len(v.Items) > 0 || f.prepared != 1 {
		t.Fatal("duplicate started after midnight")
	}
	act(t, s, Request{Action: "configure", Settings: &Settings{Limit: 5, Rolling: true}})
	if v := act(t, s, Request{Action: "run"}); v.Started != 1 || len(v.Items) > 0 || f.prepared != 1 {
		t.Fatal("switching to rolling lost the receipt or reopened a duplicate")
	}
}

func TestSpecialStepsAndCompanyDraft(t *testing.T) {
	f := fixture()
	f.job("one", instruction+"\nHow to apply:\nUse the exact phrase \"North Star\" in your subject line.\nWhy Example Firm?")
	s := f.service()
	arm(t, s)
	v := act(t, s, Request{Action: "tick"})
	if v.Items[0].Status != "review" || f.sends != 0 {
		t.Fatal("special instructions must block delivery")
	}
	var sawSubject bool
	for _, q := range v.Items[0].Questions {
		if strings.Contains(q.Prompt, "North Star") && q.Action {
			sawSubject = true
		}
	}
	if !sawSubject {
		t.Fatal("required subject was missing")
	}
	q := prompt("Why Example Firm?", f.profile, f.data[0].Job, Settings{Introduction: "I develop reliable systems."}, nil, false, example{})
	if q.Source != "draft" || !strings.Contains(q.Answer, "Example Firm") {
		t.Fatal("company-specific prompt")
	}
}

func TestReviewedMailNeverSendsOnSaveOrRearm(t *testing.T) {
	for _, suffix := range []string{"", "\nPlease answer the following questions in your email:\nWhy Example Firm?\nWhat can you bring to the team?"} {
		f := fixture()
		f.job("one", instruction+suffix)
		s := f.service()
		v := act(t, s, Request{Action: "run"})
		if suffix != "" {
			if len(v.Items[0].Questions) != 2 || v.Items[0].MailKind != "answers" {
				t.Fatalf("unsupported list %v", v.Items[0].Questions)
			}
			v = act(t, s, Request{Action: "answer", JobID: "one", Answers: []string{"I use your product.", "I work on software tools."}})
			if !strings.Contains(v.Items[0].Body, "Why Example Firm?\nI use your product.") {
				t.Fatal("missing preview")
			}
		}
		v = arm(t, s)
		if len(v.Sendable) != 1 || f.sends > 0 {
			t.Fatal("unexpected dispatch or missing offer")
		}
		q := Request{Action: "deliver", JobID: "one", Revision: v.Revision}
		if _, e := s.Run(t.Context(), q); e != ErrAuthorization || f.sends > 0 {
			t.Fatal("confirmation required")
		}
		q.ConfirmedDelivery = true
		v = act(t, s, q)
		if f.sends != 1 || f.recorded != 1 || v.Started != 1 || len(v.Sendable) > 0 {
			t.Fatal("receipt")
		}
		q.Revision = v.Revision
		if _, e := s.Run(t.Context(), q); e != ErrAuthorization || f.sends != 1 {
			t.Fatal("repeat dispatch")
		}
	}
}
func TestUnapprovedMailQuestions(t *testing.T) {
	for _, suffix := range []string{"\nWhy Example Firm?", "\nIn your email, answer these questions:\nWhat would you bring to the team?\nWhat is your password?", "\nAnswer these questions in your email:\nWhy Example Firm?\nInclude your passport."} {
		f := fixture()
		f.job("one", instruction+suffix)
		s := f.service()
		arm(t, s)
		v := act(t, s, Request{Action: "run"})
		if v.Items[0].MailKind != "" || len(v.Sendable) != 0 || f.sends > 0 {
			t.Fatal("unrequested answers")
		}
	}
}

type revokingSource struct {
	*fixtures
	s *Service
}

func (o revokingSource) Source(ctx context.Context, id string) (Source, error) {
	if strings.Contains(string(o.file.raw), `"status":"sending"`) {
		o.s.revoked.Add(1)
	}
	return o.fixtures.Source(ctx, id)
}

func TestVerifiedAbsenceRestoresOnlyAManualDraft(t *testing.T) {
	f := fixture()
	f.job("one", instruction)
	f.delivery = unknown
	s := f.service()
	arm(t, s)
	v := act(t, s, Request{Action: "run"})
	if v.Items[0].Status != "uncertain" {
		t.Fatal("expected uncertain delivery")
	}
	act(t, s, Request{Action: "confirmed_unsent", JobID: "one"})
	v = arm(t, s)
	if v.Items[0].Status != "ready" || v.Items[0].Body == "" || len(v.Sendable) > 0 || f.recorded > 0 {
		t.Fatal("expected manual draft only")
	}
	if _, e := s.Run(t.Context(), Request{Action: "deliver", ConfirmedDelivery: true, JobID: "one", Revision: v.Revision}); e != ErrAuthorization || f.sends != 1 {
		t.Fatal("unexpected resend")
	}
}

func TestPauseWhileCheckingSource(t *testing.T) {
	f := fixture()
	f.job("one", instruction)
	s := f.service()
	s.owners = revokingSource{f, s}
	arm(t, s)
	v := act(t, s, Request{Action: "tick"})
	if v.Armed || f.sends != 0 || v.Items[0].Reason != "cancelled" {
		t.Fatal("pending message was not revoked")
	}
	arm(t, s)
	v = act(t, s, Request{Action: "retry", JobID: "one"})
	if len(v.Sendable) > 0 || f.sends != 0 {
		t.Fatal("interrupted delivery offered again")
	}
}

func TestAuthorizationInvalidatesOldTabs(t *testing.T) {
	f := fixture()
	f.job("one", instruction)
	s := f.service()
	v := arm(t, s)
	if _, e := s.Run(t.Context(), Request{Action: "run", Revision: v.Revision - 1}); e != ErrChanged || f.sends > 0 {
		t.Fatal("stale tab started delivery")
	}
	act(t, s, Request{Action: "disarm"})
	if _, e := s.Run(t.Context(), Request{Action: "run", Revision: v.Revision}); e != ErrChanged || f.sends > 0 {
		t.Fatal("stale tab reused authorization")
	}
}
