package daily

import (
	"strings"
	"unicode"
)

// Reuse only a sentence supported by one active experience. A posting can
// select an example but cannot supply any of the facts in that example.
type example struct{ company, role, technology, proof string }

func tokens(value string) map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("#.+-", r)
	}) {
		words[strings.TrimRight(w, ".")] = true
		if len(words) >= 4000 {
			break
		}
	}
	return words
}
func matchExample(j Source, f Facts) example {
	if len(f.Experience) == 0 {
		return example{}
	}
	wanted := tokens(j.Text[:min(len(j.Text), 128<<10)])
	for _, e := range f.Experience[:min(len(f.Experience), 100)] {
		if e.Archived || !plain(e.Company, 160) || e.Company == "" || !plain(e.Role, 160) {
			continue
		}
		for _, claim := range e.Proof[:min(len(e.Proof), 20)] {
			if !plain(claim, 500) || len(claim) < 20 || strings.ContainsAny(claim, "@<>") || personal.MatchString(claim) {
				continue
			}
			words := tokens(claim)
			for _, tech := range e.Technologies[:min(len(e.Technologies), 80)] {
				term := strings.ToLower(strings.TrimSpace(tech))
				if len(term) >= 3 && plain(tech, 60) && wanted[term] && words[term] {
					return example{e.Company, e.Role, tech, strings.TrimSpace(claim)}
				}
			}
		}
	}
	return example{}
}

func (p example) draft(j Job, intro string, why bool) (string, string) {
	if p.proof == "" {
		if intro != "" && why {
			return "I'm interested in the " + j.Title + " role at " + j.Company + ". " + intro, ""
		}
		return intro, ""
	}
	sentence := p.proof
	verb, _, _ := strings.Cut(sentence, " ")
	switch strings.ToLower(verb) {
	case "built", "wrote", "led", "created", "managed", "developed", "delivered", "improved", "reduced", "designed", "automated", "implemented", "supported", "worked", "maintained", "tested", "migrated", "launched", "optimized":
		sentence = "I " + strings.ToLower(verb) + sentence[len(verb):]
	}
	if !strings.ContainsAny(sentence[len(sentence)-1:], ".!?") {
		sentence += "."
	}
	if why {
		intro = "The " + j.Title + " role at " + j.Company + " caught my attention because it involves " + p.technology + ", something I worked with at " + p.company + "."
	} else if intro == "" {
		intro = "I would bring hands-on experience with " + p.technology + " from my work at " + p.company + "."
	}
	return intro + " " + sentence, p.company + " · " + p.role + " · " + p.proof
}
