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
	"errors"
	"testing"
	"time"
	_ "time/tzdata" // the tests resolve the same zones on every machine, as the Policy Engine does
)

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return loc
}

func mustValid(t *testing.T, w Window) {
	t.Helper()
	if err := w.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
}

// checkBounds asserts that the window containing at runs from wantStart to wantEnd.
func checkBounds(t *testing.T, w Window, at, wantStart, wantEnd time.Time) {
	t.Helper()
	start, end := w.Bounds(at)
	if !start.Equal(wantStart) || !end.Equal(wantEnd) {
		t.Errorf("Bounds(%s) = [%s, %s), want [%s, %s)", at, start, end, wantStart, wantEnd)
	}
}

// Window{Size: d} keeps its meaning: aligned with time.Truncate, in every zone.
func TestFixedWindowBounds(t *testing.T) {
	now := time.Date(2026, 12, 11, 14, 53, 20, 500_000_000, time.UTC) // a Friday
	for _, c := range []struct {
		size time.Duration
		want time.Time
	}{
		{time.Minute, time.Date(2026, 12, 11, 14, 53, 0, 0, time.UTC)},
		{time.Hour, time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)},
		{24 * time.Hour, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)},
		{7 * 24 * time.Hour, time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)}, // Monday
	} {
		w := Window{Size: c.size}
		mustValid(t, w)
		checkBounds(t, w, now, c.want, c.want.Add(c.size))
		// The caller's zone never moves a fixed window.
		checkBounds(t, w, now.In(mustZone(t, "Asia/Kolkata")), c.want, c.want.Add(c.size))
	}
}

// Months of 28 to 31 days, including February of the leap year 2028.
func TestCalendarMonthLengths(t *testing.T) {
	w := Calendar(Month, nil)
	mustValid(t, w)
	for _, c := range []struct {
		at   time.Time
		days int
	}{
		{time.Date(2027, 2, 14, 12, 0, 0, 0, time.UTC), 28},
		{time.Date(2028, 2, 29, 23, 59, 59, 0, time.UTC), 29},
		{time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC), 30},
		{time.Date(2027, 1, 31, 23, 0, 0, 0, time.UTC), 31},
	} {
		start, end := w.Bounds(c.at)
		wantStart := time.Date(c.at.Year(), c.at.Month(), 1, 0, 0, 0, 0, time.UTC)
		if !start.Equal(wantStart) {
			t.Errorf("Bounds(%s) start = %s, want %s", c.at, start, wantStart)
		}
		if got := end.Sub(start); got != time.Duration(c.days)*24*time.Hour {
			t.Errorf("the month containing %s lasts %s, want %d days", c.at, got, c.days)
		}
	}
}

func TestCalendarNewYear(t *testing.T) {
	w := Calendar(Year, nil)
	mustValid(t, w)
	last := time.Date(2027, 12, 31, 23, 59, 59, 999_999_999, time.UTC)
	checkBounds(t, w, last, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC))
	checkBounds(t, w, last.Add(time.Nanosecond), time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2029, 1, 1, 0, 0, 0, 0, time.UTC))
	// The month and the week roll over at the new year too.
	checkBounds(t, Calendar(Month, nil), last, time.Date(2027, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC))
	// 1 January 2028 is a Saturday: its week started on Monday 27 December 2027.
	checkBounds(t, Calendar(Week, nil), last.Add(time.Nanosecond), time.Date(2027, 12, 27, 0, 0, 0, 0, time.UTC), time.Date(2028, 1, 3, 0, 0, 0, 0, time.UTC))
}

// Weeks start on Monday, as in ISO 8601.
func TestCalendarWeeksStartOnMonday(t *testing.T) {
	w := Calendar(Week, nil)
	mustValid(t, w)
	monday := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	next := monday.AddDate(0, 0, 7)
	for _, at := range []time.Time{
		monday,
		time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC),    // Tuesday
		time.Date(2026, 12, 20, 23, 59, 59, 0, time.UTC), // Sunday
		next.Add(-time.Nanosecond),                       // the last instant of the week
	} {
		checkBounds(t, w, at, monday, next)
	}
	checkBounds(t, w, next, next, next.AddDate(0, 0, 7))
}

