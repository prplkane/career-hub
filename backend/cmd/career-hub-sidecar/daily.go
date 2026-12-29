package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"careerhub.local/backend/internal/applications"
	"careerhub.local/backend/internal/applications/applicationhelper"
	"careerhub.local/backend/internal/applications/applicationwrite"
	"careerhub.local/backend/internal/applications/daily"
	"careerhub.local/backend/internal/discovery"
	"careerhub.local/backend/internal/intake/resumelibrary"
	"careerhub.local/backend/internal/jobs/jobcard"
	"careerhub.local/backend/internal/sidecar/readonly"
	"careerhub.local/backend/internal/vault/vaultread"
)

type dailyOwners struct {
	w      *readonly.Workspace
	writer *applicationwrite.Service
	helper *applicationhelper.Service
	intake *intakeDiagnosticCoordinator
}

func dailyValue(v applications.Value) string {
	raw, e := v.MarshalJSON()
	var value string
	if e != nil || json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}
func dailyJob(row applications.Record) daily.Job {
	j := daily.Job{ID: dailyValue(row.JobID), Company: dailyValue(row.Company), Title: dailyValue(row.Title), URL: dailyValue(row.SourceURL),
		Status: dailyValue(row.CurrentStatus), Decision: dailyValue(row.Decision), Fingerprint: dailyValue(row.ContentFingerprint)}
	if row.ResumeSelection.Resume != nil {
		j.ResumeID = dailyValue(row.ResumeSelection.Resume.ID)
	}
	j.Applied = j.Status == "applied" || row.AppliedResume.Recorded
	return j
}
func (o dailyOwners) Capture(ctx context.Context, request discovery.CaptureRequest) (string, error) {
	if o.w.CheckAdmission() != nil {
		return "", daily.ErrUnavailable
	}
	out, p := o.writer.CaptureDiscovery(ctx, request)
	var result struct{ Outcome string }
	if p != nil || out == nil || json.Unmarshal(out.Result, &result) != nil || o.w.CheckAdmission() != nil {
		return "", daily.ErrUnavailable
	}
	return result.Outcome, nil
}

