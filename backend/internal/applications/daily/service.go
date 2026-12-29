package daily

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"time"

	"careerhub.local/backend/internal/applications/applicationhelper"
	"careerhub.local/backend/internal/discovery/publicjobresolver"
)

// A single service belongs to a running Home. One tick claims at most one
// job. This bounds provider calls and leaves room to pause between jobs.
type Service struct {
	senderDomain   string
	owners         Owners
	store          stateFile
	gate           chan struct{}
	now            func() time.Time
	fetch          func(context.Context, string) (publicjobresolver.BoardForm, error)
	board          func(context.Context, string) (publicjobresolver.BoardListing, error)
	send           func(context.Context, *permission, string, []byte) sendResult
	armed          *permission
	revoked        atomic.Uint64
	authorized     uint64
	browserEnabled bool
	browserEmail   bool
	browserEpoch   uint64
	browserRevoked atomic.Uint64
}

func New(root string, admitted func() error, owners Owners) *Service {
	return &Service{
		owners: owners, store: homeFile{root, admitted}, gate: make(chan struct{}, 1), now: time.Now,
		fetch: publicjobresolver.GreenhouseForm, board: publicjobresolver.GreenhouseJobs, send: deliver, senderDomain: "gmail.com",
	}
}
func (s *Service) disarm() {
	if s.armed != nil {
		clear(s.armed.password)
		s.armed = nil
	}
}
func (s *Service) Run(ctx context.Context, q Request) (json.RawMessage, error) {
	// Revoke pending work before waiting for a slow profile, provider or
	// storage operation. An already transmitted message cannot be recalled.
	if q.Action == "disarm" || q.Action == "pause" {
		s.revoked.Add(1)
	}
	if q.Action == "pause" || q.Action == "disable_browser" {
		s.browserRevoked.Add(1)
	}
	browserEpoch := s.browserRevoked.Load()
	epoch := s.revoked.Load()
	select {
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	case <-ctx.Done():
		return nil, ErrUnavailable
	}
	if q.Action == "disarm" || q.Action == "pause" || s.authorized != s.revoked.Load() {
		s.disarm()
	}
	data, previous, err := s.store.load(ctx)
	if err != nil {
		s.disarm()
		return nil, err
	}
	r := run{data, previous, s}
	if q.Action != "view" && q.Action != "disarm" && q.Action != "pause" && q.Action != "disable_browser" && q.Revision != r.Revision {
		return nil, ErrChanged
	}
	now := s.now()
	var more bool
	switch q.Action {
	case "view":
	case "enable_browser":
		if err = r.save(ctx); err == nil {
			s.browserEnabled, s.browserEpoch, s.browserEmail = true, browserEpoch, q.IncludeEmail
		}
	case "disable_browser":
		s.browserEnabled = false
		err = r.save(ctx)
	case "disarm":
		// A pre-authorization browser tab cannot reuse a stale start request.
		err = r.save(ctx)
	case "pause":
		s.browserEnabled = false
		r.Settings.Enabled = false
		err = r.save(ctx)
	case "configure":
		if q.Settings == nil || !q.Settings.valid() {
			return nil, ErrInvalid
		}
		s.disarm()
		r.Settings = *q.Settings
		err = r.save(ctx)
	case "arm":
		s.disarm()
		if q.Authorization == nil || !q.Authorization.Confirm || !r.Settings.Enabled || r.Settings.ResumeID == "" {
			return nil, ErrAuthorization
		}
		f, e := s.owners.Facts(ctx)
		if e != nil {
			return nil, ErrAuthorization
		}
		pdf, e := s.owners.PDF(ctx, r.Settings.ResumeID)
		if e != nil {
			return nil, ErrAuthorization
		}
		defer clear(pdf)
		s.authorized = epoch
		s.armed, err = approve(q.Authorization, r.Settings, f, pdf, s.senderDomain)
		if err == nil {
			err = r.save(ctx)
			if err != nil {
				s.disarm()
			}
		}
	case "check_board":
		err = r.checkBoard(ctx, q.Filter, now)
	case "disable_board", "enable_board":
		if r.Watch == nil {
			return nil, ErrChanged
		}
		r.Watch.Disabled = q.Action == "disable_board"
		err = r.save(ctx)
	case "forget_board":
		r.Watch = nil
		err = r.save(ctx)
	case "run", "tick", "refresh":
		if q.Action == "tick" && !r.Settings.Enabled {
			break
		}
		jobs, e := s.owners.Jobs(ctx)
		if e != nil {
			return nil, ErrUnavailable
		}
		if r.reconcile(ctx, jobs, now) {
			if e = r.save(ctx); e != nil {
				return nil, e
			}
		}
		if q.Action != "refresh" {
			more, err = r.step(ctx, jobs, s.now())
		}
	case "deliver":
		i := r.find(q.JobID)
		if !q.ConfirmedDelivery || i == nil || !s.armed.canOffer(*i) {
			return nil, ErrAuthorization
		}
		if i.ResumeID == "" {
			i.ResumeID = s.armed.resumeID
		}
		if err = r.dispatch(ctx, i); err == nil {
			if i.Status == "ready" {
				return nil, ErrChanged
			}
			err = r.save(ctx)
		}
	case "confirm":
		err = r.confirm(ctx, q, now)
	case "confirmed_unsent":
		// A verified absence restores a manual draft without granting a retry.
		item := r.find(q.JobID)
		if item == nil || item.Status != "uncertain" {
			return nil, ErrChanged
		}
		item.Status, item.Reason, item.Attempted = "ready", "manual_email", true
		err = r.save(ctx)
	case "answer", "skip", "retry", "append":
		item := r.find(q.JobID)
		if item == nil {
			return nil, ErrChanged
		}
		if item.Status == "submitted" || item.Status == "sent" || item.Status == "sending" || item.Status == "skipped" || item.Status == "uncertain" {
			return nil, ErrChanged
		}
		if q.Action == "skip" {
			item.Status = "skipped"
			item.minimize()
		} else if q.Action == "retry" {
			if item.Status != "blocked" {
				return nil, ErrInvalid
			}
			// A retry may update a draft, but can never grant another delivery.
			err = r.prepare(ctx, item, now, false)
		} else {
			j, e := s.owners.Source(ctx, item.JobID)
			if e != nil || !active(j.Job) || j.Digest != item.Digest || j.Status != "preparing" {
				return nil, ErrChanged
			}
			if q.Action == "append" {
				err = r.appendPrompts(ctx, item, j, q.Answers)
			} else {
				err = item.answer(q.Answers)
			}
		}
		if err == nil {
			err = r.save(ctx)
		}
	default:
		return nil, ErrInvalid
	}
	if s.revoked.Load() != s.authorized {
		s.disarm()
	}
	if err != nil {
		return nil, err
	}
	quota := r.quota(s.now())
	day := quota.day
	v := View{State: r.State, Today: day, Started: quota.started, NextStartAt: quota.next, BrowserEnabled: s.browserActive(), BrowserEmail: s.browserActive() && s.browserEmail,
		QueueFull: quota.open >= maxOpen, More: more && quota.open < maxOpen, Armed: s.armed != nil}
	if s.armed != nil {
		v.Allowlist = s.armed.rules
		v.Sender = s.armed.sender
	}
	// Closed work from prior days has no place in tonight's review.
	v.Items = []Item{}
	for _, i := range r.Items {
		if i.Status == "submitted" && i.Submitted != day && i.Day != day || i.Status == "skipped" && i.Day != day {
			continue
		}
		r.offer(i, &v)
	}
	return v.render()
}

