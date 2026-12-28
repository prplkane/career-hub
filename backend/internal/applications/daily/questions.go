package daily

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"careerhub.local/backend/internal/applications/applicationanalysis"
	"careerhub.local/backend/internal/discovery/publicjobresolver"
)

// Deliberately narrow. The attended helper's existing opt-in field projection
// is the only source of automatic contact fields and short bank answers.
var fieldLabels = map[string]string{
	"full name": "full_name", "name": "full_name", "first name": "given_name", "given name": "given_name",
	"last name": "family_name", "family name": "family_name", "preferred name": "preferred_name",
	"email": "email", "email address": "email", "phone": "phone", "phone number": "phone", "city": "city",
	"current location": "current_location", "linkedin": "linkedin", "linkedin profile": "linkedin",
	"linkedin profile url": "linkedin", "github": "github", "website": "website", "portfolio": "website",
}
var (
	personal     = regexp.MustCompile(`(?i)\b(password|passcode|verification code|one[- ]time|otp|captcha|social security|ssn|passport|national id|tax id|date of birth|birth date|bank|payment|card number|cvv|race|ethnicity|religion|gender|disability|veteran|medical|criminal|background check|clearance|citizenship|authori[zs]ed|authori[zs]ation|visa|sponsor(ship)?|attest|sign(ature)?|consent|certify|agree|declaration|terms|privacy|upload|attachment|assessments?|tests?|challenge|exam|record a video|take[- ]home|own words|without ai|no ai)\b`)
	taskLine     = regexp.MustCompile(`(?i)\b(complete|take|submit|pass|finish|include|provide|attach|upload)\b.{0,100}\b(assessment|exercise|test|challenge|exam|video|references|cover letter|writing sample|portfolio|assignment)\b`)
	questionLine = regexp.MustCompile(`(?i)^(?:q(?:uestion)?\s*\d*\s*[:.)-]\s*|(?:please )?(?:describe |explain |tell us |tell me |provide an example |share an example |list your ))`)
	motivation   = regexp.MustCompile(`(?i)^why (?:are you interested in|do you want to (?:join|work (?:at|for|with))|this (?:company|role)|us\b)`)
	contribution = regexp.MustCompile(`(?i)^(?:what (?:can|would|will|do) you bring|why (?:are you (?:a )?(?:good|great|strong) fit|should we hire you))\b`)
)

func normalized(s string) string {
	return strings.TrimRight(strings.ToLower(strings.Join(strings.Fields(s), " ")), " ?:.!*")
}
func prompt(label string, f Facts, j Job, c Settings, choices []string, onSite bool, proof example) Question {
	q := Question{Prompt: label, Choices: choices, Source: "you"}
	key := normalized(label)
	why := motivation.MatchString(label) || key == "why "+normalized(j.Company) || key == "why "+normalized(j.Company)+" and this role" || key == "why do you want this job"
	if onSite || personal.MatchString(label) {
		q.Action = true
		q.Source = "employer"
		q.Choices = nil
		return q
	}
	if field := fieldLabels[key]; field != "" {
		q.Answer = f.Fields[field]
		q.Source = "profile"
	} else if a := f.Answers[key]; a != "" {
		q.Answer = a
		q.Source = "saved"
	} else if (why || contribution.MatchString(label)) && len(choices) == 0 {
		// This text is an editable suggestion. No inference about the company,
		// personal achievements or eligibility can become an auto-send.
		q.Answer, q.Evidence = proof.draft(j, c.Introduction, why)
		q.Source = "draft"
	}
	if strings.TrimSpace(q.Answer) == "" || len(q.Answer) > maxAnswer || len(choices) > 0 && !slices.Contains(choices, q.Answer) {
		q.Answer = ""
		q.Source = "you"
	}
	return q
}

// Source questions are hints from a saved description, never proof that a
// later page is complete. A compound field or a personal task stays on site.
func collect(j Source, c Settings, f Facts, form publicjobresolver.BoardForm) ([]Question, bool) {
	out := []Question{}
	proof := matchExample(j, f)
	seen := map[string]bool{}
	incomplete := false
	add := func(label string, choices []string, onSite, fromForm bool) {
		label = strings.TrimSpace(label)
		if label == "" || len(label) > 1200 || len(out) >= maxQuestions-1 {
			incomplete = true
			return
		}
		key := normalized(label)
		// Separate required fields may share a label (e.g. country and city).
		if !fromForm && seen[key] {
			return
		}
		seen[key] = true
		out = append(out, prompt(label, f, j.Job, c, choices, onSite, proof))
	}
	for _, q := range form.Questions {
		add(q.Label, q.Choices, q.OnSite, true)
	}
	if form.AdditionalSteps {
		add("Review the employer's privacy and disclosure steps", nil, true, true)
	}
	for line := range strings.Lines(j.Text) {
		line = strings.TrimLeft(strings.TrimSpace(line), "-•* \t")
		if len(line) < 4 {
			continue
		}
		task := taskLine.MatchString(line)
		if task || strings.HasSuffix(line, "?") || questionLine.MatchString(line) {
			add(line, nil, task, false)
		}
	}
	// Reuse the ledger's full-description analysis for named artifacts,
	// deadlines and required application steps that are not questions.
	instructions, err := applicationanalysis.ExtractInstructions(j.Text)
	if err != nil || instructions.Truncated {
		incomplete = true
	}
	for _, it := range instructions.Items {
		if it.EvidenceTruncated {
			incomplete = true
			continue
		}
		line := strings.TrimLeft(strings.TrimSpace(it.SourceText), "-•* \t")
		if emailLine.MatchString(line) || answerHeading.MatchString(line) {
			continue
		}
		add(line, nil, true, false)
	}
	if incomplete {
		out = append(out, Question{Prompt: "Check the posting for additional instructions", Action: true, Source: "employer"})
	}
	return out, incomplete
}

func (i *Item) answer(answers []string) error {
	if (i.Status != "review" && i.Status != "ready") || len(i.Questions) == 0 || len(answers) != len(i.Questions) {
		return ErrInvalid
	}
	questions := slices.Clone(i.Questions)
	for n, a := range answers {
		q := &questions[n]
		a = strings.TrimSpace(a)
		if !utf8.ValidString(a) || len(a) > maxAnswer || strings.IndexFunc(a, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' }) >= 0 {
			return ErrInvalid
		}
		if a != "" && (q.Action && a != "done" || len(q.Choices) > 0 && !slices.Contains(q.Choices, a)) {
			return ErrInvalid
		}
		if a != q.Answer || q.Source == "draft" && a != "" {
			q.Answer = a
			q.Source = "you"
		}
	}
	i.Questions = questions
	i.classify()
	return nil
}