// Days of 23 and 25 hours in America/New_York, and of 23.5 and 24.5 hours in
// Australia/Lord_Howe, whose daylight-saving shift is 30 minutes.
func TestCalendarDaysAcrossDaylightSaving(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	lh := mustZone(t, "Australia/Lord_Howe")
	for _, c := range []struct {
		loc  *time.Location
		day  time.Time
		want time.Duration
	}{
		{ny, time.Date(2027, 3, 14, 12, 0, 0, 0, ny), 23 * time.Hour}, // clocks go forward
		{ny, time.Date(2027, 11, 7, 12, 0, 0, 0, ny), 25 * time.Hour}, // clocks go back
		{ny, time.Date(2027, 6, 1, 12, 0, 0, 0, ny), 24 * time.Hour},  // an ordinary day
		{lh, time.Date(2027, 10, 3, 12, 0, 0, 0, lh), 23*time.Hour + 30*time.Minute},
		{lh, time.Date(2027, 4, 4, 12, 0, 0, 0, lh), 24*time.Hour + 30*time.Minute},
	} {
		w := Calendar(Day, c.loc)
		mustValid(t, w)
		start, end := w.Bounds(c.day)
		y, m, d := c.day.Date()
		if want := time.Date(y, m, d, 0, 0, 0, 0, c.loc); !start.Equal(want) {
			t.Errorf("%s: day of %s starts at %s, want %s", c.loc, c.day, start, want)
		}
		if got := end.Sub(start); got != c.want {
			t.Errorf("%s: the day of %s lasts %s, want %s", c.loc, c.day.Format(time.DateOnly), got, c.want)
		}
		// The day just before the change ends where this one starts.
		_, prevEnd := w.Bounds(start.Add(-time.Nanosecond))
		if !prevEnd.Equal(start) {
			t.Errorf("%s: the previous day ends at %s, want %s", c.loc, prevEnd, start)
		}
	}
}

// March 2027 in America/New_York crosses the change to daylight-saving time, so it
// is one hour short of 31 days.
func TestCalendarMonthAcrossDaylightSaving(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	w := Calendar(Month, ny)
	mustValid(t, w)
	start, end := w.Bounds(time.Date(2027, 3, 20, 0, 0, 0, 0, ny))
	checkBounds(t, w, time.Date(2027, 3, 20, 0, 0, 0, 0, ny), time.Date(2027, 3, 1, 0, 0, 0, 0, ny), time.Date(2027, 4, 1, 0, 0, 0, 0, ny))
	if got := end.Sub(start); got != 31*24*time.Hour-time.Hour {
		t.Errorf("March 2027 in New York lasts %s, want 31 days less one hour", got)
	}
}

// Zones whose offsets aren't whole hours: the day starts at local midnight.
func TestCalendarFractionalOffsets(t *testing.T) {
	for _, c := range []struct {
		zone          string
		utcOfDayStart time.Time
	}{
		{"Asia/Kolkata", time.Date(2027, 1, 14, 18, 30, 0, 0, time.UTC)},   // +05:30
		{"Asia/Kathmandu", time.Date(2027, 1, 14, 18, 15, 0, 0, time.UTC)}, // +05:45
	} {
		w := Calendar(Day, mustZone(t, c.zone))
		mustValid(t, w)
		at := time.Date(2027, 1, 15, 3, 0, 0, 0, time.UTC) // 08:30 or 08:45 local
		checkBounds(t, w, at, c.utcOfDayStart, c.utcOfDayStart.Add(24*time.Hour))
		// 18:00 UTC is still the previous local day.
		checkBounds(t, w, c.utcOfDayStart.Add(-time.Nanosecond), c.utcOfDayStart.Add(-24*time.Hour), c.utcOfDayStart)
	}
}

// The instant a window ends belongs to the next window.
func TestTheInstantAWindowEnds(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	for name, w := range map[string]Window{
		"fixed": {Size: time.Hour},
		"day":   Calendar(Day, ny),
		"week":  Calendar(Week, ny),
		"month": Calendar(Month, ny),
		"year":  Calendar(Year, ny),
	} {
		_, end := w.Bounds(time.Date(2027, 3, 14, 1, 30, 0, 0, ny))
		start, _ := w.Bounds(end)
		if !start.Equal(end) {
			t.Errorf("%s: the window containing its predecessor's end starts at %s, want %s", name, start, end)
		}
		_, lastEnd := w.Bounds(end.Add(-time.Nanosecond))
		if !lastEnd.Equal(end) {
			t.Errorf("%s: one nanosecond before the end lies in a window ending %s, want %s", name, lastEnd, end)
		}
	}
}

// Identity matches data-model.md, Counter identity.
func TestWindowIdentity(t *testing.T) {
	colombo := mustZone(t, "Asia/Colombo")
	for _, c := range []struct {
		w    Window
		want string
	}{
		{Window{Size: time.Minute}, "F60000000000"},
		{Window{Size: time.Hour}, "F3600000000000"},
		{Calendar(Day, nil), "CdUTC"},
		{Calendar(Day, time.UTC), "CdUTC"},
		{Calendar(Week, colombo), "CwAsia/Colombo"},
		{Calendar(Month, colombo), "CmAsia/Colombo"},
		{Calendar(Year, mustZone(t, "America/New_York")), "CyAmerica/New_York"},
	} {
		if got := c.w.Identity(); got != c.want {
			t.Errorf("Identity() = %q, want %q", got, c.want)
		}
	}
}

