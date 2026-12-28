// Package daily coordinates preparation against the existing application ledger.
// State contains only the local work list. It cannot grant delivery authority.
package daily

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"careerhub.local/backend/internal/discovery"
	"careerhub.local/backend/internal/discovery/publicjobresolver"
)

const (
	MaxLimit     = 25
	maxOpen      = 100
	maxQuestions = 48
	maxAnswer    = 4000
	maxState     = 3 << 20
)

var (
	ErrInvalid       = errors.New("DAILY_INVALID")
	ErrChanged       = errors.New("DAILY_CHANGED")
	ErrUnavailable   = errors.New("DAILY_UNAVAILABLE")
	ErrCapacity      = errors.New("DAILY_CAPACITY")
	ErrAuthorization = errors.New("DAILY_AUTHORIZATION")
)

// Blank titles means only decisions explicitly marked Apply. Exclusions win.
type Settings struct {
	Enabled      bool   `json:"enabled"`
	Limit        int    `json:"limit"`
	Titles       string `json:"titles"`
	Exclude      string `json:"exclude"`
	Greenhouse   bool   `json:"greenhouse"`
	ResumeID     string `json:"resume_id"`
	Introduction string `json:"introduction"`
}

type Request struct {
	ConfirmedDelivery bool           `json:"confirmed_delivery,omitempty"`
	Action            string         `json:"action"`
	Confirmed         bool           `json:"confirmed_submitted,omitempty"`
	Revision          int64          `json:"revision"`
	Settings          *Settings      `json:"settings,omitempty"`
	Filter            *BoardFilter   `json:"filter,omitempty"`
	JobID             string         `json:"job_id,omitempty"`
	Answers           []string       `json:"answers,omitempty"`
	Authorization     *Authorization `json:"authorization,omitempty"`
}

func (Request) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "[private daily request]") }

type Job struct {
	ID, Company, Title, URL, Status, Decision, Fingerprint, ResumeID string
	Applied                                                          bool
}
type Source struct {
	Job
	Text, Digest string
}
type Experience struct {
	Company      string   `json:"company"`
	Role         string   `json:"role"`
	Archived     bool     `json:"archived"`
	Technologies []string `json:"technologies"`
	Proof        []string `json:"proof_points"`
}
type Facts struct {
	Name, Email     string
	Fields, Answers map[string]string
	Experience      []Experience
}
type Question struct {
	Prompt   string   `json:"prompt"`
	Evidence string   `json:"evidence,omitempty"`
	Answer   string   `json:"answer"`
	Source   string   `json:"source"`
	Choices  []string `json:"choices,omitempty"`
	Action   bool     `json:"action,omitempty"`
}
type Item struct {
	MailKind   string     `json:"mail_kind,omitempty"`
	Attempted  bool       `json:"attempted,omitempty"`
	JobID      string     `json:"job_id"`
	Company    string     `json:"company"`
	Title      string     `json:"title"`
	URL        string     `json:"url,omitempty"`
	Key        string     `json:"key"`
	Digest     string     `json:"digest"`
	Day        string     `json:"day"`
	Status     string     `json:"status"`
	Reason     string     `json:"reason,omitempty"`
	Submitted  string     `json:"submitted,omitempty"`
	Questions  []Question `json:"questions"`
	Recipient  string     `json:"recipient,omitempty"`
	Subject    string     `json:"subject,omitempty"`
	Body       string     `json:"body,omitempty"`
	ResumeID   string     `json:"resume_id,omitempty"`
	SentOn     string     `json:"sent_on,omitempty"`
	Greenhouse bool       `json:"greenhouse,omitempty"`
}
type State struct {
	Version      int         `json:"version"`
	Revision     int64       `json:"revision"`
	Settings     Settings    `json:"settings"`
	Items        []Item      `json:"items"`
	BackoffUntil int64       `json:"backoff_until,omitempty"`
	Watch        *BoardCheck `json:"watch,omitempty"`
	NextCheck    int64       `json:"next_check,omitempty"`
}
type View struct {
	Sendable []string `json:"sendable,omitempty"`
	State
	Today     string `json:"today"`
	Started   int    `json:"started"`
	More      bool   `json:"more"`
	Armed     bool   `json:"armed"`
	Allowlist []Rule `json:"allowlist,omitempty"`
	Sender    string `json:"sender,omitempty"`
}

// Existing owners validate sources, perform each ledger mutation, and open
// verified resume bytes. The daily service never opens the database directly.
type Owners interface {
	Jobs(context.Context) ([]Job, error)
	Capture(context.Context, discovery.CaptureRequest) (string, error)
	SubmittedOn(context.Context, string) (string, error)
	Source(context.Context, string) (Source, error)
	Facts(context.Context) (Facts, error)
	Prepare(context.Context, Source) error
	PDF(context.Context, string) ([]byte, error)
	Record(context.Context, string, string, string) error
}

