package tui

import (
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/session"
)

func TestShortenPath(t *testing.T) {
	cases := map[string]string{
		"/Users/me/Dev/github/MunifTanjim/argus": "~/Dev/…/argus",
		"/home/me/dotfiles":                      "~/dotfiles",
		"/srv/a/b/c/d":                           "/srv/…/d",
		"/Users/me/a/b":                          "~/a/b",
		"":                                       "",
		"/":                                      "/",
		"/Users/me":                              "~",
		"/Users/me/a/b/":                         "~/a/b/",
		"/srv/a/b/c/d/":                          "/srv/…/d",
	}
	for in, want := range cases {
		if got := shortenPath(in); got != want {
			t.Errorf("shortenPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDayLabel(t *testing.T) {
	now := time.Date(2026, time.November, 13, 10, 0, 0, 0, time.Local) // a Friday
	cases := []struct {
		day  time.Time
		want string
	}{
		{time.Date(2026, time.November, 13, 1, 0, 0, 0, time.Local), "Today"},
		{time.Date(2026, time.November, 12, 23, 0, 0, 0, time.Local), "Yesterday"},
		{time.Date(2026, time.November, 10, 12, 0, 0, 0, time.Local), "Tuesday"},
		{time.Date(2026, time.November, 7, 12, 0, 0, 0, time.Local), "Saturday"},
		{time.Date(2026, time.November, 6, 12, 0, 0, 0, time.Local), "Nov 6"},
		{time.Date(2026, time.November, 3, 12, 0, 0, 0, time.Local), "Nov 3"},
		{time.Date(2025, time.November, 3, 12, 0, 0, 0, time.Local), "Nov 3, 2025"},
	}
	for _, c := range cases {
		if got := dayLabel(c.day, now); got != c.want {
			t.Errorf("dayLabel(%v) = %q, want %q", c.day, got, c.want)
		}
	}
}

func TestHHMM(t *testing.T) {
	if got := hhmm(time.Date(2026, 1, 2, 9, 5, 7, 0, time.Local)); got != "09:05" {
		t.Errorf("hhmm = %q, want 09:05", got)
	}
}

func TestRelTimeMonthsYears(t *testing.T) {
	now := time.Now()
	ago := func(days int) string {
		return now.Add(-time.Duration(days)*24*time.Hour - 5*time.Minute).Format(time.RFC3339)
	}
	cases := map[string]string{
		ago(29):  "29d",
		ago(30):  "1mo",
		ago(40):  "1mo",
		ago(364): "12mo",
		ago(365): "1y",
		ago(400): "1y",
	}
	for in, want := range cases {
		if got := relTime(in); got != want {
			t.Errorf("relTime(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNodeDisplayLabelFallback(t *testing.T) {
	if got := nodeDisplayLabel(session.HistoryProject{}); got != "This machine" {
		t.Errorf("nodeDisplayLabel(no label, no ID) = %q, want %q", got, "This machine")
	}
	if got := nodeDisplayLabel(session.HistoryProject{NodeID: "n1"}); got != "n1" {
		t.Errorf("nodeDisplayLabel(ID only) = %q, want n1", got)
	}
}

func TestCompactDuration(t *testing.T) {
	for ms, want := range map[int64]string{0: "", -5: "", 45_000: "45s", 34 * 60_000: "34m", 3_600_000: "1h", 72 * 60_000: "1h 12m"} {
		if got := compactDuration(ms); got != want {
			t.Errorf("compactDuration(%d) = %q, want %q", ms, got, want)
		}
	}
}
