package main

import (
	"strconv"
	"strings"
	"time"
)

// Schedule is the app's own schedule shape (shared/schedule.js in zod-pwa), so a routine made in the web app runs the same way here when the app
// is closed. Modes: manual (never by itself), once (datetime), interval (every IntervalSec), weekly (Days, Time; "daily" and "weekdays" are
// weekly with every day or Monday to Friday) and monthly (Dom, or Nth + Weekday; Time). Times are the computer's local time.
type Schedule struct {
	Mode        string `json:"mode"`
	Time        string `json:"time,omitempty"`    // HH:MM
	Days        []int  `json:"days,omitempty"`    // 0 = Sunday
	Weekday     int    `json:"weekday,omitempty"` // monthly nth weekday, or a single weekly day on an old record
	IntervalSec int    `json:"intervalSec,omitempty"`
	Datetime    string `json:"datetime,omitempty"` // once: 2026-12-01T09:00, local
	Dom         int    `json:"dom,omitempty"`
	Nth         int    `json:"nth,omitempty"` // monthly: 1-4, or -1 for the last
}

// hm reads "HH:MM"; anything unreadable is 09:00 (the app does the same).
func hm(v string) (int, int) {
	h, m := 9, 0
	if a, b, ok := strings.Cut(v, ":"); ok {
		x, e1 := strconv.Atoi(strings.TrimSpace(a))
		y, e2 := strconv.Atoi(strings.TrimSpace(b))
		if e1 == nil && e2 == nil && x >= 0 && x <= 23 && y >= 0 && y <= 59 {
			h, m = x, y
		}
	}
	return h, m
}

func dayNo(n int) int { return ((n % 7) + 7) % 7 }

func (s Schedule) activeDays() []int {
	switch s.Mode {
	case "daily":
		return []int{0, 1, 2, 3, 4, 5, 6}
	case "weekdays":
		return []int{1, 2, 3, 4, 5}
	case "weekly":
		if len(s.Days) == 0 {
			return []int{dayNo(s.Weekday)}
		}
		out := make([]int, 0, len(s.Days))
		for _, d := range s.Days {
			out = append(out, dayNo(d))
		}
		return out
	}
	return nil
}

func contains7(list []int, d int) bool {
	for _, x := range list {
		if x == d {
			return true
		}
	}
	return false
}

// monthlyDay: the day of month (1-31) a monthly schedule falls on in month mo (0-11, may overflow into the next year) of year y.
func monthlyDay(y, mo int, s Schedule, loc *time.Location) int {
	last := time.Date(y, time.Month(mo+1)+1, 0, 0, 0, 0, 0, loc).Day()
	if s.Nth != 0 {
		wd := dayNo(s.Weekday)
		if s.Nth < 0 {
			lastWd := int(time.Date(y, time.Month(mo+1), last, 0, 0, 0, 0, loc).Weekday())
			return last - ((lastWd - wd + 7) % 7)
		}
		firstWd := int(time.Date(y, time.Month(mo+1), 1, 0, 0, 0, 0, loc).Weekday())
		n := s.Nth
		if n > 4 {
			n = 4
		}
		d := 1 + ((wd - firstWd + 7) % 7) + (n-1)*7
		if d > last {
			d = last
		}
		return d
	}
	d := s.Dom
	if d < 1 {
		d = 1
	}
	if d > last {
		d = last
	}
	return d
}

// next is the first time the schedule fires after base (zero when it never does). For an interval, base is the last run (or when it was made).
func (s Schedule) next(base time.Time) time.Time {
	loc := base.Location()
	switch s.Mode {
	case "once":
		t, err := time.ParseInLocation("2006-01-02T15:04", s.Datetime, loc)
		if err != nil {
			return time.Time{}
		}
		return t
	case "interval":
		sec := s.IntervalSec
		if sec < 1 {
			sec = 60
		}
		return base.Add(time.Duration(sec) * time.Second)
	case "daily", "weekdays", "weekly":
		days := s.activeDays()
		h, m := hm(s.Time)
		next := time.Date(base.Year(), base.Month(), base.Day(), h, m, 0, 0, loc)
		for i := 0; i < 8 && (!contains7(days, int(next.Weekday())) || !next.After(base)); i++ {
			next = next.AddDate(0, 0, 1)
		}
		return next
	case "monthly":
		h, m := hm(s.Time)
		for add := 0; add < 3; add++ {
			y, mo := base.Year(), int(base.Month())-1+add
			d := monthlyDay(y, mo, s, loc)
			at := time.Date(y, time.Month(mo+1), d, h, m, 0, 0, loc)
			if at.After(base) {
				return at
			}
		}
	}
	return time.Time{}
}

// due says whether a routine on this schedule should start now. A run missed while the daemon was off happens once when it is back.
func (s Schedule) due(lastRun, created, now time.Time) bool {
	switch s.Mode {
	case "manual", "":
		return false
	case "once":
		at := s.next(now)
		return !at.IsZero() && lastRun.IsZero() && !now.Before(at)
	}
	base := lastRun
	if base.Before(created) {
		base = created
	}
	n := s.next(base)
	return !n.IsZero() && !now.Before(n)
}

// nextRun is for display: when it will run next (zero for a manual or finished one).
func (s Schedule) nextRun(lastRun, created, now time.Time) time.Time {
	switch s.Mode {
	case "manual", "":
		return time.Time{}
	case "once":
		if !lastRun.IsZero() {
			return time.Time{}
		}
		return s.next(now)
	case "interval":
		base := lastRun
		if base.Before(created) {
			base = created
		}
		n := s.next(base)
		if n.Before(now) {
			return now
		}
		return n
	}
	return s.next(now)
}

// text is a short description for lists: "weekly 09:00", "every 900 s", ...
func (s Schedule) text() string {
	switch s.Mode {
	case "interval":
		return "every " + strconv.Itoa(s.IntervalSec) + " s"
	case "once":
		return "once " + s.Datetime
	case "manual", "":
		return "by hand"
	case "monthly":
		return "monthly " + s.Time
	}
	return s.Mode + " " + s.Time
}
