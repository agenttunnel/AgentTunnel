package workflow

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron is a parsed standard five-field cron expression: minute, hour,
// day-of-month, month, day-of-week. Fields allow *, numbers, a-b ranges,
// comma lists, and steps (*/n and a-b/n). Day-of-week runs 0-7 with both 0
// and 7 meaning Sunday.
//
// The classic day rule applies: when both day-of-month and day-of-week are
// restricted, a day matches when either does; when one of them is *, only the
// other is consulted.
type Cron struct {
	minute uint64
	hour   uint64
	dom    uint64
	month  uint64
	dow    uint64

	domStar bool
	dowStar bool
}

// cronWindow bounds one field's values, and says which bit a value maps to.
// Every field maps value v to bit v, so the masks read directly.
type cronWindow struct {
	lo, hi int
}

var (
	cronMinute = cronWindow{0, 59}
	cronHour   = cronWindow{0, 23}
	cronDOM    = cronWindow{1, 31}
	cronMonth  = cronWindow{1, 12}
	cronDOW    = cronWindow{0, 7} // 7 is normalized onto 0 (Sunday)
)

// ParseCron parses a five-field cron expression.
func ParseCron(spec string) (Cron, error) {
	fields := strings.Fields(spec)
	if len(fields) != 5 {
		return Cron{}, fmt.Errorf("cron %q needs five fields: minute hour day-of-month month day-of-week", spec)
	}
	var c Cron
	var err error
	if c.minute, err = parseCronField(fields[0], cronMinute); err != nil {
		return Cron{}, err
	}
	if c.hour, err = parseCronField(fields[1], cronHour); err != nil {
		return Cron{}, err
	}
	if c.dom, c.domStar, err = parseCronDayField(fields[2], cronDOM); err != nil {
		return Cron{}, err
	}
	if c.month, err = parseCronField(fields[3], cronMonth); err != nil {
		return Cron{}, err
	}
	dow, dowStar, err := parseCronDayField(fields[4], cronDOW)
	if err != nil {
		return Cron{}, err
	}
	// 7 and 0 both mean Sunday; fold the higher bit onto the lower one.
	if dow&(1<<7) != 0 {
		dow |= 1 << 0
	}
	c.dow, c.dowStar = dow&^(1<<7), dowStar
	return c, nil
}

// parseCronField parses one numeric field into a bitmask of which values it
// matches. A value v maps to bit v.
func parseCronField(field string, w cronWindow) (uint64, error) {
	mask, _, err := parseCronDayField(field, w)
	return mask, err
}

// parseCronDayField parses a field and reports whether it started with *,
// which day-of-month and day-of-week need to tell an unrestricted field from a
// restricted one.
func parseCronDayField(field string, w cronWindow) (mask uint64, star bool, err error) {
	if field == "" {
		return 0, false, fmt.Errorf("cron field is empty")
	}
	for _, part := range strings.Split(field, ",") {
		step := 0
		if i := strings.Index(part, "/"); i >= 0 {
			step, err = strconv.Atoi(part[i+1:])
			if err != nil || step <= 0 {
				return 0, false, fmt.Errorf("cron step %q in %q is not a positive number", part[i+1:], field)
			}
			part = part[:i]
		}
		var lo, hi int
		switch {
		case part == "*":
			lo, hi = w.lo, w.hi
			star = true
		case strings.Contains(part, "-"):
			bounds := strings.SplitN(part, "-", 2)
			lo, err = strconv.Atoi(bounds[0])
			if err == nil {
				hi, err = strconv.Atoi(bounds[1])
			}
			if err != nil {
				return 0, false, fmt.Errorf("cron range %q in %q is not two numbers", part, field)
			}
		default:
			lo, err = strconv.Atoi(part)
			if err != nil {
				return 0, false, fmt.Errorf("cron value %q in %q is not a number", part, field)
			}
			// A bare value is just itself; with a step it counts to the
			// field's top, the way vixie cron reads "5/15".
			hi = lo
			if step > 0 {
				hi = w.hi
			}
		}
		if lo < w.lo || hi > w.hi || lo > hi {
			return 0, false, fmt.Errorf("cron range %d-%d does not fit the field %d-%d", lo, hi, w.lo, w.hi)
		}
		if step == 0 {
			step = 1
		}
		for v := lo; v <= hi; v += step {
			// Day-of-week 7 is folded onto 0 (Sunday) after parsing, so both
			// spellings are accepted there; every other field tops out below 7.
			mask |= 1 << v
		}
	}
	if mask == 0 {
		return 0, false, fmt.Errorf("cron field %q matches nothing", field)
	}
	return mask, star, nil
}

