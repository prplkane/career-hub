package daily

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"careerhub.local/backend/internal/discovery"
	"careerhub.local/backend/internal/discovery/publicjobresolver"
)

type BoardFilter struct {
	Token    string `json:"token"`
	Company  string `json:"company"`
	Titles   string `json:"titles"`
	Exclude  string `json:"exclude"`
	Location string `json:"location"`
}

func (f BoardFilter) valid() bool {
	return publicjobresolver.ValidBoardToken(f.Token) && strings.TrimSpace(f.Company) != "" && plain(f.Company, 160) && len(terms(f.Titles)) > 0 && plain(f.Titles, 500) && plain(f.Exclude, 500) && plain(f.Location, 300)
}
func (f BoardFilter) matches(p publicjobresolver.BoardPosting) bool {
	return matches(p.Title, f.Titles) && !matches(p.Title, f.Exclude) && (strings.TrimSpace(f.Location) == "" || matches(p.Location, f.Location))
}

type BoardCheck struct {
	Disabled   bool        `json:"disabled,omitempty"`
	Filter     BoardFilter `json:"filter"`
	Attempt    int64       `json:"attempt"`
	Success    int64       `json:"success,omitempty"`
	Status     string      `json:"status"`
	LastIDs    []string    `json:"last_ids,omitempty"`
	Total      int         `json:"total"`
	Matched    int         `json:"matched"`
	Skipped    int         `json:"skipped"`
	Created    int         `json:"created"`
	Updated    int         `json:"updated"`
	Duplicates int         `json:"duplicates"`
	Missing    int         `json:"missing"`
	Bytes      int         `json:"bytes"`
	Millis     int64       `json:"millis"`
}

func observation(filter BoardFilter, job publicjobresolver.BoardPosting) discovery.CaptureRequest {
	d := discovery.CaptureRequest{
		"source_kind": "watcher", "source_channel": "greenhouse",
		"observed_url": job.URL, "posting_identity": "greenhouse:" + filter.Token + ":" + job.ID, "title": job.Title,
		"company": filter.Company, "location": job.Location, "content_scope": "page_visible", "source_text": job.Text,
		"metadata": map[string]any{"adapter_version": 1, "provider": "greenhouse", "posting_id": job.ID, "provider_updated_at": job.Updated, "payload_sha256": job.SHA256},
	}
	raw, _ := json.Marshal(d)
	d["request_fingerprint"] = "greenhouse-v1:" + hash(string(raw))
	return d
}

func (r *run) checkBoard(ctx context.Context, f *BoardFilter, now time.Time) error {
	if f == nil || !f.valid() {
		return ErrInvalid
	}
	if (r.Watch != nil && r.Watch.Disabled) || r.NextCheck > now.Unix() || r.BackoffUntil > now.Unix() {
		return ErrChanged
	}
	c := &BoardCheck{Filter: *f, Attempt: now.Unix(), Status: "interrupted"}
	if r.Watch != nil && r.Watch.Filter == *f {
		c.LastIDs = r.Watch.LastIDs
		c.Success = r.Watch.Success
	}
	r.Watch = c
	r.NextCheck = now.Add(time.Minute).Unix()
	if err := r.save(ctx); err != nil {
		return err
	}
	list, err := r.service.board(ctx, f.Token)
	if err != nil {
		r.BackoffUntil = now.Add(15 * time.Minute).Unix()
		c.Status = "unavailable"
	} else {
		c.Total, c.Skipped, c.Bytes = list.Total, list.Invalid, list.Bytes
		r.captureMatches(ctx, c, list.Jobs)
	}
	c.Millis = r.service.now().Sub(now).Milliseconds()
	return r.save(ctx)
}

func (r *run) captureMatches(ctx context.Context, c *BoardCheck, jobs []publicjobresolver.BoardPosting) {
	ids := []string{}
	for _, post := range jobs {
		if c.Filter.matches(post) {
			ids = append(ids, post.ID)
		}
	}
	c.Matched = len(ids)
	if len(ids) > 10 {
		c.Status = "narrow"
		return
	}
	for _, job := range jobs {
		if !c.Filter.matches(job) {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		result, e := r.service.owners.Capture(ctx, observation(c.Filter, job))
		if e != nil {
			c.Status = "partial"
			return
		}
		switch result {
		case "created":
			c.Created++
		case "updated":
			c.Updated++
		case "duplicate":
			c.Duplicates++
		default:
			c.Status = "partial"
			return
		}
	}
	c.Status = "ok"
	if c.Skipped != 0 {
		c.Status = "incomplete"
		return
	}
	// Absence can be a changed title or location. Never infer a closure.
	for _, id := range c.LastIDs {
		if !slices.Contains(ids, id) {
			c.Missing++
		}
	}
	c.LastIDs = ids
	c.Success = c.Attempt
}
