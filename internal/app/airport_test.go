package app

import (
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/airports"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/health"
	"github.com/j4v3l/SkyFeed/internal/privacy"
	"github.com/j4v3l/SkyFeed/internal/rules"
	"github.com/j4v3l/SkyFeed/internal/state"
)

func TestAutomaticAirportFollowsOnlyLocalMetadata(t *testing.T) {
	now := time.Now()
	m := state.NewFeederManager(time.Second)
	local := domain.FeederDescriptor{ID: domain.FeederLocal, DisplayName: "Home", Enabled: true}
	if err := m.Register(local); err != nil {
		t.Fatal(err)
	}
	reg := rules.NewMovementRegistry()
	status := health.NewState(now)
	publish := withAutomaticAirport(func(*domain.Snapshot) {}, m, reg, status, privacy.Disclosure{AutomaticAirport: true})
	check := func(code string) {
		t.Helper()
		got := m.ListFeeders()[0]
		if got.AirportICAO != code || got.HasCenter != (code != "") || reg.ActivityFor(domain.FeederLocal).AirportCode != code || status.Snapshot(now).Privacy.PublicAirportCode != code {
			t.Fatalf("inconsistent public airport for %s", code)
		}
		if a, ok := airports.Lookup(code); ok && (a.Latitude != got.Latitude || a.Longitude != got.Longitude) {
			t.Fatal("used private coordinates")
		}
	}
	report := func(code string, seq int) {
		a, ok := airports.Lookup(code)
		publish(&domain.Snapshot{Receiver: domain.Receiver{HasPosition: ok, Latitude: a.Latitude + 0.001, Longitude: a.Longitude - 0.001, FetchedAt: now.Add(time.Duration(seq) * time.Second)}})
	}
	report("KJFK", 1)
	check("KJFK")
	report("EGLL", 2)
	report("EGLL", 2)
	check("KJFK")
	report("EGLL", 3)
	check("EGLL")
	local.DisplayName = "New display name"
	if err := m.Register(local); err != nil {
		t.Fatal(err)
	}
	check("EGLL")
	report("KJFK", 1)
	check("EGLL")
	report("", 4)
	check("")
	report("KOKC", 5)
	check("KOKC")
	publish(&domain.Snapshot{Health: domain.Health{Receiver: domain.SourceHealth{Status: domain.HealthStale, LastAttempt: now.Add(6 * time.Second)}}})
	check("")
	report("KOKC", 5)
	check("")
	report("KJFK", 7)
	check("KJFK")
	if m.ListFeeders()[0].DisplayName != local.DisplayName {
		t.Fatal("lost administrator name")
	}
}
