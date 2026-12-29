package main

import (
	"context"
	"encoding/json"
	"time"

	"careerhub.local/backend/internal/agent/browserapply"
	"careerhub.local/backend/internal/applications/applicationhelper"
	"careerhub.local/backend/internal/applications/daily"
	"careerhub.local/backend/internal/discovery"
	"careerhub.local/backend/internal/jobs/assessmentcontext"
	"careerhub.local/backend/internal/sidecar/readonly"
)

// Read only imported leads. Never open a mailbox, request attachments or
// expose message bodies, contact addresses, dates or account identifiers.
func (o dailyOwners) EmailLeads(ctx context.Context) ([]browserapply.Candidate, error) {
	records, err := o.w.Discoveries(ctx, discovery.PageOptions{
		Filters: discovery.Filters{States: []string{"inbox", "shortlisted"}, SourceKinds: []string{"email_file"}},
		Sort:    "last_desc", Limit: 100,
	})
	if err != nil {
		return nil, err
	}
	leads := make([]browserapply.Candidate, 0, len(records))
	for _, record := range records {
		if record.PromotedJobID != "" {
			continue
		}
		link := record.ResolvedURL
		if link == "" {
			link = record.ObservedURL
		}
		leads = append(leads, browserapply.Candidate{Title: record.Title, Company: record.Company, URL: link})
	}
	return leads, nil
}

func (o dailyOwners) BrowserIntake(ctx context.Context, c browserapply.Candidate, text string) (string, error) {
	if o.intake == nil || o.w.CheckAdmission() != nil {
		return "", daily.ErrUnavailable
	}
	now := time.Now().UTC()
	progress, problem := o.intake.Intake(ctx, readonly.NewJobRequest{
		RawText: text, SourceURL: c.URL, InitialStatus: "captured",
	}, c.Company, c.Title, assessmentcontext.Month{Year: now.Year(), Number: int(now.Month())})
	out := jobIntakeProgressOutcome(progress, problem != nil)
	if problem != nil || out.RecoveryRequired || out.CommitUnknown || out.CleanupFailed || o.w.CheckAdmission() != nil {
		return "", daily.ErrUnavailable
	}
	job, _, _, ok := preparationFromIntake(progress)
	if !ok {
		return "", daily.ErrUnavailable
	}
	return job, nil
}

func (o dailyOwners) Remember(ctx context.Context, q browserapply.Entry) (bool, error) {
	out, problem := o.helper.Run(ctx, applicationhelper.Request{
		Operation: "answers.remember", Fields: map[string]any{"question": q.Question, "value": q.Answer},
	})
	if problem != nil {
		switch problem.Code {
		case "APPLICATION_ANSWER_REVISION_CONFLICT":
			return false, daily.ErrBrowserMemory
		case "APPLICATION_ANSWER_INVALID":
			return false, daily.ErrInvalid
		}
		return false, daily.ErrUnavailable
	}
	var result struct{ Remembered bool }
	if out == nil || out.CleanupFailed || json.Unmarshal(out.Result, &result) != nil {
		return false, daily.ErrUnavailable
	}
	return result.Remembered, nil
}
