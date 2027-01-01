/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package state

import (
	"fmt"
	"strconv"
	"time"
)

// Window is the period a counter covers. Window{Size: d} is a fixed window, aligned
// with time.Truncate: windows start at whole multiples of d counted from 00:00 UTC on
// 1 January of year 1. A size that divides a day therefore starts at a multiple of
// the size after midnight UTC (a one-minute window on the minute, a 90-second window
// at 00:00:00, 00:01:30 and so on), and a 168-hour window starts on Monday at 00:00
// UTC. Calendar returns a calendar window, and Lifetime a window that never ends
// while the operator allows entries without expiry (enable_no_expiry) and otherwise
// starts again from zero the operator's maximum time-to-live after its counter's
// first increment. The zero Window is invalid.
type Window struct {
	// Size is a fixed window's length. It must be zero in a calendar or lifetime
	// window.
	Size time.Duration

	// calendar marks a window Calendar returned, and period is its period. A fixed
	// window has neither.
	calendar bool
	period   Period
	// zone is the name of a calendar window's zone, and loc the zone the store loaded
	// by that name, never the caller's location. loc is nil when Calendar refused it.
	zone string
	loc  *time.Location

	// lifetime marks a window Lifetime returned.
	lifetime bool
}

// lifetimeStart is a lifetime window's start. It means nothing: it only gives a
// lifetime counter one stored key, since the key builders write a window's start in
// Unix nanoseconds, which is 0 here and undefined for the zero time.
var lifetimeStart = time.Unix(0, 0).UTC()

// Lifetime returns a window with no end, for a counter that counts without resetting,
// such as a total number of calls per API key. Its counter never resets while the
// operator allows entries without expiry (enable_no_expiry). Otherwise it lives the
// operator's maximum time-to-live (24 hours by default) from its first increment, and
// the next increment after that starts it again from zero: a first increment at 10:00
// on Monday starts again at 10:00 on Tuesday. A policy can't read when. Bounds returns
// the Unix epoch as its start, which means nothing, and the zero time as its end.
func Lifetime() Window { return Window{lifetime: true} }

// Period is a calendar period for Calendar.
type Period int

const (
	// Day starts at midnight.
	Day Period = iota + 1
	// Week starts on Monday at midnight, as in ISO 8601.
	Week
	// Month starts at midnight on the 1st.
	Month
	// Year starts at midnight on 1 January.
	Year
)

// letter returns the period's letter in a window's identity, or 0 for an unknown
// period.
func (p Period) letter() byte {
	switch p {
	case Day:
		return 'd'
	case Week:
		return 'w'
	case Month:
		return 'm'
	case Year:
		return 'y'
	}
	return 0
}

// Calendar returns a window that starts at the beginning of each calendar period in
// loc (nil means UTC): midnight for a day, Monday midnight for a week, the 1st for a
// month, 1 January for a year. Its length follows the calendar, including months of
// 28 to 31 days and days of 23 or 25 hours when daylight saving time changes. Where a
// zone's clocks skip or repeat midnight, a period starts at the first instant of its
// first date.
//
// loc must be nil, time.UTC, or a zone named in the IANA time zone database, such as
// time.LoadLocation("Asia/Colombo"). The store uses only loc's name and looks the
// zone up again by that name with time.LoadLocation, which reads the zone files the
// gateway image ships, or the zone data embedded in the Policy Engine (time/tzdata)
// when it has none, so every replica running the same image computes the same
// window. time.Local is
// refused, because its meaning depends on each machine's configuration, and so is any
// name the database doesn't hold, including a time.FixedZone name and an empty name
// on any location but time.UTC. Calendar resolves the name when it is called; a
// window it couldn't resolve fails Validate, and a counter call with it returns
// ErrInvalidWindow.
func Calendar(p Period, loc *time.Location) Window {
	w := Window{calendar: true, period: p}
	if loc == nil || loc == time.UTC {
		w.zone, w.loc = "UTC", time.UTC
		return w
	}
	w.zone = loc.String()
	if loc == time.Local || w.zone == "" || w.zone == "Local" {
		return w // refused: loc stays nil
	}
	resolved, err := time.LoadLocation(w.zone)
	if err != nil || resolved == time.Local {
		return w
	}
	w.loc = resolved
	return w
}

// Validate reports whether w is a usable window, returning an error matching
// ErrInvalidWindow if it is the zero Window, a fixed window whose size is zero or
// negative, a calendar window with an unknown period or with a non-zero Size, a
// calendar window whose zone Calendar refused, or a lifetime window with a non-zero
// Size. Every implementation (the store's tiers and statetest) calls it, so the rules
// live in one place. The error names neither the zone nor any key.
func (w Window) Validate() error {
	if w.lifetime {
		if w.Size != 0 {
			return fmt.Errorf("%w: a lifetime window has no size", ErrInvalidWindow)
		}
		return nil
	}
	if !w.calendar {
		if w.Size <= 0 {
			return fmt.Errorf("%w: a fixed window's size must be positive", ErrInvalidWindow)
		}
		return nil
	}
	if w.period.letter() == 0 {
		return fmt.Errorf("%w: unknown calendar period", ErrInvalidWindow)
	}
	if w.Size != 0 {
		return fmt.Errorf("%w: a calendar window has no size", ErrInvalidWindow)
	}
	if w.loc == nil {
		return fmt.Errorf("%w: the calendar window's time zone must be UTC or an IANA zone name, not the machine's local zone", ErrInvalidWindow)
	}
	return nil
}

