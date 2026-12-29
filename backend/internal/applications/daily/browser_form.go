package daily

import (
	"context"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"careerhub.local/backend/internal/agent/browserapply"
)

var browserPersonal = regexp.MustCompile(`(?i)\b(pin|code verification|dob|birth|social security|drivers? licen[cs]e|age|pronouns?|nationality|race|sex|orientation|disabilities|veterans?|demographic|ethnic|marital|immigration|eligib(?:ility|le)|legally|work permit|right to work|visa|residency|compensation|salary|pay|wage|financial|payroll|banking|religious|criminal|clearance|certification|electronic signature|declar(?:e|ation)|agreement|accept|polic(?:y|ies)|marketing|permission|opt[- ]?in|reference[s]?|transcript|references|upload|resume|cv|cover letter|attachment|identity|interview|exercise|quiz|challenge|exam|authentication|passphrase|secret|token|security code|verification|personally|independently|ai[- ]?free)\b`)

func visibleLabel(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(strings.ToLower(s), "(required)") {
		s = strings.TrimSpace(s[:len(s)-len("(required)")])
	}
	return strings.TrimSpace(strings.TrimSuffix(s, "*"))
}

func validField(f browserapply.Field) bool {
	if !plain(f.Label, 1000) || normalized(visibleLabel(f.Label)) == "" {
		return false
	}
	switch f.Kind {
	case "manual", "text", "textarea", "email", "tel", "url":
		return len(f.Choices) == 0
	case "select", "radio":
		if len(f.Choices) < 1 || len(f.Choices) > 50 {
			return false
		}
		keys := map[string]bool{}
		for _, v := range f.Choices {
			if !plain(v, 300) || normalized(v) == "" || keys[normalized(v)] {
				return false
			}
			keys[normalized(v)] = true
		}
		return true
	}
	return false
}

// The browser sends visible labels and allowed choices, never existing
// values, selectors or HTML. Replaying a page returns a fresh plan without
// duplicating prompts or spending another start.
func (r *run) browserForm(ctx context.Context, req browserapply.Request, out *browserapply.Reply) error {
	i := r.find(req.JobID)
	if i == nil || i.Status != "ready" && i.Status != "review" || i.Attempted ||
		browserKey(req.URL) == "" || browserKey(req.URL) != browserKey(i.URL) {
		return ErrBrowserTarget
	}
	if len(req.Fields) < 1 || len(req.Fields) > maxQuestions {
		return ErrInvalid
	}
	seen := make(map[string]int)
	for _, f := range req.Fields {
		if !validField(f) {
			return ErrInvalid
		}
		seen[normalized(visibleLabel(f.Label))]++
	}
	j, e := r.service.owners.Source(ctx, i.JobID)
	if e != nil || !browserJob(*i, j.Job) || j.Digest == "" || j.Digest != i.Digest {
		return ErrBrowserTarget
	}
	facts, e := r.service.owners.Facts(ctx)
	if e != nil {
		return ErrUnavailable
	}
	proof := matchExample(j, facts)
	old := *i
	i.Questions = slices.Clone(i.Questions)
	// Page-specific requirements are not instructions to send an email.
	i.MailKind = ""
	i.Reason = "browser"
	for n, f := range req.Fields {
		label := visibleLabel(f.Label)
		key := normalized(label)
		manual := f.Kind == "manual" || personal.MatchString(label) || browserPersonal.MatchString(label) || taskLine.MatchString(label)
		if f.Kind == "email" && fieldLabels[key] != "email" || f.Kind == "tel" && fieldLabels[key] != "phone" ||
			f.Kind == "url" && !slices.Contains([]string{"website", "linkedin", "github"}, fieldLabels[key]) {
			manual = true
		}
		candidate := prompt(label, facts, j.Job, r.Settings, f.Choices, manual, proof)
		match := -1
		ambiguous := seen[key] > 1
		for ix, prior := range i.Questions {
			if normalized(visibleLabel(prior.Prompt)) != key {
				continue
			}
			if match >= 0 {
				ambiguous = true
			}
			match = ix
			if prior.Action {
				manual = true
			}
			if !prior.Action && (manual || len(prior.Choices) > 0 && !slices.Equal(prior.Choices, f.Choices)) {
				ambiguous = true
			}
			if len(f.Choices) > 0 && prior.Answer != "" && !slices.Contains(f.Choices, prior.Answer) {
				ambiguous = true
			}
		}
		if ambiguous {
			// Keep all earlier answers intact, including edits from a prior page.
			manual = true
			label = "Check the repeated or changed field on the employer site: " + label
			match = slices.IndexFunc(i.Questions, func(q Question) bool { return q.Action && normalized(q.Prompt) == normalized(label) })
			candidate = Question{Prompt: label, Source: "employer", Action: true}
		}
		if match < 0 {
			if len(i.Questions) >= maxQuestions {
				return ErrCapacity
			}
			match = len(i.Questions)
			i.Questions = append(i.Questions, candidate)
		}
		q := &i.Questions[match]
		if !manual && !q.Action {
			switch {
			case q.Source == "profile" || q.Source == "saved" || (q.Source == "you" && q.Answer == "" && candidate.Answer != ""):
				// A forgotten answer or disabled profile field cannot leak out
				// through yesterday's cached copy.
				*q = candidate
			case len(f.Choices) > 0 && len(q.Choices) == 0:
				q.Choices = f.Choices
			}
		}
		decision := browserapply.Decision{Index: n + 1, Action: "review"}
		switch {
		case manual || q.Action:
			decision.Action = "on_site"
		case q.Answer != "" && q.Source != "draft" && (len(f.Choices) == 0 || slices.Contains(f.Choices, q.Answer)):
			decision.Action, decision.Value, decision.Source = "fill", q.Answer, q.Source
		}
		out.Fields = append(out.Fields, decision)
	}
	i.classify()
	if !r.service.browserActive() {
		return ErrBrowserOff
	}
	if !reflect.DeepEqual(old, *i) {
		if err := r.save(ctx); err != nil {
			return err
		}
	}
	out.JobID, out.Result = i.JobID, i.Status
	return nil
}
