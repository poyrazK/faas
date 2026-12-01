// Package cronexpr owns Gregale's canonical cron grammar. It is deliberately
// independent of schedd so control-plane admission can validate customer
// intent without importing scheduler-owned code.
package cronexpr

import (
	"errors"
	"fmt"
	"math/bits"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

var ErrInvalidSchedule = errors.New("sched: invalid cron schedule")

const DefaultTimezone = "UTC"

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

func NormalizeTimezone(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultTimezone, nil
	}
	location, err := time.LoadLocation(raw)
	if err != nil {
		return "", fmt.Errorf("sched: invalid timezone %q: %w", raw, err)
	}
	return location.String(), nil
}

// NormalizeCustomerTimezone is NormalizeTimezone for a timezone a customer
// supplies. It refuses "Local", which names no place: it is whatever timezone
// the host evaluating the schedule runs in. Parse still accepts it, so a row
// stored before this check keeps firing.
func NormalizeCustomerTimezone(raw string) (string, error) {
	if strings.EqualFold(strings.TrimSpace(raw), "Local") {
		return "", fmt.Errorf("sched: invalid timezone %q: name an IANA location such as Europe/Istanbul", raw)
	}
	return NormalizeTimezone(raw)
}

// Parse validates a five-field expression and timezone and returns robfig's
// immutable schedule for scheduler callers that need to calculate fire times.
func Parse(raw, timezone string) (cron.Schedule, error) {
	if raw == "" {
		return nil, fmt.Errorf("%w: empty", ErrInvalidSchedule)
	}
	normalized, err := NormalizeTimezone(timezone)
	if err != nil {
		return nil, errors.Join(ErrInvalidSchedule, err)
	}
	parsed, err := parser.Parse("CRON_TZ=" + normalized + " " + raw)
	if err != nil {
		return nil, errors.Join(ErrInvalidSchedule, err)
	}
	// A day that never exists ("0 0 30 2 *", "0 0 31 4 *") parses, but
	// robfig's Next then returns the zero time. Every caller compares that
	// against the clock as a real instant: the cron dispatcher fired such a
	// schedule on every tick, and a scaling schedule's warm-floor window
	// stayed open forever. Next's five-year horizon covers every calendar
	// date that does occur (29 February included), so zero means never.
	if parsed.Next(time.Now()).IsZero() {
		return nil, fmt.Errorf("%w: %q never fires", ErrInvalidSchedule, raw)
	}
	spec, ok := parsed.(*cron.SpecSchedule)
	if !ok {
		return parsed, nil
	}
	return newDSTSchedule(spec, fixedWallTime(raw)), nil
}

// NominalOccurrence reports whether at is a wall-clock match of the cron
// expression before Gregale's daylight-saving adjustments are applied.
func NominalOccurrence(raw, timezone string, at time.Time) (bool, error) {
	normalized, err := NormalizeTimezone(timezone)
	if err != nil {
		return false, errors.Join(ErrInvalidSchedule, err)
	}
	schedule, err := parser.Parse("CRON_TZ=" + normalized + " " + raw)
	if err != nil {
		return false, errors.Join(ErrInvalidSchedule, err)
	}
	spec, ok := schedule.(*cron.SpecSchedule)
	if !ok {
		return schedule.Next(at.UTC().Add(-time.Minute)).Equal(at.UTC()), nil
	}
	return matchesWallTime(spec, at.In(dstSchedule{spec: spec}.location(at))), nil
}

// fixedWallTime reports whether the expression names specific wall-clock
// times: neither its minute nor its hour field uses '*' (or '?'). That is
// Vixie cron's test for which jobs get daylight-saving adjustment; interval
// jobs ("*/5 * * * *", "0 * * * *") simply follow the clock.
func fixedWallTime(raw string) bool {
	fields := strings.Fields(raw)
	if len(fields) != 5 {
		return false
	}
	return !strings.ContainsAny(fields[0], "*?") && !strings.ContainsAny(fields[1], "*?")
}