// cronHorizon bounds the search for the next fire: an expression that cannot
// match within five years is read as never firing.
const cronHorizon = 5

// Next returns the first minute strictly after `after` that the expression
// matches, in after's location. The zero time means no match within five
// years.
//
// The search walks wall-clock fields, so a time a DST transition skipped never
// fires, and a repeated wall hour (fall-back) fires once: each wall minute is
// visited once, and time.Date decides which of two instants a repeated minute
// names.
func (c Cron) Next(after time.Time) time.Time {
	loc := after.Location()
	w := after.In(loc)
	endYear := w.Year() + cronHorizon
	y, mo, d := w.Year(), int(w.Month()), w.Day()
	h, mi := w.Hour(), w.Minute()
	// Start at the whole minute after `after`.
	mi++
	for y <= endYear {
		switch {
		case !cronHas(c.month, mo):
			if mo == 12 {
				mo, y = 1, y+1
			} else {
				mo++
			}
			d, h, mi = 1, 0, 0
		case !c.dayMatches(y, mo, d):
			d++
			h, mi = 0, 0
			if d > cronDaysIn(y, mo) {
				d = 1
				if mo == 12 {
					mo, y = 1, y+1
				} else {
					mo++
				}
			}
		default:
			// The first hour at or after h that matches, then the first
			// minute at or after mi within it.
			hour := cronFirst(c.hour, h, cronHour.hi)
			if hour < 0 {
				d++
				h, mi = 0, 0
				continue
			}
			from := 0
			if hour == h {
				from = mi
			}
			minute := cronFirst(c.minute, from, cronMinute.hi)
			if minute < 0 {
				h, mi = hour+1, 0
				continue
			}
			t := time.Date(y, time.Month(mo), d, hour, minute, 0, 0, loc)
			if t.Hour() == hour && t.Minute() == minute {
				// A wall time DST removed normalizes to another; the retry
				// below advances past it rather than matching the wrong one.
				return t
			}
			// Skipped by a DST spring forward: try the next minute.
			h, mi = hour, minute+1
		}
	}
	return time.Time{}
}

// dayMatches reports whether the calendar day fits the day-of-month and
// day-of-week fields, with cron's either-matches rule when both are restricted.
func (c Cron) dayMatches(y, mo, d int) bool {
	domOK := cronHas(c.dom, d)
	// Noon UTC pins a weekday without a DST edge moving the date.
	wd := int(time.Date(y, time.Month(mo), d, 12, 0, 0, 0, time.UTC).Weekday())
	dowOK := cronHas(c.dow, wd)
	switch {
	case c.domStar && c.dowStar:
		return true
	case c.domStar:
		return dowOK
	case c.dowStar:
		return domOK
	default:
		return domOK || dowOK
	}
}

func cronHas(mask uint64, v int) bool {
	v %= 64
	return mask&(1<<uint(v)) != 0
}

// cronFirst returns the smallest value at or after from whose bit is set, or
// -1 when none is.
func cronFirst(mask uint64, from, hi int) int {
	for v := from; v <= hi; v++ {
		if mask&(1<<uint(v)) != 0 {
			return v
		}
	}
	return -1
}

func cronDaysIn(y, mo int) int {
	// Day zero of the next month is the last day of this one.
	if mo == 12 {
		return time.Date(y+1, 1, 0, 0, 0, 0, 0, time.UTC).Day()
	}
	return time.Date(y, time.Month(mo+1), 0, 0, 0, 0, 0, time.UTC).Day()
}
