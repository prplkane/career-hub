package daily

import (
	"regexp"
	"strings"
)

// An explicit list of ordinary motivation questions at the end of an email
// instruction can use the reviewed send button. Unknown formats stay manual.
var answerHeading = regexp.MustCompile(`(?i)^(?:(?:please )?answer (?:these|the following) questions in your e-?mail|in your e-?mail,? (?:please )?answer (?:these|the following) questions):$`)

func mailKind(j Source, questions []Question, simple bool) string {
	if j.Decision != "apply" {
		return ""
	}
	if simple && len(questions) == 0 {
		return "resume"
	}
	if len(questions) == 0 || len(questions) > 4 {
		return ""
	}
	var before []string
	found, n := false, 0
	for line := range strings.Lines(j.Text) {
		line = strings.TrimLeft(strings.TrimSpace(line), "-*• \t")
		if line == "" {
			continue
		}
		if !found {
			if answerHeading.MatchString(line) {
				found = true
				continue
			}
			before = append(before, line)
			continue
		}
		if n >= len(questions) || questions[n].Prompt != line || questions[n].Action || len(questions[n].Choices) > 0 ||
			!strings.HasSuffix(line, "?") || len(line) > 250 || personal.MatchString(line) || strings.ContainsAny(line, "@<>\r\n") ||
			!(motivation.MatchString(line) || contribution.MatchString(line) || normalized(line) == "why "+normalized(j.Company)) {
			return ""
		}
		n++
	}
	if _, ok := emailInstruction(strings.Join(before, "\n")); !ok || n != len(questions) {
		return ""
	}
	return "answers"
}

func (i Item) emailBody() string {
	if i.MailKind != "answers" || i.Status != "ready" {
		return i.Body
	}
	opening, closing, ok := strings.Cut(i.Body, "\n\nThank you,\n")
	if !ok {
		return ""
	}
	for _, q := range i.Questions {
		if q.Source == "draft" || q.Action || strings.TrimSpace(q.Answer) == "" {
			return ""
		}
		opening += "\n\n" + q.Prompt + "\n" + q.Answer
	}
	return opening + "\n\nThank you,\n" + closing
}

// Only the current in-memory permission grants access. A stored card is a
// preview. Source, profile, recipient and PDF are read again before delivery.
func (p *permission) canOffer(i Item) bool {
	if p == nil || i.Attempted || i.Status != "ready" || i.Greenhouse || i.MailKind == "" ||
		(i.ResumeID != "" && i.ResumeID != p.resumeID) || i.Recipient == "" || i.emailBody() == "" || len(i.emailBody()) > 4096 {
		return false
	}
	for _, rule := range p.rules {
		if strings.EqualFold(i.Company, rule.Company) && rule.Recipient == i.Recipient {
			return true
		}
	}
	return false
}

func (r *run) offer(i Item, v *View) {
	if r.service.armed.canOffer(i) {
		v.Sendable = append(v.Sendable, i.JobID)
	}
	i.Body = i.emailBody()
	v.Items = append(v.Items, i)
}
