package report

import (
	"github.com/j4v3l/SkyFeed/internal/domain"
	"testing"
	"time"
)

func TestCompletedWindowUTC(t *testing.T) {
	now := time.Date(2027, 1, 3, 23, 45, 0, 0, time.FixedZone("UTC-5", -5*3600))
	for _, tt := range []struct {
		period, end string
		span        time.Duration
	}{
		{"1h", "2027-01-04T04:00:00Z", time.Hour}, {"24h", "2027-01-04T00:00:00Z", 24 * time.Hour}, {"168h", "2027-01-04T00:00:00Z", 168 * time.Hour},
	} {
		end, span, err := CompletedWindow(now, tt.period)
		if err != nil || end.Format(time.RFC3339) != tt.end || span != tt.span {
			t.Fatalf("%s: %s %v %v", tt.period, end, span, err)
		}
	}
	end, _, err := CompletedWindow(now.Add(-5*time.Hour), "168h")
	if err != nil || end.Format(time.RFC3339) != "2026-12-28T00:00:00Z" {
		t.Fatalf("Sunday belongs to previous week: %s", end)
	}
	if _, _, err := CompletedWindow(now, "30d"); err == nil {
		t.Fatal("unbounded period accepted")
	}
}

func TestMinuteCoverageCountsEmptyFramesAndIgnoresEvents(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 59, 14, 0, time.UTC)
	a := NewAggregator()
	frame := &domain.Snapshot{PublishedAt: now, Health: domain.Health{Aircraft: domain.SourceHealth{Status: domain.HealthHealthy}}}
	if got := a.Observe(1, frame).SampleMinutes; got != 1<<59 {
		t.Fatalf("minute bits=%d", got)
	}
	if _, ok := a.ObserveSampled(1, frame, time.Second); ok {
		t.Fatal("throttled sample counted")
	}
	frame.Health.Aircraft.Status = domain.HealthStale
	if a.Observe(1, frame).SampleMinutes != 0 || EmergencyEvent(1, now).SampleMinutes != 0 {
		t.Fatal("unobserved minute counted")
	}
}
