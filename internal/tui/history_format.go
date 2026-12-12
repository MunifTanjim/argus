package tui

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var homePrefix = regexp.MustCompile(`^/(Users|home)/[^/]+`)

// shortenPath is cwd with the home folder as "~" and the middle cut when more
// than three segments remain: "~/Dev/…/argus".
func shortenPath(cwd string) string {
	tilde := homePrefix.ReplaceAllLiteralString(cwd, "~")
	lead := ""
	if strings.HasPrefix(tilde, "~") {
		lead = "~"
	}
	segs := strings.FieldsFunc(tilde[len(lead):], func(r rune) bool { return r == '/' })
	if len(segs) <= 3 {
		return tilde
	}
	return lead + "/" + segs[0] + "/…/" + segs[len(segs)-1]
}

// dayLabel is the day header for day: "Today", "Yesterday", the weekday within
// the last week, then "Nov 3", with the year when it is not now's. Days are
// local calendar days.
func dayLabel(day, now time.Time) string {
	day, now = day.Local(), now.Local()
	d := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	// Rounded so a DST shift does not change the count.
	back := int(math.Round(today.Sub(d).Hours() / 24))
	switch {
	case back == 0:
		return "Today"
	case back == 1:
		return "Yesterday"
	case back > 1 && back < 7:
		return d.Weekday().String()
	case d.Year() == now.Year():
		return d.Format("Jan 2")
	default:
		return d.Format("Jan 2, 2006")
	}
}

// hhmm is t's local time as "15:04".
func hhmm(t time.Time) string { return t.Local().Format("15:04") }

// compactDuration is ms as "45s", "34m", "1h" or "1h 12m"; "" when ms is not
// positive.
func compactDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	s := ms / 1000
	switch {
	case s < 60:
		return strconv.FormatInt(s, 10) + "s"
	case s < 3600:
		return strconv.FormatInt(s/60, 10) + "m"
	}
	h, m := strconv.FormatInt(s/3600, 10)+"h", s/60%60
	if m == 0 {
		return h
	}
	return h + " " + strconv.FormatInt(m, 10) + "m"
}