// Every refused window fails Validate with ErrInvalidWindow, has no identity and no
// bounds.
func TestRefusedWindows(t *testing.T) {
	sizedCalendar := Calendar(Day, nil)
	sizedCalendar.Size = time.Hour
	for name, w := range map[string]Window{
		"zero":                          {},
		"negative size":                 {Size: -time.Second},
		"unknown period":                Calendar(Period(9), nil),
		"period zero":                   Calendar(Period(0), nil),
		"period zero with a size":       periodZeroWithSize(),
		"time.Local":                    Calendar(Day, time.Local),
		"a fixed zone's name":           Calendar(Day, time.FixedZone("IST", 19800)),
		"a fixed zone without a name":   Calendar(Month, time.FixedZone("", 3600)),
		"an empty location":             Calendar(Month, &time.Location{}),
		"a calendar window with a size": sizedCalendar,
		"a lifetime window with a size": sizedLifetime(),
	} {
		err := w.Validate()
		if !errors.Is(err, ErrInvalidWindow) {
			t.Errorf("%s: Validate() = %v, want ErrInvalidWindow", name, err)
		}
		if id := w.Identity(); id != "" {
			t.Errorf("%s: Identity() = %q, want \"\"", name, id)
		}
		start, end := w.Bounds(time.Now())
		if !start.IsZero() || !end.IsZero() {
			t.Errorf("%s: Bounds() = [%s, %s), want two zero times", name, start, end)
		}
	}
	// time.LoadLocation("Local") returns time.Local, so the name is refused too.
	if loc, err := time.LoadLocation("Local"); err == nil {
		if err := Calendar(Day, loc).Validate(); !errors.Is(err, ErrInvalidWindow) {
			t.Errorf("a zone named Local: Validate() = %v, want ErrInvalidWindow", err)
		}
	}
}

// A time.FixedZone that borrows an IANA name is looked up again by that name, so the
// window follows the real zone, not the caller's offset.
func TestCalendarUsesTheZoneNameNotTheCallersLocation(t *testing.T) {
	impostor := time.FixedZone("Asia/Colombo", 3600) // the real zone is +05:30
	w := Calendar(Day, impostor)
	mustValid(t, w)
	if got := w.Identity(); got != "CdAsia/Colombo" {
		t.Errorf("Identity() = %q, want CdAsia/Colombo", got)
	}
	dayStart := time.Date(2027, 1, 14, 18, 30, 0, 0, time.UTC)
	checkBounds(t, w, time.Date(2027, 1, 15, 3, 0, 0, 0, time.UTC), dayStart, dayStart.Add(24*time.Hour))
}

// Validate's error names no key or value; it says what is wrong with the window.
func TestInvalidWindowErrorsAreSentinels(t *testing.T) {
	for _, err := range []error{ErrInvalidWindow, ErrInvalidAmount, ErrOverflow} {
		if err == nil || err.Error() == "" {
			t.Fatalf("a counter sentinel is missing or empty: %v", err)
		}
	}
	if errors.Is(ErrInvalidWindow, ErrInvalidKey) || errors.Is(ErrInvalidAmount, ErrOverflow) {
		t.Error("the counter sentinels must be distinct")
	}
}

// sizedLifetime is a lifetime window given a Size, which must not pass as the fixed
// window it resembles.
func sizedLifetime() Window {
	w := Lifetime()
	w.Size = time.Hour
	return w
}

// T198 (FR-006, FR-020a): a lifetime window is valid, has an identity of its own and
// one fixed start, the Unix epoch, with no end, whatever the time.
func TestLifetimeWindow(t *testing.T) {
	w := Lifetime()
	mustValid(t, w)

	id := w.Identity()
	if id == "" {
		t.Fatal("Identity() is empty")
	}
	colombo := mustZone(t, "Asia/Colombo")
	others := []Window{
		{Size: time.Nanosecond}, {Size: time.Minute}, {Size: time.Hour}, {Size: 168 * time.Hour},
		Calendar(Day, nil), Calendar(Week, nil), Calendar(Month, colombo), Calendar(Year, colombo),
	}
	for _, o := range others {
		if o.Identity() == id {
			t.Errorf("Lifetime().Identity() = %q, the same as %+v's", id, o)
		}
	}

	epoch := time.Unix(0, 0)
	for _, at := range []time.Time{
		time.Unix(0, 0),
		time.Date(1999, 12, 31, 23, 59, 59, 0, time.UTC),
		time.Date(2027, 1, 15, 3, 0, 0, 0, colombo),
		time.Now(),
	} {
		start, end := w.Bounds(at)
		if !start.Equal(epoch) || start.UnixNano() != 0 {
			t.Errorf("Bounds(%s) start = %s (%d ns), want the Unix epoch (0 ns)", at, start, start.UnixNano())
		}
		if !end.IsZero() {
			t.Errorf("Bounds(%s) end = %s, want the zero time: a lifetime window has no end", at, end)
		}
	}
}

