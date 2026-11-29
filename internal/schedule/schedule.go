// Package schedule computes the schedule of recurring tasks: validation,
// the next run and the displayed text. Pure functions, no database.
package schedule

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	KindEveryHours = "every_hours"
	KindDaily      = "daily"
	KindWeekly     = "weekly"
)

// Spec is the schedule of a recurring task.
// Weekdays is a mask: bit 1<<time.Weekday (Sunday = bit 0).
type Spec struct {
	Kind       string `json:"kind"`
	EveryHours int    `json:"everyHours"`
	At         string `json:"at"` // "HH:MM", 24h, local time
	Weekdays   int    `json:"weekdays"`
}

const (
	maskWeekdays = 0b0111110 // Monday-Friday
	maskWeekends = 0b1000001 // Saturday + Sunday
	maskAll      = 0b1111111
)

func (s Spec) Validate() error {
	switch s.Kind {
	case KindEveryHours:
		if s.EveryHours < 1 || s.EveryHours > 24 {
			return errors.New("repeat every 1 to 24 hours")
		}
		return nil
	case KindDaily, KindWeekly:
		if _, _, ok := parseAt(s.At); !ok {
			return errors.New("time must be HH:MM")
		}
		if s.Kind == KindWeekly && (s.Weekdays < 1 || s.Weekdays > maskAll) {
			return errors.New("choose at least one day")
		}
		return nil
	}
	return fmt.Errorf("unknown schedule %q", s.Kind)
}

// parseAt reads "HH:MM" strictly (two digits each).
func parseAt(at string) (h, m int, ok bool) {
	if len(at) != 5 {
		return 0, 0, false
	}
	v, err := time.Parse("15:04", at)
	if err != nil {
		return 0, 0, false
	}
	return v.Hour(), v.Minute(), true
}

// Next returns the first moment strictly after `after`, in the time zone of `after`
// (callers pass local time). The Spec must be valid.
func (s Spec) Next(after time.Time) time.Time {
	loc := after.Location()
	if s.Kind == KindEveryHours {
		n := after.Add(time.Duration(s.EveryHours) * time.Hour)
		r := time.Date(n.Year(), n.Month(), n.Day(), n.Hour(), 0, 0, 0, loc) // aligned to the fixed hour
		// at the change to winter time the hour repeats: we stay strictly after `after`
		for !r.After(after) {
			r = r.Add(time.Hour)
		}
		return r
	}
	h, m, _ := parseAt(s.At)
	y, mo, d := after.Date()
	// at most 8 days: today + a whole week
	for i := 0; i < 8; i++ {
		// time.Date normalizes a nonexistent hour (the change to summer time)
		c := time.Date(y, mo, d+i, h, m, 0, 0, loc)
		if c.After(after) && (s.Kind == KindDaily || s.Weekdays&(1<<c.Weekday()) != 0) {
			return c
		}
	}
	return after.Add(24 * time.Hour) // we do not get here with a valid Spec
}

func (s Spec) String() string {
	switch s.Kind {
	case KindEveryHours:
		if s.EveryHours == 1 {
			return "Every hour"
		}
		return fmt.Sprintf("Every %d hours", s.EveryHours)
	case KindDaily:
		return "Daily at " + s.At
	case KindWeekly:
		return days(s.Weekdays) + " at " + s.At
	}
	return s.Kind
}

// days: "Weekdays", "Weekends", "Every day" or the days in the order Mon..Sun.
func days(mask int) string {
	switch mask {
	case maskAll:
		return "Every day"
	case maskWeekdays:
		return "Weekdays"
	case maskWeekends:
		return "Weekends"
	}
	var names []string
	for _, d := range []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday} {
		if mask&(1<<d) != 0 {
			names = append(names, d.String()[:3])
		}
	}
	return strings.Join(names, ", ")
}