// DSTPolicy describes whether the expression follows Gregale's fixed
// wall-time adjustment or cron interval behavior across timezone changes.
func DSTPolicy(raw string) (string, string, string) {
	if fixedWallTime(raw) {
		return "fixed_wall_time", "shift_to_first_valid_minute", "run_once_at_first_occurrence"
	}
	return "interval", "follow_cron_interval", "repeat_as_clock_falls_back"
}

// dstSchedule computes fire times in wall-clock space and applies DSTPolicy.
//
// robfig matches the wall-clock fields by stepping absolute time and assumes
// offsets change by whole hours. Two things followed. A daily "30 2 * * *"
// in a whole-hour DST zone never ran on the spring-forward day (02:30 does
// not exist) and ran twice on the fall-back day. And in Australia/Lord_Howe,
// whose DST moves 30 minutes, robfig skipped whole days around each change
// and invented fires such as 02:45 for "45 1 * * *".
//
// Within one stretch of constant UTC offset, wall time and absolute time
// differ by that offset, so the next wall-clock match is robfig's answer in
// UTC. At each offset change the search restarts from the new wall time.
//
// Fixed wall-time schedules follow Vixie cron:
//   - A wall time skipped by a spring-forward gap runs at the first instant
//     after the gap.
//   - The second pass through a repeated fall-back period does not re-run a
//     wall time that already fired.
//
// Interval schedules follow the clock: a skipped wall time does not run and a
// repeated one runs on both passes.
type dstSchedule struct {
	spec  *cron.SpecSchedule
	wall  *cron.SpecSchedule
	fixed bool
}

func newDSTSchedule(spec *cron.SpecSchedule, fixed bool) dstSchedule {
	wall := *spec
	wall.Location = time.UTC
	return dstSchedule{spec: spec, wall: &wall, fixed: fixed}
}

// dstScheduleMaxSteps bounds the offset changes and repeated wall times one
// Next may cross. Five years of transitions and a fully repeated fall-back
// period per year stay far below it.
const dstScheduleMaxSteps = 10000

func (s dstSchedule) Next(t time.Time) time.Time {
	loc := s.location(t)
	limit := t.AddDate(5, 0, 0) // robfig's search horizon
	x := t
	_, off := x.In(loc).Zone()
	from := wallClock(x, off)
	for range dstScheduleMaxSteps {
		if !x.Before(limit) {
			break
		}
		match := s.wall.Next(from)
		if match.IsZero() {
			return match
		}
		at := match.Add(-time.Duration(off) * time.Second)
		change, changed := firstOffsetChange(x, at, loc, off)
		if !changed {
			if s.fixed && s.repeatsEarlierWallTime(at) {
				x, from = at, match
				continue
			}
			return at.In(t.Location())
		}
		_, next := change.In(loc).Zone()
		if s.fixed && next > off && change.After(t) && s.matchesSkippedWallTime(change, off, next, loc) {
			return change.In(t.Location())
		}
		// Resume at the change, one second before its new wall time, so a
		// match at the first wall minute after the change is found.
		x, off = change, next
		from = wallClock(change, off).Add(-time.Second)
	}
	return time.Time{}
}

// wallClock returns x's wall-clock reading under offset off as a UTC time.
func wallClock(x time.Time, off int) time.Time {
	return x.Add(time.Duration(off) * time.Second).UTC()
}

// firstOffsetChange returns the first instant in (from, to] whose offset in
// loc differs from off. Offsets change at most a few times a year; walk day
// boundaries and bisect a change.
func firstOffsetChange(from, to time.Time, loc *time.Location, off int) (time.Time, bool) {
	for lo := from; lo.Before(to); {
		hi := lo.Add(24 * time.Hour)
		if hi.After(to) {
			hi = to
		}
		if _, o := hi.In(loc).Zone(); o != off {
			for hi.Sub(lo) > time.Second {
				mid := lo.Add(hi.Sub(lo) / 2)
				if _, o := mid.In(loc).Zone(); o == off {
					lo = mid
				} else {
					hi = mid
				}
			}
			return hi.Truncate(time.Second), true
		}
		lo = hi
	}
	return time.Time{}, false
}

