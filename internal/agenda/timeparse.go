package agenda

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	reClock    = regexp.MustCompile(`^(\d{1,2}):(\d{2})(?::(\d{2}))?\s*([AaPp]\.?[Mm]\.?)?$`)
	reDate     = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})$`)
	reDateTime = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})[T ](.+)$`)
)

// TimeFormatHelp documents the accepted input formats (shown in errors and the CSV template).
const TimeFormatHelp = `24-hour "HH:MM" (e.g. 08:30 or 14:05), "h:mm AM/PM", "YYYY-MM-DD HH:MM", or ISO 8601 with offset`

// ParseDate parses YYYY-MM-DD.
func ParseDate(s string) (y, m, d int, err error) {
	g := reDate.FindStringSubmatch(strings.TrimSpace(s))
	if g == nil {
		return 0, 0, 0, fmt.Errorf("date %q is not in YYYY-MM-DD form", s)
	}
	y, _ = strconv.Atoi(g[1])
	m, _ = strconv.Atoi(g[2])
	d, _ = strconv.Atoi(g[3])
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d {
		return 0, 0, 0, fmt.Errorf("date %q does not exist", s)
	}
	return y, m, d, nil
}

func parseClock(s string) (h, mi, sec int, err error) {
	g := reClock.FindStringSubmatch(strings.TrimSpace(s))
	if g == nil {
		return 0, 0, 0, fmt.Errorf("time %q is not recognised; use %s", s, TimeFormatHelp)
	}
	h, _ = strconv.Atoi(g[1])
	mi, _ = strconv.Atoi(g[2])
	if g[3] != "" {
		sec, _ = strconv.Atoi(g[3])
	}
	if mer := strings.ToLower(strings.ReplaceAll(g[4], ".", "")); mer != "" {
		if h < 1 || h > 12 {
			return 0, 0, 0, fmt.Errorf("time %q: hour must be 1–12 with AM/PM", s)
		}
		if mer == "am" && h == 12 {
			h = 0
		} else if mer == "pm" && h != 12 {
			h += 12
		}
	}
	if h > 23 || mi > 59 || sec > 59 {
		return 0, 0, 0, fmt.Errorf("time %q is out of range", s)
	}
	return h, mi, sec, nil
}

// LocalTime builds an instant from wall-clock fields in loc, rejecting times
// that do not exist (spring-forward gap) or occur twice (fall-back overlap).
func LocalTime(y, mo, d, h, mi, sec int, loc *time.Location) (time.Time, error) {
	t := time.Date(y, time.Month(mo), d, h, mi, sec, 0, loc)
	same := func(u time.Time) bool {
		u = u.In(loc)
		return u.Year() == y && int(u.Month()) == mo && u.Day() == d && u.Hour() == h && u.Minute() == mi && u.Second() == sec
	}
	if !same(t) {
		return time.Time{}, fmt.Errorf("%04d-%02d-%02d %02d:%02d does not exist in %s (daylight-saving change)", y, mo, d, h, mi, loc)
	}
	for _, shift := range []time.Duration{-time.Hour, time.Hour, -30 * time.Minute, 30 * time.Minute} {
		if same(t.Add(shift)) {
			return time.Time{}, fmt.Errorf("%04d-%02d-%02d %02d:%02d occurs twice in %s (daylight-saving change); give an explicit UTC offset", y, mo, d, h, mi, loc)
		}
	}
	return t, nil
}

// ParseLocalTime parses user input in the agenda time zone. dateHint
// (YYYY-MM-DD) supplies the date when s is only a time of day. A value with an
// explicit UTC offset must agree with loc at that instant, so a CSV written for
// another zone is caught instead of silently shifted.
func ParseLocalTime(s, dateHint string, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("time is empty")
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		_, want := t.In(loc).Zone()
		_, got := t.Zone()
		if want != got {
			return time.Time{}, fmt.Errorf("time %q has UTC offset %s but %s is %s at that moment", s, offsetString(got), loc, offsetString(want))
		}
		return t, nil
	}
	date, clock := dateHint, s
	if g := reDateTime.FindStringSubmatch(s); g != nil {
		date, clock = g[1], g[2]
	}
	if strings.TrimSpace(date) == "" {
		return time.Time{}, fmt.Errorf("time %q has no date; add a date column or choose the agenda date", s)
	}
	y, mo, d, err := ParseDate(date)
	if err != nil {
		return time.Time{}, err
	}
	h, mi, sec, err := parseClock(clock)
	if err != nil {
		return time.Time{}, err
	}
	return LocalTime(y, mo, d, h, mi, sec, loc)
}

func offsetString(sec int) string {
	sign := '+'
	if sec < 0 {
		sign = '-'
		sec = -sec
	}
	return fmt.Sprintf("%c%02d:%02d", sign, sec/3600, (sec%3600)/60)
}