// Identity returns the window's identity, the part of a counter's key that tells two
// windows on one key apart (data-model.md, Counter identity): "F" and the size in
// nanoseconds for a fixed window, "C", the period letter (d, w, m, y) and the zone
// name for a calendar window, or "L" for a lifetime window, for example
// "F60000000000" or "CmAsia/Colombo". It is "" for a window that fails Validate. The format is part of the stored key layout:
// it changes only together with the key format version, with the upgrade path stated
// in the release notes, because replicas that disagree on it would count one counter
// under two keys during a rolling upgrade.
func (w Window) Identity() string {
	if w.Validate() != nil {
		return ""
	}
	if w.lifetime {
		return "L"
	}
	if !w.calendar {
		return "F" + strconv.FormatInt(int64(w.Size), 10)
	}
	return "C" + string(w.period.letter()) + w.zone
}

// Bounds returns the start and end of the window that contains t, computed in the
// zone Calendar resolved: start <= t < end. For a lifetime window it returns the Unix
// epoch, which means nothing, and the zero time, since there is no end. For a window
// that fails Validate it returns two zero times.
func (w Window) Bounds(t time.Time) (start, end time.Time) {
	if w.Validate() != nil {
		return time.Time{}, time.Time{}
	}
	if w.lifetime {
		return lifetimeStart, time.Time{}
	}
	if !w.calendar {
		start = t.Truncate(w.Size)
		return start, start.Add(w.Size)
	}

	// The period's first day, in the zone's calendar, then the start of that period
	// and of the next. Both come from dayStart, so a period's end is always the next
	// period's start, whatever daylight saving time does.
	lt := t.In(w.loc)
	y, m, d := lt.Date()
	switch w.period {
	case Day:
	case Week:
		d -= (int(lt.Weekday()) + 6) % 7 // days since Monday
	case Month:
		d = 1
	case Year:
		m, d = time.January, 1
	}
	at := func(n int) time.Time { return w.periodStart(y, m, d, n) }
	start, end = at(0), at(1)

	// Where a zone's clocks go back across midnight, an instant late on one date can
	// come after the next date has begun. Step to the period that holds t.
	for i := -1; t.Before(start); i-- {
		start, end = at(i), start
	}
	for i := 2; !t.Before(end); i++ {
		start, end = end, at(i)
	}
	return start, end
}

// periodStart returns the start of the nth period after the one starting on day
// (y, m, d) in the window's zone: the first instant of that period's first day.
func (w Window) periodStart(y int, m time.Month, d, n int) time.Time {
	switch w.period {
	case Day:
		d += n
	case Week:
		d += 7 * n
	case Month:
		m += time.Month(n)
	case Year:
		y += n
	}
	return dayStart(y, m, d, w.loc)
}

// dayStart returns the first instant whose date in loc is the day (y, m, d), which
// time.Date normalizes. That is midnight on most days, but not where the zone's
// clocks skip or repeat midnight, which time.Date resolves to the evening before or
// to the second midnight. Where a whole day is skipped (Pacific/Apia, 30 December
// 2011), it is the first instant of the next day.
func dayStart(y int, m time.Month, d int, loc *time.Location) time.Time {
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	onOrAfterDay := func(t time.Time) bool {
		ty, tm, td := t.Date()
		return !time.Date(ty, tm, td, 0, 0, 0, 0, time.UTC).Before(day)
	}
	s := time.Date(y, m, d, 0, 0, 0, 0, loc)
	// Each step moves s across one zone transition; a day spans at most a few.
	for range 4 {
		if !onOrAfterDay(s) {
			// Midnight was skipped and s is the evening before: the day starts when
			// the zone in effect at s ends.
			_, end := s.ZoneBounds()
			if end.IsZero() {
				return s
			}
			s = end
			continue
		}
		zoneStart, _ := s.ZoneBounds()
		if zoneStart.IsZero() {
			return s
		}
		prev := zoneStart.Add(-time.Nanosecond)
		if !onOrAfterDay(prev) {
			return s
		}
		// The day had already begun before the zone in effect at s, as when midnight
		// comes twice: it starts at midnight in the previous zone's offset, or where
		// that zone starts, whichever is later.
		_, offset := prev.Zone()
		s = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.FixedZone("", offset)).In(loc)
		if prevStart, _ := prev.ZoneBounds(); !prevStart.IsZero() && s.Before(prevStart) {
			s = prevStart
		}
	}
	return s
}
