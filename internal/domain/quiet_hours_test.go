package domain

import (
	"testing"
	"time"
	_ "time/tzdata"
)

func TestQuietHoursWallClock(t *testing.T) {
	hours, err := NewQuietHours(22*60, 7*60, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	for minute, want := range map[int]bool{21*60 + 59: false, 22 * 60: true, 0: true, 6*60 + 59: true, 7 * 60: false, 14 * 60: false} {
		if hours.Contains(time.Unix(int64(minute*60), 0)) != want {
			t.Fatalf("minute %d", minute)
		}
	}
	hours, err = NewQuietHours(60, 180, "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for ts, want := range map[string]bool{
		"2026-03-08T06:59:00Z": true, "2026-03-08T07:00:00Z": false,
		"2026-11-01T05:30:00Z": true, "2026-11-01T06:30:00Z": true, "2026-11-01T08:00:00Z": false,
	} {
		at, err := time.Parse(time.RFC3339, ts)
		if err != nil || hours.Contains(at) != want {
			t.Fatalf("clock change at %s", ts)
		}
	}
	for _, zone := range []string{"", "Local", "no-such-place", "../zone"} {
		if _, err := NewQuietHours(15, 20, zone); err == nil {
			t.Fatalf("accepted %q", zone)
		}
	}
	for _, mins := range [][2]int{{0, 0}, {-1, 5}, {12, 1440}} {
		if _, err := NewQuietHours(mins[0], mins[1], "UTC"); err == nil {
			t.Fatalf("accepted %v", mins)
		}
	}
}
