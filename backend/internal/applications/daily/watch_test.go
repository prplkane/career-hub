package daily

import (
	"context"
	"fmt"
	"testing"
	"time"

	"careerhub.local/backend/internal/discovery"
	"careerhub.local/backend/internal/discovery/publicjobresolver"
)

func (f *fixtures) Capture(_ context.Context, d discovery.CaptureRequest) (string, error) {
	if f.failedAt > 0 && len(f.captures)+1 == f.failedAt {
		return "", ErrUnavailable
	}
	outcome := "created"
	for _, old := range f.captures {
		if old["request_fingerprint"] == d["request_fingerprint"] {
			return "duplicate", nil
		}
		if old["posting_identity"] == d["posting_identity"] {
			outcome = "updated"
		}
	}
	f.captures = append(f.captures, d)
	return outcome, nil
}
func TestManualBoardCheck(t *testing.T) {
	f := fixture()
	s := f.service()
	list := []publicjobresolver.BoardPosting{
		{ID: "1", Title: "Engineer", Location: "Remote", Text: "First role"},
		{ID: "2", Title: "Senior Engineer", Location: "Remote"},
		{ID: "3", Title: "Engineer", Location: "London"},
		{ID: "4", Title: "Analyst", Location: "Hybrid"},
	}
	s.board = func(_ context.Context, token string) (publicjobresolver.BoardListing, error) {
		if token != "example" {
			t.Error("unsafe token")
		}
		f.requests++
		return publicjobresolver.BoardListing{Jobs: list, Total: len(list), Bytes: 400}, nil
	}
	filter := BoardFilter{Token: "example", Company: "Fictional", Titles: "engineer, Analyst", Exclude: "senior", Location: "remote, hybrid"}
	q := Request{Action: "check_board", Filter: &filter}
	v := act(t, s, q)
	if v.Watch.Created != 2 || v.Started != 0 || v.Watch.Status != "ok" || f.prepared != 0 || f.sends != 0 || len(f.captures) != 2 {
		t.Fatal("first check")
	}
	first := f.captures[0]
	if first["source_kind"] != "watcher" || first["content_scope"] != "page_visible" || first["posting_identity"] != "greenhouse:example:1" {
		t.Fatal("bad provenance")
	}
	q.Revision = v.Revision
	if _, err := s.Run(t.Context(), q); err != ErrChanged || f.requests != 1 {
		t.Fatal("cooldown bypassed")
	}
	f.now = f.now.Add(time.Minute)
	v = act(t, s, Request{Action: "disable_board"})
	s = f.serviceWithBoard(s)
	q.Revision = v.Revision
	if _, err := s.Run(t.Context(), q); err != ErrChanged || f.requests != 1 {
		t.Fatal("disabled board was checked")
	}
	v = act(t, s, Request{Action: "enable_board"})
	if v.Watch.Disabled || v.Watch.Filter != filter || len(v.Watch.LastIDs) != 2 {
		t.Fatal("lost filter or history while disabled")
	}
	v = act(t, s, q)
	if v.Watch.Duplicates != 2 || len(f.captures) != 2 {
		t.Fatal("replay")
	}
	f.now = f.now.Add(time.Minute)
	list[0].Text = "Updated role"
	list = list[:3]
	v = act(t, s, q)
	if v.Watch.Updated != 1 || v.Watch.Missing != 1 || v.Watch.Created != 0 {
		t.Fatal("changed or no longer matching")
	}
	f.now = f.now.Add(time.Minute)
	for n := range 11 {
		list = append(list, publicjobresolver.BoardPosting{ID: fmt.Sprint(n + 10), Title: "Analyst", Location: "Remote"})
	}
	v = act(t, s, q)
	if v.Watch.Status != "narrow" || len(f.captures) != 3 {
		t.Fatal("unbounded list")
	}
	v = act(t, s, Request{Action: "forget_board"})
	if v.Watch != nil || v.NextCheck == 0 || len(f.captures) != 3 {
		t.Fatal("forgot content or cooldown")
	}
}
func (f *fixtures) serviceWithBoard(previous *Service) *Service {
	s := f.service()
	s.board = previous.board
	return s
}

func TestBoardFailureAndRecovery(t *testing.T) {
	f := fixture()
	s := f.service()
	filter := BoardFilter{Token: "example", Company: "Test", Titles: "Engineer"}
	q := Request{Action: "check_board", Filter: &filter}
	s.board = func(context.Context, string) (publicjobresolver.BoardListing, error) {
		return publicjobresolver.BoardListing{}, ErrUnavailable
	}
	v := act(t, s, q)
	if v.Watch.Status != "unavailable" || v.BackoffUntil != f.now.Add(15*time.Minute).Unix() {
		t.Fatal("expected backoff")
	}
	f.now = f.now.Add(16 * time.Minute)
	s.board = func(context.Context, string) (publicjobresolver.BoardListing, error) {
		return publicjobresolver.BoardListing{Jobs: []publicjobresolver.BoardPosting{{ID: "1", Title: "Engineer"}, {ID: "2", Title: "Engineer"}}}, nil
	}
	f.failedAt = 2
	v = act(t, s, q)
	if v.Watch.Status != "partial" || v.Watch.Created != 1 || v.Watch.Success != 0 {
		t.Fatal("lost prior capture")
	}
	f.failedAt = 0
	f.now = f.now.Add(time.Minute)
	v = act(t, s, q)
	if v.Watch.Duplicates != 1 || v.Watch.Created != 1 || v.Watch.Status != "ok" {
		t.Fatal("bad recovery")
	}
}
