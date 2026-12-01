package schedules

import (
	"fmt"
	"strconv"
	"strings"
)

// weekdayPlural names day-of-week d (0-7, both 0 and 7 are Sunday).
func weekdayPlural(d int) string {
	return [...]string{"Sundays", "Mondays", "Tuesdays", "Wednesdays", "Thursdays", "Fridays", "Saturdays", "Sundays"}[d]
}

// humanCron turns a five-field cron expression into short English; anything it
// does not recognise comes back unchanged so the user still sees the real value.
func humanCron(expr, tz string) string {
	f := strings.Fields(expr)
	if len(f) != 5 || f[3] != "*" {
		return expr
	}
	mins, hour, dom, dow := f[0], f[1], f[2], f[4]
	zone := ""
	if tz != "" {
		zone = " " + tz[strings.LastIndex(tz, "/")+1:]
	}
	var out string
	var ok bool
	if dom == "*" && dow == "*" {
		out, ok = everyDay(mins, hour, zone)
	} else {
		out, ok = onDays(mins, hour, dom, dow, zone)
	}
	if !ok {
		return expr
	}
	return out
}

// everyDay describes schedules that run every day: minute and hour steps,
// hourly and one fixed time of day.
func everyDay(mins, hour, zone string) (string, bool) {
	switch {
	case mins == "*" && hour == "*":
		return "every minute", true
	case hour == "*":
		return minuteRule(mins)
	}
	if n, ok := stepOf(hour, 24); ok {
		return hourStep(mins, n)
	}
	if at, ok := clock(mins, hour); ok {
		return "daily " + at + zone, true
	}
	return "", false
}

// minuteRule describes the minute field of an every-hour schedule.
func minuteRule(mins string) (string, bool) {
	if n, ok := stepOf(mins, 60); ok {
		if n == 1 {
			return "every minute", true
		}
		return fmt.Sprintf("every %d minutes", n), true
	}
	if m, ok := number(mins, 59); ok {
		return hourly(m), true
	}
	return "", false
}

// hourStep describes "every n hours at minute mins".
func hourStep(mins string, n int) (string, bool) {
	m, ok := number(mins, 59)
	switch {
	case !ok:
		return "", false
	case n == 1:
		return hourly(m), true
	case m == 0:
		return fmt.Sprintf("every %dh", n), true
	}
	return fmt.Sprintf("every %dh at :%02d", n, m), true
}

func hourly(m int) string {
	if m == 0 {
		return "hourly"
	}
	return fmt.Sprintf("hourly at :%02d", m)
}

// onDays describes schedules pinned to weekdays or a day of the month.
func onDays(mins, hour, dom, dow, zone string) (string, bool) {
	at, ok := clock(mins, hour)
	if !ok {
		return "", false
	}
	switch {
	case dom == "*" && dow == "1-5":
		return "weekdays " + at + zone, true
	case dom == "*":
		if d, ok := number(dow, 7); ok {
			return weekdayPlural(d) + " " + at + zone, true
		}
	case dow == "*":
		if d, ok := number(dom, 31); ok && d >= 1 {
			return fmt.Sprintf("monthly on day %d %s%s", d, at, zone), true
		}
	}
	return "", false
}

// stepOf parses "*/n" where n divides period evenly; other steps do not repeat
// at a fixed rhythm across the period boundary, so they are left raw.
func stepOf(field string, period int) (int, bool) {
	rest, ok := strings.CutPrefix(field, "*/")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil && n > 0 && period%n == 0
}

// number parses a plain integer field no larger than limit.
func number(field string, limit int) (int, bool) {
	n, err := strconv.Atoi(field)
	return n, err == nil && n >= 0 && n <= limit
}

// clock formats fixed minute and hour fields as HH:MM.
func clock(mins, hour string) (string, bool) {
	m, okm := number(mins, 59)
	h, okh := number(hour, 23)
	if !okm || !okh {
		return "", false
	}
	return fmt.Sprintf("%02d:%02d", h, m), true
}
