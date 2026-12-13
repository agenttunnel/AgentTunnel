package workflow

import (
	"strings"
	"testing"
	"time"
	// Embedded tzdata makes the DST cases hermetic on hosts with no zoneinfo.
	_ "time/tzdata"
)

func cronNext(t *testing.T, spec, after string) time.Time {
	t.Helper()
	c, err := ParseCron(spec)
	if err != nil {
		t.Fatalf("ParseCron(%q): %v", spec, err)
	}
	return c.Next(mustTime(t, after))
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	// Layout: 2006-01-02 15:04[:05 [MST]]
	for _, layout := range []string{"2006-01-02 15:04:05 MST", "2006-01-02 15:04:05", "2006-01-02 15:04 MST"} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts
		}
	}
	ts, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		t.Fatalf("time %q: %v", s, err)
	}
	return ts
}

func TestCronNext(t *testing.T) {
	cases := []struct {
		name   string
		spec   string
		after  string
		want   string
		zeroes bool
	}{
		{name: "every minute, strictly after to the next one", spec: "* * * * *", after: "2026-06-01 12:00", want: "2026-06-01 12:01"},
		{name: "seconds in the after time still round up", spec: "* * * * *", after: "2026-06-01 12:00:59", want: "2026-06-01 12:01"},
		{name: "a minute that already passed is not returned", spec: "30 * * * *", after: "2026-06-01 12:30", want: "2026-06-01 13:30"},
		{name: "minute steps", spec: "*/15 * * * *", after: "2026-06-01 12:07", want: "2026-06-01 12:15"},
		{name: "minute step from a match needs the next one", spec: "*/15 * * * *", after: "2026-06-01 12:00", want: "2026-06-01 12:15"},
		{name: "stepped range", spec: "1-30/7 * * * *", after: "2026-06-01 12:00", want: "2026-06-01 12:01"},
		{name: "stepped range skips to its next member", spec: "1-30/7 * * * *", after: "2026-06-01 12:01", want: "2026-06-01 12:08"},
		{name: "bare value with a step counts to the top", spec: "5/15 * * * *", after: "2026-06-01 12:00", want: "2026-06-01 12:05"},
		{name: "list of minutes", spec: "0,30 * * * *", after: "2026-06-01 12:05", want: "2026-06-01 12:30"},
		{name: "hour range wraps to the next day", spec: "0 9-17 * * *", after: "2026-06-01 18:00", want: "2026-06-02 09:00"},
		{name: "hour range inside the day", spec: "0 9-17 * * *", after: "2026-06-01 09:30", want: "2026-06-01 10:00"},
		{name: "monthly on the first", spec: "30 4 1 * *", after: "2026-06-15 10:00", want: "2026-07-01 04:30"},
		{name: "month steps", spec: "0 12 1 */2 *", after: "2026-06-01 12:00", want: "2026-07-01 12:00"},
		{name: "year rollover", spec: "59 23 31 12 *", after: "2026-06-01 00:00", want: "2026-12-31 23:59"},
		{name: "day of week by number", spec: "0 9 * * 2", after: "2026-06-01 10:00", want: "2026-06-02 09:00"},
		{name: "7 also means Sunday", spec: "0 9 * * 7", after: "2026-06-01 10:00", want: "2026-06-07 09:00"},
		{name: "leap day is reachable", spec: "0 0 29 2 *", after: "2025-01-01 00:00", want: "2028-02-29 00:00"},
		{name: "day of month alone restricts", spec: "0 0 13 * *", after: "2026-06-10 00:00", want: "2026-06-13 00:00"},
		{name: "day of week alone restricts", spec: "0 0 * * 5", after: "2026-06-11 00:00", want: "2026-06-12 00:00"},
		// The classic both-restricted rule: the 13th and every Friday, not
		// only their intersection.
		{name: "restricted dom and dow match either", spec: "0 0 13 * 5", after: "2026-06-11 00:00", want: "2026-06-12 00:00"},
		{name: "restricted dom and dow also match the dom", spec: "0 0 13 * 5", after: "2026-06-12 00:00", want: "2026-06-13 00:00"},
		{name: "impossible date never fires", spec: "0 0 31 2 *", after: "2026-01-01 00:00", zeroes: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cronNext(t, tc.spec, tc.after)
			if tc.zeroes {
				if !got.IsZero() {
					t.Fatalf("%s after %s = %s, want never", tc.spec, tc.after, got)
				}
				return
			}
			want := mustTime(t, tc.want)
			if want.Location() != got.Location() || !want.Equal(got) {
				t.Fatalf("%s after %s = %s (%s), want %s", tc.spec, tc.after, got, got.Location(), want)
			}
		})
	}
}

// DST in New York, 2026: spring forward on March 8 (02:00->03:00), fall back
// on November 1 (02:00->01:00). A wall time the spring gap removed never
// fires, and a repeated fall-back hour fires once.
func TestCronNextHandlesDST(t *testing.T) {
	nyc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load America/New_York: %v", err)
	}
	spring, err := ParseCron("30 2 * * *")
	if err != nil {
		t.Fatal(err)
	}
	got := spring.Next(time.Date(2026, 3, 8, 1, 0, 0, 0, nyc))
	if want := time.Date(2026, 3, 9, 2, 30, 0, 0, nyc); !got.Equal(want) {
		t.Fatalf("2:30 skipped by spring forward = %s, want the next day's %s", got, want)
	}

	fall, err := ParseCron("30 1 * * *")
	if err != nil {
		t.Fatal(err)
	}
	first := fall.Next(time.Date(2026, 11, 1, 0, 45, 0, 0, nyc))
	if wall := first.Format("2006-01-02 15:04"); wall != "2026-11-01 01:30" {
		t.Fatalf("first fall-back fire = %s, want wall time 2026-11-01 01:30", first)
	}
	second := fall.Next(first)
	if want := time.Date(2026, 11, 2, 1, 30, 0, 0, nyc); !second.Equal(want) {
		t.Fatalf("fire after the repeated hour = %s, want %s: a repeated wall time must fire once, not twice", second, want)
	}
}

func TestParseCron(t *testing.T) {
	if _, err := ParseCron("0 0 * * * 7"); err == nil || !strings.Contains(err.Error(), "five fields") {
		t.Fatalf("six fields err = %v", err)
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *", "* * * 0 *", "* * * 13 *", "* * * * 8", "*/0 * * * *", "a * * * *", "5-1 * * * *", "1,,2 * * * *"} {
		if _, err := ParseCron(bad); err == nil {
			t.Fatalf("ParseCron(%q) accepted an invalid expression", bad)
		}
	}
	// Both Sunday spellings parse to the same days.
	zero := mustTime(t, "2026-06-01 00:00")
	seven, err := ParseCron("0 9 * * 7")
	if err != nil {
		t.Fatal(err)
	}
	sunday, err := ParseCron("0 9 * * 0")
	if err != nil {
		t.Fatal(err)
	}
	if !seven.Next(zero).Equal(sunday.Next(zero)) {
		t.Fatalf("7 = %s, 0 = %s, want the same Sundays", seven.Next(zero), sunday.Next(zero))
	}
	// Next keeps the after time's location: an after in UTC answers in UTC.
	if got := cronNext(t, "0 12 * * *", "2026-06-01 00:00"); got.Location() != time.UTC || got.Format("2006-01-02 15:04") != "2026-06-01 12:00" {
		t.Fatalf("Next from a UTC after = %s (%s), want 2026-06-01 12:00 UTC", got, got.Location())
	}
}
