// Package browserapply defines the small, local boundary between an agent
// operating its own browser and the application queue. No selectors, page
// scripts, cookies, HTML or arbitrary desktop actions cross this boundary.
package browserapply

import (
	"fmt"
	"io"
)

const (
	Queue      = "browser-queue"
	Start      = "browser-start"
	Form       = "browser-form"
	Remember   = "remember-answer"
	Capability = "browser_applications"
	MaxBody    = 256 << 10
	MaxReply   = 512 << 10
)

func Command(name string) bool {
	return name == Queue || name == Start || name == Form || name == Remember
}

type Request struct {
	Command      string  `json:"-"`
	Offset       int     `json:"offset"`
	IncludeEmail bool    `json:"include_email"`
	JobID        string  `json:"job_id"`
	URL          string  `json:"url"`
	Title        string  `json:"title"`
	Company      string  `json:"company"`
	Text         string  `json:"text"`
	Fields       []Field `json:"fields"`
	Entry        Entry   `json:"entry"`
	Confirmed    bool    `json:"confirmed"`
}

type Entry struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}
type Field struct {
	Label   string   `json:"label"`
	Kind    string   `json:"kind"`
	Choices []string `json:"choices,omitempty"`
}

type Candidate struct {
	Source  string `json:"source"`
	JobID   string `json:"job_id,omitempty"`
	Title   string `json:"title"`
	Company string `json:"company"`
	URL     string `json:"url"`
	Status  string `json:"status"`
}

type Decision struct {
	Index  int    `json:"index"`
	Action string `json:"action"`
	Source string `json:"source,omitempty"`
	Value  string `json:"value,omitempty"`
}

type Reply struct {
	Schema     int         `json:"schema_version"`
	Command    string      `json:"command"`
	Result     string      `json:"result"`
	JobID      string      `json:"job_id,omitempty"`
	Remaining  *int        `json:"remaining,omitempty"`
	NextOffset int         `json:"next_offset,omitempty"`
	Items      []Candidate `json:"items,omitempty"`
	Fields     []Decision  `json:"fields,omitempty"`
}

func (Request) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "[private browser request]") }
func (Reply) Format(s fmt.State, _ rune)   { _, _ = io.WriteString(s, "[private browser result]") }
