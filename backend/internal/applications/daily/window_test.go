package daily

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestRollingMidnightAndExactExpiry(t *testing.T) {
	f := fixture()
	for _, id := range []string{"one", "two", "three", "four"} {
		f.job(id, "When are you available?")
	}
	first := f.now
	cfg := Settings{Enabled: true, Limit: 2, Rolling: true}
	s := f.service()
	act(t, s, Request{Action: "configure", Settings: &cfg})
	act(t, s, Request{Action: "tick"})
	f.now = first.Add(2 * time.Minute)
	v := act(t, s, Request{Action: "tick"})
	if v.Started != 2 || v.More || v.NextStartAt != first.Add(24*time.Hour).UnixMilli() {
		t.Fatalf("wrong first release: %d", v.NextStartAt)
	}
	act(t, s, Request{Action: "skip", JobID: "one"})
	act(t, s, Request{Action: "answer", JobID: "two", Answers: []string{"Monday"}})
	act(t, s, Request{Action: "confirm", JobID: "two", Confirmed: true})
	f.now = first.Add(7 * time.Minute)
	s = f.service()
	v = act(t, s, Request{Action: "tick"})
	if v.Today != "2026-12-29" || v.Started != 2 || len(v.Items) != 0 || f.prepared != 2 || f.sends != 0 {
		t.Fatal("midnight, closing, or restart freed a rolling start")
	}
	cfg.Rolling = false
	act(t, s, Request{Action: "configure", Settings: &cfg})
	v = act(t, s, Request{Action: "refresh"})
	if v.Started != 0 || v.NextStartAt != 0 {
		t.Fatal("calendar should have reset")
	}
	cfg.Rolling = true
	v = act(t, s, Request{Action: "configure", Settings: &cfg})
	if v.Started != 2 {
		t.Fatal("lost recent receipts when switching windows")
	}
	f.now = first.Add(24*time.Hour - time.Millisecond)
	act(t, s, Request{Action: "tick"})
	if f.prepared != 2 {
		t.Fatal("one millisecond early")
	}
	f.now = first.Add(24 * time.Hour)
	v = act(t, s, Request{Action: "tick"})
	if f.prepared != 3 || v.Started != 2 || v.More || v.NextStartAt != first.Add(24*time.Hour+2*time.Minute).UnixMilli() {
		t.Fatal("wrong second expiry")
	}
	f.now = f.now.Add(2 * time.Minute)
	v = act(t, s, Request{Action: "tick"})
	if f.prepared != 4 || v.Started != 2 || len(v.Items) != 2 || f.recorded != 1 {
		t.Fatal("quota or remaining receipts changed")
	}
	var state State
	if json.Unmarshal(f.file.raw, &state) != nil || len(state.Items) != 2 {
		t.Fatal("expired receipts not pruned")
	}
}

func TestRollingLegacyDayAndLowerLimit(t *testing.T) {
	f := fixture()
	s := f.service()
	f.job("past", "Role")
	f.job("new", "Another role")
	first := f.now
	act(t, s, Request{Action: "run"})
	var data map[string]any
	if json.Unmarshal(f.file.raw, &data) != nil {
		t.Fatal("fixture")
	}
	delete(data["settings"].(map[string]any), "rolling")
	delete(data["items"].([]any)[0].(map[string]any), "started_at")
	f.file.raw, _ = json.Marshal(data)
	f.now = first.Add(7 * time.Minute)
	v := act(t, f.service(), Request{Action: "view"})
	if v.Settings.Rolling || v.Started != 0 {
		t.Fatal("legacy files keep local day")
	}
	act(t, s, Request{Action: "configure", Settings: &Settings{Limit: 1, Rolling: true}})
	v = act(t, s, Request{Action: "run"})
	want := time.Date(2026, 12, 30, 0, 0, 0, 0, first.Location())
	if v.Started != 1 || v.NextStartAt != want.UnixMilli() || f.prepared != 1 {
		t.Fatal("legacy expiry was not conservative")
	}
	f.now = want
	v = act(t, s, Request{Action: "run"})
	if v.Started != 1 || f.prepared != 2 || len(v.Items) != 2 {
		t.Fatal("legacy card must carry forward")
	}
	state := State{Settings: Settings{Limit: 1, Rolling: true}, Items: []Item{
		{StartedAt: first.Add(-time.Hour).UnixMilli()},
		{StartedAt: first.Add(-3 * time.Hour).UnixMilli()},
		{StartedAt: first.Add(-2 * time.Hour).UnixMilli()},
	}}
	q := state.quota(first)
	if q.started != 3 || q.next != first.Add(23*time.Hour).UnixMilli() {
		t.Fatal("must release enough slots under a lower limit")
	}
	state.Settings.Limit = 2
	if state.quota(first).next != first.Add(22*time.Hour).UnixMilli() {
		t.Fatal("wrong expiry rank")
	}
}

func TestRollingRecoveryAndTimeZone(t *testing.T) {
	f := fixture()
	f.job("one", "Which location?")
	f.job("two", "Which location?")
	s := f.service()
	v := act(t, s, Request{Action: "configure", Settings: &Settings{Limit: 1, Rolling: true}})
	f.file.failWhen = `"status":"review"`
	if _, err := s.Run(t.Context(), Request{Action: "run", Revision: v.Revision}); err != ErrUnavailable {
		t.Fatal("wanted interruption")
	}
	f.file.failWhen = ""
	first := f.now
	f.now = f.now.Add(time.Hour).In(time.FixedZone("next zone", 10*3600))
	v = act(t, f.service(), Request{Action: "run"})
	if v.Started != 1 || f.prepared != 1 || v.Items[0].StartedAt != first.UnixMilli() || v.NextStartAt != first.Add(24*time.Hour).UnixMilli() {
		t.Fatal("restart changed the reserved start")
	}
	f.now = first.Add(24 * time.Hour)
	v = act(t, s, Request{Action: "run"})
	if len(v.Items) != 2 || v.Started != 1 || f.prepared != 2 {
		t.Fatal("carryover used a second slot")
	}
}

func TestRollingLargePoolAndCarryover(t *testing.T) {
	f := fixture()
	for i := range 501 {
		f.job(fmt.Sprint(i), "Which location?")
	}
	s := f.service()
	cfg := Settings{Limit: 100, Enabled: true, Rolling: true}
	act(t, s, Request{Action: "configure", Settings: &cfg})
	for day := range 5 {
		var v View
		for n := range 100 {
			v = act(t, s, Request{Action: "tick"})
			if v.Started != n+1 || v.More != (n < 99) {
				t.Fatalf("day %d count %d more %t", day, v.Started, v.More)
			}
		}
		if len(v.Items) != (day+1)*100 || f.prepared != len(v.Items) || v.QueueFull != (day == 4) {
			t.Fatal("open work lost or counted twice")
		}
		act(t, f.service(), Request{Action: "tick"})
		if f.prepared != len(v.Items) {
			t.Fatal("restart exceeded cap")
		}
		f.now = f.now.Add(24 * time.Hour)
	}
	v := act(t, s, Request{Action: "view"})
	if _, e := s.Run(t.Context(), Request{Action: "tick", Revision: v.Revision}); e != ErrCapacity {
		t.Fatal("open queue must stay bounded")
	}
	act(t, s, Request{Action: "skip", JobID: "0"})
	v = act(t, s, Request{Action: "tick"})
	if !v.QueueFull || v.Started != 1 || f.prepared != 501 || f.sends != 0 || f.requests != 0 || f.recorded != 0 {
		t.Fatal("capacity recovery or unexpected external action")
	}
}
