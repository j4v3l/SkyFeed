package state

import (
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
)

func TestFeederDeliveryGapsUseCentralClockAndNewFrames(t *testing.T) {
	for _, kind := range []domain.FeederSourceKind{domain.FeederSourceLocal, domain.FeederSourceAgent} {
		t.Run(string(kind), func(t *testing.T) {
			start := time.Unix(1700000000, 0).UTC()
			now := start
			manager := NewFeederManager(0)
			manager.now = func() time.Time { return now }
			d := domain.FeederDescriptor{ID: "east", Enabled: true, SourceKind: kind}
			register := func() {
				t.Helper()
				if err := manager.Register(d); err != nil {
					t.Fatal(err)
				}
			}
			report := func() domain.FeederDelivery { return manager.DeliveryStats()[d.ID] }
			register()
			if !report().First.IsZero() {
				t.Fatal("counted time before first delivery")
			}
			frame := domain.Snapshot{FetchedAt: now.Add(time.Minute), Health: domain.Health{Aircraft: domain.SourceHealth{Status: domain.HealthHealthy}}}
			manager.Publish(d.ID, &frame)
			now = now.Add(agentDeliveryTimeout)
			manager.Publish(d.ID, &frame)
			if r := report(); r.Gaps != 0 || !r.Last.Equal(start) {
				t.Fatalf("boundary/repeated frame: %+v", r)
			}
			now = now.Add(time.Minute)
			frame.FetchedAt = now
			frame.Health.Aircraft.Status = domain.HealthStale
			manager.Publish(d.ID, &frame)
			d.DisplayName = "Renamed"
			register()
			for range 2 {
				if r := report(); r.Gaps != 1 || r.CurrentGap != time.Minute || r.Unavailable != time.Minute {
					t.Fatalf("gap counted incorrectly: %+v", r)
				}
			}
			now = now.Add(time.Minute)
			frame.Health.Aircraft.Status = domain.HealthHealthy
			frame.FetchedAt = now
			manager.Publish(d.ID, &frame)
			if r := report(); r.Gaps != 1 || r.LastGap != 2*time.Minute || !r.LastRecovery.Equal(now) || r.CurrentGap != 0 {
				t.Fatalf("recovery: %+v", r)
			}
			now = now.Add(3 * time.Minute)
			if r := report(); r.Gaps != 2 || r.Unavailable != 3*time.Minute {
				t.Fatalf("second gap: %+v", r)
			}
			d.Enabled = false
			register()
			if manager.Publish(d.ID, &frame) {
				t.Fatal("disabled feeder published")
			}
			d.Enabled = true
			register()
			if r := report(); r != (domain.FeederDelivery{}) {
				t.Fatalf("previous interval retained: %+v", r)
			}
		})
	}
}
