package daily

import (
	"context"
	"errors"
	"strings"

	"careerhub.local/backend/internal/agent/browserapply"
)

var (
	ErrBrowserOff    = errors.New("AGENT_BROWSER_DISABLED")
	ErrBrowserEmail  = errors.New("AGENT_BROWSER_EMAIL_DISABLED")
	ErrBrowserLimit  = errors.New("AGENT_BROWSER_LIMIT")
	ErrBrowserTarget = errors.New("AGENT_BROWSER_JOB_MISMATCH")
	ErrBrowserMemory = errors.New("AGENT_BROWSER_MEMORY_CONFLICT")
)

func (s *Service) browserActive() bool {
	return s.browserEnabled && s.browserEpoch == s.browserRevoked.Load()
}

// Browser serializes with the daily runner. It has no dispatch, confirm,
// settings, credential or arbitrary queue actions. Closing the app always
// clears browser permission. The ordinary app remains the sole writer.
func (s *Service) Browser(ctx context.Context, q browserapply.Request) (browserapply.Reply, error) {
	var empty browserapply.Reply
	epoch := s.browserRevoked.Load()
	select {
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	case <-ctx.Done():
		return empty, ErrUnavailable
	}
	if !s.browserActive() || epoch != s.browserEpoch {
		return empty, ErrBrowserOff
	}
	data, previous, err := s.store.load(ctx)
	if err != nil {
		return empty, err
	}
	r := run{data, previous, s}
	out := browserapply.Reply{Schema: 1, Command: q.Command, Result: "ok"}
	switch q.Command {
	case browserapply.Queue:
		if q.IncludeEmail && !s.browserEmail {
			return empty, ErrBrowserEmail
		}
		err = r.browserQueue(ctx, q, &out)
	case browserapply.Start:
		err = r.browserStart(ctx, q, &out)
	case browserapply.Form:
		err = r.browserForm(ctx, q, &out)
	case browserapply.Remember:
		if !q.Confirmed || !plain(q.Entry.Question, 1200) || !plain(q.Entry.Answer, 2000) {
			return empty, ErrInvalid
		}
		if !s.browserActive() {
			return empty, ErrBrowserOff
		}
		var created bool
		created, err = s.owners.Remember(ctx, q.Entry)
		out.Result = "unchanged"
		if created {
			out.Result = "remembered"
		}
	default:
		err = ErrInvalid
	}
	if err != nil {
		return empty, err
	}
	if !s.browserActive() {
		return empty, ErrBrowserOff
	}
	if q.Command != browserapply.Remember {
		quota := r.quota(s.now())
		left := max(0, min(r.Settings.Limit-quota.started, maxOpen-quota.open))
		out.Remaining = &left
	}
	return out, nil
}

func (r *run) browserQueue(ctx context.Context, q browserapply.Request, out *browserapply.Reply) error {
	jobs, err := r.service.owners.Jobs(ctx)
	if err != nil {
		return ErrUnavailable
	}
	byID := make(map[string]Job, len(jobs))
	known := make(map[string]bool)
	for _, j := range jobs {
		byID[j.ID] = j
		known[browserKey(j.URL)] = true
	}
	// Paging keeps older reviews reachable even when all 500 cards are open.
	if q.Offset < 0 || q.Offset > 100000 {
		return ErrInvalid
	}
	n := 0
	add := func(c browserapply.Candidate) {
		c.URL = browserURL(c.URL)
		if c.URL == "" || !plain(c.Company, 400) || !plain(c.Title, 600) {
			return
		}
		n++
		if n <= q.Offset {
			return
		}
		if len(out.Items) == 50 {
			out.NextOffset = q.Offset + 50
			return
		}
		out.Items = append(out.Items, c)
	}
	for _, i := range r.Items {
		j, ok := byID[i.JobID]
		if ok && !i.Attempted && (i.Status == "review" || i.Status == "ready" || i.Status == "starting") && browserJob(i, j) {
			add(browserapply.Candidate{Source: "daily", JobID: i.JobID, Company: i.Company, Title: i.Title, URL: i.URL, Status: i.Status})
		}
	}
	for j := range r.candidates(jobs) {
		add(browserapply.Candidate{Source: "saved", JobID: j.ID, Company: j.Company, Title: j.Title, URL: j.URL, Status: j.Status})
	}
	if q.IncludeEmail {
		leads, e := r.service.owners.EmailLeads(ctx)
		if e != nil {
			return ErrUnavailable
		}
		for _, lead := range leads {
			key := browserKey(lead.URL)
			if key == "" || known[key] || matches(lead.Company+" "+lead.Title, r.Settings.Exclude) {
				continue
			}
			known[key] = true
			add(browserapply.Candidate{Source: "email", Company: lead.Company, Title: lead.Title, URL: lead.URL, Status: "read_posting"})
		}
	}
	return nil
}

