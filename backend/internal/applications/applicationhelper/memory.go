package applicationhelper

import (
	"regexp"
	"strings"
)

func answerOperation(op string) bool {
	switch op {
	case "answers.load", "answers.save", "answers.remember", "answers.edit", "answers.delete":
		return true
	}
	return false
}

// The existing bank validates the question and normalizes the value. Also
// reject apparent credentials, identifiers and declarations in new agent
// entries and desktop edits. This is for short reusable answers only.
var privateEntry = regexp.MustCompile(`(?i)\b(?:pass(?:word|code|phrase)|access token|security code|verification code|api[ _-]?key|secret|one[- ]time|ssn|passport|iban|routing number|national id|social security|security number|authorization|authorisation|visa|sponsorship|salary|compensation|pay rate|disability|ethnicity|consent|attest|certify|nda|assessment|captcha|signature)\b|[0-9]{3}[- ]?[0-9]{2}[- ]?[0-9]{4}|(?:[0-9][ -]?){12}|https?://|@`)

// ReusableQuestion lets the desktop offer Remember only where the bank
// supports that prompt. The owner still validates both strings on save.
func ReusableQuestion(label string) bool {
	q, _, e := question(label)
	return e == nil && safeMemory(q, nil)
}

func safeMemory(q string, v any) bool {
	value, _ := v.(string)
	return !privateEntry.MatchString(q) && !privateEntry.MatchString(value)
}

// An identical command is safe to repeat. To change an existing value the
// user must edit it in the app with the version they actually saw.
func memoryEntry(answers []answer, fields map[string]any) (map[string]any, *Error) {
	q, key, e := question(fields["question"])
	if e != nil {
		return nil, e
	}
	raw, ok := fields["value"].(string)
	if !ok || strings.ContainsAny(raw, "\r\n") {
		return nil, invalid("ApplicationHelperError")
	}
	k, v, e := answerValue("text", raw)
	if e != nil || !safeMemory(q, v) {
		return nil, invalid("ApplicationHelperError")
	}
	for _, a := range answers {
		if a.QuestionKey == key {
			if text, ok := a.Value.(string); ok && text == v {
				return nil, nil
			}
			return nil, conflict("ApplicationAnswerRevisionConflict")
		}
	}
	return map[string]any{"question": fields["question"], "value_kind": k, "value": v}, nil
}
