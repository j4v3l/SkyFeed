package app

import (
	"sync"
	"time"

	"github.com/j4v3l/SkyFeed/internal/airports"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/health"
	"github.com/j4v3l/SkyFeed/internal/privacy"
	"github.com/j4v3l/SkyFeed/internal/rules"
	"github.com/j4v3l/SkyFeed/internal/state"
)

// Only local readsb metadata can switch the public reference. Aircraft,
// aggregate snapshots and agent uploads cannot select the station location.
func withAutomaticAirport(publish state.PublishFunc, manager *state.FeederManager, movements *rules.MovementRegistry, healthState *health.State, disclosure privacy.Disclosure) state.PublishFunc {
	var mu sync.Mutex
	var last time.Time
	var current, pending string
	observe := func(snapshot *domain.Snapshot) {
		mu.Lock()
		defer mu.Unlock()
		r := snapshot.Receiver
		health := snapshot.Health.Receiver
		if health.Status == domain.HealthStale || health.Status == domain.HealthOffline || health.Status == domain.HealthDisabled {
			// The state engine retains the last successfully decoded value
			// when polls fail. Drop its location when the metadata ages out.
			r = domain.Receiver{FetchedAt: health.LastAttempt}
		}
		if !r.FetchedAt.After(last) {
			return
		}
		last = r.FetchedAt
		airport, _ := airports.Nearest(r)
		if airport.ICAO == current {
			pending = ""
			return
		}
		// Require a second distinct metadata report before changing airports
		// at a boundary. Clear lost or unsupported positions immediately.
		if current != "" && airport.ICAO != "" && airport.ICAO != pending {
			pending = airport.ICAO
			return
		}
		current, pending = airport.ICAO, ""
		descriptor := manager.SetLocalAirport(airport)
		movements.Register(domain.FeederLocal, movementConfigForFeeder(descriptor))
		disclosure.PublicAirportCode = current
		healthState.SetPrivacyDisclosure(disclosure)
	}
	return func(snapshot *domain.Snapshot) {
		observe(snapshot)
		publish(snapshot)
	}
}