func browserJob(i Item, j Job) bool {
	return active(j) && i.JobID == j.ID && i.Company == j.Company && i.Title == j.Title && i.Key == jobKey(j) &&
		(j.Status == "preparing" || i.Status == "starting") && browserKey(i.URL) != "" && browserKey(i.URL) == browserKey(j.URL)
}

// An explicit browser start uses the same eligibility and reservation as
// local batches. Intake is bounded to matching, visible postings. It never
// changes the decision on a job or marks an email lead verified.
func (r *run) browserStart(ctx context.Context, q browserapply.Request, out *browserapply.Reply) error {
	s := r.service
	jobs, e := s.owners.Jobs(ctx)
	if e != nil {
		return ErrUnavailable
	}
	id := q.JobID
	if id == "" {
		link := browserURL(q.URL)
		if link == "" || !plain(q.Title, 600) || !plain(q.Company, 400) ||
			strings.TrimSpace(q.Title) == "" || strings.TrimSpace(q.Company) == "" ||
			len(strings.TrimSpace(q.Text)) < 40 || len(q.Text) > 192<<10 || strings.ContainsRune(q.Text, 0) {
			return ErrInvalid
		}
		for _, j := range jobs {
			if browserKey(j.URL) == browserKey(link) {
				if j.Company != q.Company || j.Title != q.Title || !active(j) || id != "" {
					return ErrBrowserTarget
				}
				id = j.ID
			}
		}
		if id == "" {
			if !matches(q.Title, r.Settings.Titles) || matches(q.Company+" "+q.Title, r.Settings.Exclude) {
				return ErrBrowserTarget
			}
			if err := r.hasSlot(); err != nil {
				return err
			}
			if !s.browserActive() {
				return ErrBrowserOff
			}
			id, e = s.owners.BrowserIntake(ctx, browserapply.Candidate{Title: q.Title, Company: q.Company, URL: link}, q.Text)
			if e != nil || id == "" {
				return ErrUnavailable
			}
			jobs, e = s.owners.Jobs(ctx)
			if e != nil {
				return ErrUnavailable
			}
		}
	}
	item := r.find(id)
	if item != nil && (item.Attempted || q.URL != "" && (item.Title != q.Title || item.Company != q.Company || browserKey(q.URL) != browserKey(item.URL))) {
		return ErrBrowserTarget
	}
	if item != nil && item.Status != "starting" {
		j, e := s.owners.Source(ctx, id)
		if e != nil || (item.Status != "review" && item.Status != "ready") || !browserJob(*item, j.Job) || j.Digest != item.Digest {
			return ErrBrowserTarget
		}
		out.JobID, out.Result = id, item.Status
		return nil
	}
	if item == nil {
		if err := r.hasSlot(); err != nil {
			return err
		}
		for j := range r.candidates(jobs) {
			if j.ID != id {
				continue
			}
			key := browserKey(j.URL)
			if key == "" || q.URL != "" && (key != browserKey(q.URL) || j.Title != q.Title || j.Company != q.Company) {
				return ErrBrowserTarget
			}
			if !s.browserActive() {
				return ErrBrowserOff
			}
			item = r.reserve(j, s.now())
			if err := r.save(ctx); err != nil {
				return err
			}
			break
		}
	}
	if item == nil || browserURL(item.URL) == "" {
		return ErrBrowserTarget
	}
	// A visibly inspected page supplies its own fields. Do not contact a
	// provider or trigger an approved email while preparing it.
	if err := r.prepareLocal(ctx, item, s.now(), false, false); err != nil {
		return err
	}
	item.MailKind = ""
	if err := r.savePrepared(ctx, item); err != nil {
		return err
	}
	out.JobID, out.Result = id, item.Status
	return nil
}

func (r *run) hasSlot() error {
	q := r.quota(r.service.now())
	if q.started >= r.Settings.Limit || q.open >= maxOpen {
		return ErrBrowserLimit
	}
	for _, item := range r.Items {
		if item.Status == "starting" {
			return ErrChanged
		}
	}
	return nil
}