// The eligibility hint lives only in the UI response. Compute once per
// distinct label, and leave the stored queue and its size limit unchanged.
func (v *View) render() (json.RawMessage, error) {
	v.Rememberable = make(map[string][]int)
	cache := map[string]bool{}
	for _, i := range v.Items {
		if i.Status != "review" && i.Status != "ready" {
			continue
		}
		for n, q := range i.Questions {
			if q.Action || q.Source != "you" || fieldLabels[normalized(q.Prompt)] != "" {
				continue
			}
			allowed, ok := cache[q.Prompt]
			if !ok {
				allowed = applicationhelper.ReusableQuestion(q.Prompt)
				cache[q.Prompt] = allowed
			}
			if allowed {
				v.Rememberable[i.JobID] = append(v.Rememberable[i.JobID], n)
			}
		}
	}
	raw, e := encode(v)
	if e == ErrCapacity && len(v.Rememberable) > 0 {
		v.Rememberable = nil
		return encode(v)
	}
	return raw, e
}

// Confirm records an external submission. It cannot send an email or submit a form.
func (r *run) confirm(ctx context.Context, q Request, now time.Time) error {
	if !q.Confirmed {
		return ErrInvalid
	}
	i := r.find(q.JobID)
	if i == nil || (i.Status != "ready" && i.Status != "sent" && i.Status != "uncertain") {
		return ErrChanged
	}
	j, err := r.service.owners.Source(ctx, i.JobID)
	if err != nil || j.Status != "preparing" || !active(j.Job) || j.Digest != i.Digest || j.Company != i.Company || j.Title != i.Title || jobKey(j.Job) != i.Key {
		return ErrChanged
	}
	day, resume := now.Format(time.DateOnly), ""
	// Only positive SMTP acceptance binds the exact PDF and send date.
	if i.Status == "sent" {
		day, resume = i.SentOn, i.ResumeID
	}
	if r.service.owners.Record(ctx, i.JobID, resume, day) != nil {
		return ErrUnavailable
	}
	i.Status, i.Submitted = "submitted", day
	i.minimize()
	return r.save(ctx)
}