func hash(s string) string {
	d := sha256.Sum256([]byte(s))
	return hex.EncodeToString(d[:])
}
func plain(s string, n int) bool {
	return utf8.ValidString(s) && len(s) <= n && strings.IndexFunc(s, unicode.IsControl) < 0
}
func (c Settings) valid() bool {
	return c.Limit >= 1 && c.Limit <= MaxLimit && plain(c.Titles, 500) && plain(c.Exclude, 500) &&
		plain(c.ResumeID, 256) && plain(c.Introduction, 1500) &&
		(strings.TrimSpace(c.Titles) == "" || len(terms(c.Titles)) > 0)
}
func terms(s string) []string {
	var out []string
	for _, v := range strings.Split(strings.ToLower(s), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
func matches(value, list string) bool {
	value = strings.ToLower(value)
	for _, v := range terms(list) {
		if strings.Contains(value, v) {
			return true
		}
	}
	return false
}
func eligible(j Job, c Settings) bool {
	if j.Applied || j.Decision == "skip" || j.Status != "captured" && j.Status != "reviewed" {
		return false
	}
	if j.ID == "" || j.Company == "" || j.Title == "" || !plain(j.Company, 400) || !plain(j.Title, 600) || !plain(j.ID, 256) {
		return false
	}
	if matches(j.Company+" "+j.Title, c.Exclude) {
		return false
	}
	return j.Decision == "apply" || matches(j.Title, c.Titles)
}
func safeURL(value string) string {
	u, err := url.Parse(value)
	if err != nil || len(value) > 4096 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	return u.String()
}
func jobKey(j Job) string {
	if k := publicjobresolver.GreenhouseKey(j.URL); k != "" {
		return hash(k)
	}
	if link := safeURL(j.URL); link != "" {
		u, _ := url.Parse(link)
		u.Fragment = ""
		u.Host = strings.ToLower(u.Host)
		q := u.Query()
		for k := range q {
			if strings.HasPrefix(strings.ToLower(k), "utm_") || k == "gh_src" || k == "ref" {
				q.Del(k)
			}
		}
		u.RawQuery = q.Encode()
		return hash(u.String())
	}
	if j.Fingerprint != "" {
		return hash(j.Fingerprint)
	}
	return hash(j.ID)
}
func active(j Job) bool {
	return !j.Applied && j.Decision != "skip" && (j.Status == "preparing" || j.Status == "captured" || j.Status == "reviewed")
}
func (i *Item) classify() {
	i.Status = "ready"
	for _, q := range i.Questions {
		if strings.TrimSpace(q.Answer) == "" || q.Source == "draft" {
			i.Status = "review"
			return
		}
	}
}
func (s *State) summary(now time.Time) (day string, started, open int) {
	day = now.Format(time.DateOnly)
	for _, i := range s.Items {
		if i.Day == day {
			started++
		}
		if i.Status != "submitted" && i.Status != "skipped" {
			open++
		}
	}
	return
}
func (s *State) find(id string) *Item {
	for n := range s.Items {
		if s.Items[n].JobID == id {
			return &s.Items[n]
		}
	}
	return nil
}
func (s *State) next(jobs []Job) (Job, bool) {
	ids, keys := map[string]bool{}, map[string]bool{}
	for _, i := range s.Items {
		ids[i.JobID] = true
		keys[i.Key] = true
	}
	for _, j := range jobs {
		if j.Applied || j.Status == "applied" || j.Status == "interview" || j.Status == "offer" || j.Status == "rejected" || j.Status == "withdrawn" || j.Status == "closed" || j.Decision == "skip" || j.Status == "preparing" {
			keys[jobKey(j)] = true
		}
	}
	// Prefer explicit intent to broad title matches, preserving ledger order.
	for _, explicit := range []bool{true, false} {
		for _, j := range jobs {
			if (j.Decision == "apply") == explicit && eligible(j, s.Settings) && !ids[j.ID] && !keys[jobKey(j)] {
				return j, true
			}
		}
	}
	return Job{}, false
}
func initial() State { return State{Version: 1, Settings: Settings{Limit: 5}, Items: []Item{}} }
func (s *State) validate() error {
	if s.Version != 1 || s.Revision < 0 || !s.Settings.valid() || len(s.Items) > 4000 {
		return ErrUnavailable
	}
	seen := map[string]bool{}
	for _, i := range s.Items {
		if i.JobID == "" || seen[i.JobID] || len(i.Questions) > maxQuestions || i.Key == "" {
			return ErrUnavailable
		}
		if _, e := time.Parse(time.DateOnly, i.Day); e != nil {
			return ErrUnavailable
		}
		switch i.Status {
		case "starting", "review", "ready", "blocked", "skipped", "sending", "uncertain", "sent", "submitted":
		default:
			return ErrUnavailable
		}
		seen[i.JobID] = true
	}
	return nil
}
func encode(v any) ([]byte, error) {
	b, e := json.Marshal(v)
	if e != nil || len(b) > maxState {
		return nil, ErrCapacity
	}
	return b, nil
}
