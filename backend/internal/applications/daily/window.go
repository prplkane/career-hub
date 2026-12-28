package daily

import (
	"slices"
	"time"
)

type quota struct {
	day           string
	started, open int
	next          int64
}

// A reservation keeps its original timestamp through retries and completion.
// Time zones affect calendar days, never the duration of a 24-hour window.
func (i *Item) rollingExpiry(loc *time.Location) int64 {
	if i.StartedAt != 0 {
		return i.StartedAt + (24 * time.Hour).Milliseconds()
	}
	// Older files have a date only. Use the end of that day as an upper
	// bound, so upgrading cannot silently create extra starts at midnight.
	day, _ := time.ParseInLocation(time.DateOnly, i.Day, loc)
	return day.AddDate(0, 0, 1).Add(24 * time.Hour).UnixMilli()
}

func (s *State) quota(now time.Time) quota {
	q := quota{day: now.Format(time.DateOnly)}
	var expiries []int64
	for n := range s.Items {
		i := &s.Items[n]
		if i.Status != "submitted" && i.Status != "skipped" {
			q.open++
		}
		if !s.Settings.Rolling {
			if i.Day == q.day {
				q.started++
			}
			continue
		}
		if expires := i.rollingExpiry(now.Location()); expires > now.UnixMilli() {
			expiries = append(expiries, expires)
			q.started++
		}
	}
	if s.Settings.Limit < 1 || q.started < s.Settings.Limit {
		return q
	}
	if s.Settings.Rolling {
		// Reducing the limit can require several expirations before one
		// more start fits. Stored order may differ from timestamp order.
		slices.Sort(expiries)
		q.next = expiries[q.started-s.Settings.Limit]
	} else {
		y, m, d := now.Date()
		q.next = time.Date(y, m, d+1, 0, 0, 0, 0, now.Location()).UnixMilli()
	}
	return q
}