func (r *run) appendPrompts(ctx context.Context, i *Item, j Source, lines []string) error {
	if i.Status != "ready" && i.Status != "review" || len(lines) == 0 || len(lines)+len(i.Questions) > maxQuestions {
		return ErrInvalid
	}
	f, err := r.service.owners.Facts(ctx)
	if err != nil {
		return ErrUnavailable
	}
	proof := matchExample(j, f)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if !plain(line, 1200) || line == "" {
			return ErrInvalid
		}
		for _, q := range i.Questions {
			if normalized(q.Prompt) == normalized(line) {
				return ErrInvalid
			}
		}
		i.Questions = append(i.Questions, prompt(line, f, j.Job, r.Settings, nil, false, proof))
	}
	// A question added outside the posting has no instruction to email it.
	i.MailKind = ""
	i.classify()
	return nil
}
func (i *Item) minimize() {
	i.Questions = []Question{}
	i.MailKind = ""
	i.Body, i.Recipient, i.Subject, i.Reason = "", "", "", ""
}
func (r *run) reconcile(ctx context.Context, jobs []Job, now time.Time) bool {
	byID := map[string]Job{}
	for _, j := range jobs {
		byID[j.ID] = j
	}
	changed := false
	today := now.Format(time.DateOnly)
	keep := r.Items[:0]
	for _, i := range r.Items {
		j, ok := byID[i.JobID]
		switch {
		case i.Status == "submitted" || i.Status == "skipped":
		case ok && j.Applied:
			// Only the history has the date the applicant actually chose.
			day, err := r.service.owners.SubmittedOn(ctx, i.JobID)
			if err != nil || day == "" {
				break
			}
			i.Status, i.Submitted = "submitted", day
			i.minimize()
			changed = true
		case i.Status == "sending":
			r.service.disarm()
			i.Status = "uncertain"
			changed = true
		case i.Status == "uncertain" || i.Status == "sent":
		case !ok || !active(j):
			i.Status = "skipped"
			i.minimize()
			changed = true
		case i.Status != "blocked" && (i.Title != j.Title || i.Company != j.Company || i.Key != jobKey(j) || (i.Status != "starting" && j.Status != "preparing")):
			i.block("source")
			changed = true
		}
		// Switching windows must not free a recent start. Keep its minimal
		// receipt until both windows expire, even when hidden from this view.
		if i.Day != today && (i.Status == "skipped" || i.Status == "submitted") && i.rollingExpiry(now.Location()) <= now.UnixMilli() {
			if i.Status == "skipped" && (!ok || !active(j) || j.Status == "preparing") ||
				i.Status == "submitted" && i.Submitted != today && ok && j.Applied {
				changed = true
				continue
			}
		}
		keep = append(keep, i)
	}
	r.Items = keep
	return changed
}

func (r *run) reserve(j Job, now time.Time) *Item {
	r.Items = append(r.Items, Item{JobID: j.ID, Company: j.Company, Title: j.Title, URL: safeURL(j.URL), Key: jobKey(j), Day: now.Format(time.DateOnly), StartedAt: now.UnixMilli(), Status: "starting", Questions: []Question{}})
	return &r.Items[len(r.Items)-1]
}

func (r *run) step(ctx context.Context, jobs []Job, now time.Time) (bool, error) {
	quota := r.quota(now)
	count := quota.started
	var item *Item
	for n := range r.Items {
		if r.Items[n].Status == "starting" {
			item = &r.Items[n]
			break
		}
	}
	fresh := item == nil
	if fresh {
		if count >= r.Settings.Limit {
			return false, nil
		}
		j, ok := r.next(jobs)
		if !ok {
			return false, nil
		}
		if quota.open >= maxOpen {
			return false, ErrCapacity
		}
		item = r.reserve(j, now)
		// Reserve before preparation. An interruption will resume this same job,
		// including across midnight, without spending another slot or sending.
		if e := r.save(ctx); e != nil {
			return false, e
		}
		count++
	}
	if e := r.prepare(ctx, item, now, fresh); e != nil {
		return false, e
	}
	if e := r.savePrepared(ctx, item); e != nil {
		return false, e
	}
	if count >= r.Settings.Limit {
		return false, nil
	}
	_, more := r.next(jobs)
	return more, nil
}