// periodZeroWithSize is a calendar window with no valid period and a Size, which
// must not pass as the fixed window it resembles.
func periodZeroWithSize() Window {
	w := Calendar(Period(0), nil)
	w.Size = time.Hour
	return w
}

// Where a zone's clocks skip midnight, the day starts at the first instant that is
// on that date, not at the evening before, which time.Date returns for the missing
// midnight. America/Sao_Paulo went from 00:00 -03 to 01:00 -02 on 4 November 2018,
// so that day lasted 23 hours.
func TestCalendarDayWhereMidnightIsSkipped(t *testing.T) {
	sp := mustZone(t, "America/Sao_Paulo")
	w := Calendar(Day, sp)
	first := time.Date(2018, 11, 4, 1, 0, 0, 0, sp) // 01:00 -02, 03:00 UTC
	next := time.Date(2018, 11, 5, 0, 0, 0, 0, sp)
	checkBounds(t, w, time.Date(2018, 11, 4, 12, 0, 0, 0, sp), first, next)
	if got := next.Sub(first); got != 23*time.Hour {
		t.Errorf("4 November 2018 lasts %s, want 23h", got)
	}
	// 23:30 on 3 November belongs to 3 November.
	checkBounds(t, w, time.Date(2018, 11, 3, 23, 30, 0, 0, sp), time.Date(2018, 11, 3, 0, 0, 0, 0, sp), first)
	// The month and the week that start that day start at the same instant.
	checkBounds(t, Calendar(Month, sp), time.Date(2018, 11, 20, 0, 0, 0, 0, sp), time.Date(2018, 11, 1, 0, 0, 0, 0, sp), time.Date(2018, 12, 1, 0, 0, 0, 0, sp))
}

// Where a zone's clocks go back from 01:00 to midnight, midnight comes twice and the
// day starts at the first one; time.Date returns the second. Africa/Tunis did this on
// 24 September 1977, so that day lasted 25 hours.
func TestCalendarDayWhereMidnightComesTwice(t *testing.T) {
	tunis := mustZone(t, "Africa/Tunis")
	w := Calendar(Day, tunis)
	first := time.Date(1977, 9, 23, 22, 0, 0, 0, time.UTC) // 00:00 +02
	next := time.Date(1977, 9, 25, 0, 0, 0, 0, tunis)
	checkBounds(t, w, time.Date(1977, 9, 23, 22, 30, 0, 0, time.UTC), first, next) // 00:30 +02, the first 00:30
	checkBounds(t, w, time.Date(1977, 9, 24, 12, 0, 0, 0, tunis), first, next)
	if got := next.Sub(first); got != 25*time.Hour {
		t.Errorf("24 September 1977 lasts %s, want 25h", got)
	}
}

// Every day's window starts at the first instant on that date and ends where the next
// day's starts, in zones whose clocks skip or repeat midnight, skip a whole day
// (Pacific/Apia, 30 December 2011) or shift by fractions of an hour, from 1970 to
// 2037.
func TestCalendarDaysStartAtTheFirstInstantOfTheDate(t *testing.T) {
	for _, zone := range []string{
		"America/Sao_Paulo", "Africa/Tunis", "Antarctica/Casey", "America/Havana",
		"Asia/Beirut", "Africa/Monrovia", "Pacific/Apia", "Australia/Lord_Howe",
		"America/New_York", "Asia/Kathmandu", "Asia/Tehran", "America/Santiago",
	} {
		loc := mustZone(t, zone)
		w := Calendar(Day, loc)
		for day := time.Date(1970, 1, 1, 12, 0, 0, 0, loc); day.Year() < 2038; day = day.AddDate(0, 0, 1) {
			start, end := w.Bounds(day)
			if !start.Before(end) || day.Before(start) || !day.Before(end) {
				t.Fatalf("%s: noon %s lies outside its window [%s, %s)", zone, day.Format(time.DateOnly), start, end)
			}
			if before := start.Add(-time.Nanosecond); !dateBefore(before, start) {
				t.Fatalf("%s: the window for %s starts at %s, but %s is already that date", zone, day.Format(time.DateOnly), start, before)
			}
			if next, _ := w.Bounds(end); !next.Equal(end) {
				t.Fatalf("%s: the day after %s starts at %s, not where it ended (%s)", zone, day.Format(time.DateOnly), next, end)
			}
		}
	}
}

// dateBefore reports whether a's date in its zone is before b's date in its zone.
func dateBefore(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return time.Date(ay, am, ad, 0, 0, 0, 0, time.UTC).Before(time.Date(by, bm, bd, 0, 0, 0, 0, time.UTC))
}