func (o dailyOwners) Jobs(ctx context.Context) ([]daily.Job, error) {
	records, e := o.w.Applications(ctx, applications.Filters{})
	if e != nil {
		return nil, daily.ErrUnavailable
	}
	jobs := make([]daily.Job, 0, len(records))
	for _, row := range records {
		jobs = append(jobs, dailyJob(row))
	}
	return jobs, nil
}
func (o dailyOwners) SubmittedOn(ctx context.Context, id string) (string, error) {
	detail, err := o.w.Application(ctx, id)
	if err != nil || detail == nil {
		return "", daily.ErrUnavailable
	}
	for _, event := range detail.StatusHistory {
		if dailyValue(event.Status) != "applied" {
			continue
		}
		stamp := dailyValue(event.OccurredAt)
		if len(stamp) >= 10 {
			if _, e := time.Parse(time.DateOnly, stamp[:10]); e == nil {
				return stamp[:10], nil
			}
		}
	}
	return "", daily.ErrUnavailable
}
func (o dailyOwners) Source(ctx context.Context, id string) (daily.Source, error) {
	if !jobcard.ValidID(id) {
		return daily.Source{}, daily.ErrInvalid
	}
	detail, e := o.w.Application(ctx, id)
	if e != nil || detail == nil {
		return daily.Source{}, daily.ErrUnavailable
	}
	j := dailyJob(detail.Record)
	j.Applied = j.Applied || detail.HasAppliedEvent()
	card, e := o.w.ReadJobCard(ctx, "jobs/normalized/"+id+".yaml")
	if e != nil || !card.RawPresent || !card.Report.SchemaValid() {
		return daily.Source{}, daily.ErrUnavailable
	}
	fields := map[string]string{}
	for _, pair := range card.Card.Entries {
		if pair.Value.Kind == "string" {
			fields[pair.Key.Text] = pair.Value.Text
		}
	}
	if fields["id"] != id || fields["company"] != j.Company || fields["title"] != j.Title || fields["source_url"] != j.URL || fields["content_fingerprint"] != j.Fingerprint {
		return daily.Source{}, daily.ErrChanged
	}
	return daily.Source{Job: j, Text: card.RawText, Digest: hex.EncodeToString(card.CardFileSHA256[:]) + hex.EncodeToString(card.RawFileSHA256[:])}, nil
}
func (o dailyOwners) Facts(ctx context.Context) (daily.Facts, error) {
	f := daily.Facts{Fields: map[string]string{}, Answers: map[string]string{}}
	profile, e := o.w.Profile(ctx)
	var vault struct {
		Record struct {
			Name    string
			Contact struct{ Email string }
		}
	}
	if e != nil || json.Unmarshal(profile, &vault) != nil {
		return f, daily.ErrUnavailable
	}
	f.Name, f.Email = vault.Record.Name, vault.Record.Contact.Email
	var experience struct{ Records []daily.Experience }
	raw, err := o.w.Vault(ctx, vaultread.ExperiencesView)
	if err != nil || json.Unmarshal(raw, &experience) != nil {
		return f, daily.ErrUnavailable
	}
	f.Experience = experience.Records
	p, problem := o.helper.Run(ctx, applicationhelper.Request{Operation: "projection"})
	var helper struct {
		Fields []struct {
			ID    string
			Value any
		}
		Answers []struct {
			Question string
			Value    any
		}
	}
	if problem != nil || json.Unmarshal(p.Result, &helper) != nil {
		return f, daily.ErrUnavailable
	}
	for _, v := range helper.Fields {
		if text, ok := v.Value.(string); ok {
			f.Fields[v.ID] = text
		}
	}
	for _, v := range helper.Answers {
		key := strings.TrimRight(strings.ToLower(strings.Join(strings.Fields(v.Question), " ")), " ?:.!*")
		switch a := v.Value.(type) {
		case string:
			f.Answers[key] = a
		case bool:
			if a {
				f.Answers[key] = "Yes"
			} else {
				f.Answers[key] = "No"
			}
		}
	}
	return f, nil
}
func (o dailyOwners) Prepare(ctx context.Context, j daily.Source) error {
	b, e := hex.DecodeString(j.Digest)
	if e != nil || len(b) != 64 {
		return daily.ErrChanged
	}
	binding := applicationwrite.PreparationSourceBinding{Status: j.Status}
	copy(binding.CardSHA256[:], b[:32])
	copy(binding.RawSHA256[:], b[32:])
	out, p := o.writer.PrepareSavedJobAfterIntake(ctx, j.ID, binding)
	var receipt applicationwrite.SavedPreparationReceipt
	if p != nil || json.Unmarshal(out.Result, &receipt) != nil || receipt.WriteReceipt.StatusAfter != "preparing" {
		return daily.ErrUnavailable
	}
	return nil
}
func (o dailyOwners) PDF(ctx context.Context, id string) ([]byte, error) {
	out, p := o.writer.Resume(ctx, resumelibrary.Request{Operation: "version_file", Fields: map[string]any{"resume_id": id, "require_active": true}})
	var meta struct {
		FileName string `json:"file_name"`
	}
	if p != nil || !out.IsFile || json.Unmarshal(out.Outcome.Result, &meta) != nil || !strings.EqualFold(filepath.Ext(meta.FileName), ".pdf") || !bytes.HasPrefix(out.Bytes, []byte("%PDF-")) || len(out.Bytes) > 8<<20 {
		return nil, daily.ErrUnavailable
	}
	return out.Bytes, nil
}
func (o dailyOwners) Record(ctx context.Context, id, resumeID, day string) error {
	request := applicationwrite.RecordSubmissionRequest{JobID: id, OccurredAt: &day, ConfirmedSubmitted: true, Note: "External submission confirmed by the applicant."}
	if resumeID != "" {
		request.ResumeID = &resumeID
		request.Note = "Application email accepted by the outgoing mail server."
	}
	_, p := o.writer.RecordSubmission(ctx, request)
	if p != nil {
		return daily.ErrUnavailable
	}
	return nil
}