// Finish either kind of reservation even when a large draft exhausts the
// store. A blocked card can be retried without leaving all starts suspended.
func (r *run) savePrepared(ctx context.Context, item *Item) error {
	e := r.save(ctx)
	if e != ErrCapacity || item.Status == "sent" || item.Status == "sending" || item.Status == "uncertain" {
		return e
	}
	item.minimize()
	item.block("capacity")
	if err := r.save(ctx); err != nil {
		return err
	}
	return ErrCapacity
}

func (i *Item) block(reason string) {
	i.Status = "blocked"
	i.Reason = reason
}

func (r *run) prepare(ctx context.Context, i *Item, now time.Time, fresh bool) error {
	return r.prepareLocal(ctx, i, now, fresh, r.Settings.Greenhouse)
}

func (r *run) prepareLocal(ctx context.Context, i *Item, now time.Time, fresh, readBoard bool) error {
	s := r.service
	j, e := s.owners.Source(ctx, i.JobID)
	if e != nil || !active(j.Job) || j.Company != i.Company || j.Title != i.Title || jobKey(j.Job) != i.Key || j.Text == "" {
		i.block("source")
		return nil
	}
	if j.Status != "preparing" {
		if !eligible(j.Job, r.Settings) || s.owners.Prepare(ctx, j) != nil {
			i.block("prepare")
			return nil
		}
	}
	f, e := s.owners.Facts(ctx)
	if e != nil {
		i.block("profile")
		return nil
	}
	i.Digest = j.Digest
	i.ResumeID = j.ResumeID
	if i.ResumeID == "" {
		i.ResumeID = r.Settings.ResumeID
	}
	i.Greenhouse = publicjobresolver.IsGreenhouse(j.URL)
	i.Reason = ""
	var form publicjobresolver.BoardForm
	if i.Greenhouse && readBoard {
		if r.BackoffUntil > now.Unix() {
			i.block("provider")
			return nil
		}
		form, e = s.fetch(ctx, j.URL)
		if e != nil {
			r.BackoffUntil = now.Add(15 * time.Minute).Unix()
			i.block("provider")
			return nil
		}
	}
	i.Questions, _ = collect(j, r.Settings, f, form)
	if i.Greenhouse && !readBoard {
		i.Reason = "local_only"
	}
	var simple bool
	i.Recipient, i.Subject, i.Body, simple = draftMail(j, f)
	i.MailKind = mailKind(j, i.Questions, simple)
	if i.Recipient != "" {
		i.Reason = "manual_email"
	} else if !i.Greenhouse {
		i.Reason = "check_form"
	}
	i.classify()
	if fresh && i.MailKind == "resume" && s.armed.canOffer(*i) {
		return r.dispatch(ctx, i)
	}
	return nil
}

func (r *run) dispatch(ctx context.Context, i *Item) error {
	s, p := r.service, r.service.armed
	f, e := s.owners.Facts(ctx)
	if e != nil {
		i.block("profile")
		return nil
	}
	j, e := s.owners.Source(ctx, i.JobID)
	if e != nil || !p.allows(j, r.Settings, f, i) {
		return nil
	}
	pdf, e := s.owners.PDF(ctx, i.ResumeID)
	if e != nil || hash(string(pdf)) != p.digest {
		i.block("resume")
		return nil
	}
	defer clear(pdf)
	raw, e := message(p.sender, i, pdf, s.now())
	if e != nil {
		i.block("resume")
		return nil
	}
	defer clear(raw)
	i.Status = "sending"
	i.Attempted = true
	i.Reason = ""
	if e = r.save(ctx); e != nil {
		return e
	}
	// Recheck the original live source after the durable intent. Never send a
	// stored draft as-is, or retry an attempt after a process interruption.
	j, e = s.owners.Source(ctx, i.JobID)
	check := *i
	check.Status = "ready"
	check.Attempted = false
	if e != nil || !p.allows(j, r.Settings, f, &check) || ctx.Err() != nil {
		i.block("source")
		return nil
	}
	if s.revoked.Load() != s.authorized {
		i.block("cancelled")
		return nil
	}
	switch s.send(ctx, p, i.Recipient, raw) {
	case refused:
		i.block("delivery")
		s.disarm()
	case unknown:
		i.Status = "uncertain"
		s.disarm()
	case accepted:
		i.Status = "sent"
		i.SentOn = s.now().Format(time.DateOnly)
		if e = r.save(ctx); e != nil {
			s.disarm()
			return e
		}
		if s.owners.Record(ctx, i.JobID, i.ResumeID, i.SentOn) == nil {
			i.Status = "submitted"
			i.Submitted = i.SentOn
			i.minimize()
		}
	}
	return nil
}