func (s dstSchedule) location(t time.Time) *time.Location {
	if s.spec.Location == nil || s.spec.Location == time.Local {
		return t.Location()
	}
	return s.spec.Location
}

// repeatsEarlierWallTime reports whether n is the second occurrence of its
// wall-clock minute: the clock was set back and the same local time already
// happened under the earlier, larger UTC offset.
func (s dstSchedule) repeatsEarlierWallTime(n time.Time) bool {
	loc := s.location(n)
	_, offNow := n.In(loc).Zone()
	_, offBefore := n.Add(-3 * time.Hour).In(loc).Zone()
	if offBefore <= offNow {
		return false
	}
	earlier := n.Add(-time.Duration(offBefore-offNow) * time.Second)
	return sameWallMinute(earlier.In(loc), n.In(loc))
}

// matchesSkippedWallTime reports whether any wall-clock minute swallowed by
// the gap starting at gap (offset offA before, offB after) matches the spec.
func (s dstSchedule) matchesSkippedWallTime(gap time.Time, offA, offB int, loc *time.Location) bool {
	// The skipped wall times are [gap as read under offA, gap as read under offB).
	start := gap.In(time.FixedZone("", offA)).Truncate(time.Minute)
	for m := 0; m < (offB-offA)/60; m++ {
		if matchesWallTime(s.spec, start.Add(time.Duration(m)*time.Minute)) {
			return true
		}
	}
	return false
}

// matchesWallTime reports whether the wall-clock reading w matches every
// field of the spec, to the second.
func matchesWallTime(s *cron.SpecSchedule, w time.Time) bool {
	return w.Nanosecond() == 0 && s.Second&(1<<uint(w.Second())) != 0 &&
		s.Minute&(1<<uint(w.Minute())) != 0 && s.Hour&(1<<uint(w.Hour())) != 0 &&
		s.Month&(1<<uint(w.Month())) != 0 && dayMatches(s, w)
}

// dayMatches mirrors robfig's day-of-month / day-of-week rule: when either
// field is '*' both must match, otherwise either may.
func dayMatches(s *cron.SpecSchedule, t time.Time) bool {
	const starBit = 1 << 63
	domMatch := 1<<uint(t.Day())&s.Dom > 0
	dowMatch := 1<<uint(t.Weekday())&s.Dow > 0
	if s.Dom&starBit > 0 || s.Dow&starBit > 0 {
		return domMatch && dowMatch
	}
	return domMatch || dowMatch
}

func sameWallMinute(a, b time.Time) bool {
	return a.Year() == b.Year() && a.Month() == b.Month() && a.Day() == b.Day() &&
		a.Hour() == b.Hour() && a.Minute() == b.Minute()
}

// RunsPerHour returns the most times raw can fire within one wall-clock hour:
// the number of minutes its minute field selects. A plan's
// CronMaxRunsPerHour (pkg/api/limits.go) compares against it; 1 means the
// schedule runs at most hourly.
func RunsPerHour(raw string) (int, error) {
	parsed, err := parser.Parse(raw)
	if err != nil {
		return 0, errors.Join(ErrInvalidSchedule, err)
	}
	spec, ok := parsed.(*cron.SpecSchedule)
	if !ok {
		return 0, fmt.Errorf("%w: %q is not a five-field schedule", ErrInvalidSchedule, raw)
	}
	const minutes = uint64(1)<<60 - 1 // bits 0..59; bit 63 marks a '*' field
	return bits.OnesCount64(spec.Minute & minutes), nil
}

func Validate(raw string) error {
	_, err := Parse(raw, DefaultTimezone)
	return err
}
