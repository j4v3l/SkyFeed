package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/health"
	"github.com/j4v3l/SkyFeed/internal/source"
	"github.com/j4v3l/SkyFeed/internal/source/airplaneslive"
	"github.com/j4v3l/SkyFeed/internal/source/readsb"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/telemetry"
)

const readsbTimeout = 2 * time.Second

type configuredSources struct {
	Set            source.Set
	Readsb         *readsb.Client
	AirplanesLive  *airplaneslive.Client
	AircraftChecks []source.AircraftSource
}

func configureSources(cfg config.Config) (configuredSources, error) {
	readsbClient := readsb.NewClient(cfg.ADSB.BaseURL, readsbTimeout)
	configured := configuredSources{
		Readsb:         readsbClient,
		AircraftChecks: []source.AircraftSource{readsbClient},
	}
	providers := cfg.ADSB.ProviderOrder
	if len(providers) == 0 {
		providers = []domain.ProviderID{domain.ProviderReadsb}
	}
	if providers[0] != domain.ProviderReadsb {
		return configuredSources{}, errors.New("aircraft provider order must start with readsb")
	}

	aircraftSources := []source.AircraftSource{readsbClient}
	for _, provider := range providers[1:] {
		if provider != domain.ProviderAirplanesLive {
			return configuredSources{}, fmt.Errorf("unsupported aircraft provider %q", provider)
		}
		if cfg.AirplanesLive.Latitude == nil || cfg.AirplanesLive.Longitude == nil {
			return configuredSources{}, errors.New("airplanes.live public center is not configured")
		}
		client, err := airplaneslive.NewClient(airplaneslive.Config{
			Latitude:        *cfg.AirplanesLive.Latitude,
			Longitude:       *cfg.AirplanesLive.Longitude,
			RadiusNM:        cfg.AirplanesLive.RadiusNM,
			Timeout:         cfg.AirplanesLive.Timeout,
			MinimumInterval: cfg.AirplanesLive.Poll,
		})
		if err != nil {
			return configuredSources{}, fmt.Errorf("configure airplanes.live source: %w", err)
		}
		configured.AirplanesLive = client
		configured.AircraftChecks = append(configured.AircraftChecks, client)
		aircraftSources = append(aircraftSources, client)
	}

	aircraftSource := source.AircraftSource(readsbClient)
	if len(aircraftSources) > 1 {
		failover, err := source.NewAircraftFailover(aircraftSources, source.DefaultAircraftFailoverConfig())
		if err != nil {
			return configuredSources{}, fmt.Errorf("configure aircraft failover: %w", err)
		}
		aircraftSource = failover
	}
	configured.Set = source.Set{
		Aircraft: aircraftSource,
		Receiver: readsbClient,
		Stats:    readsbClient,
	}
	return configured, nil
}

// Only the configured local sources own process readiness and source metrics.
// Community agents publish directly to the manager, bypassing this callback.
func localPublisher(manager *state.FeederManager, metrics *telemetry.Metrics, healthState *health.State, initialized func(bool)) state.PublishFunc {
	return func(snapshot *domain.Snapshot) {
		age := time.Duration(0)
		if !snapshot.FetchedAt.IsZero() {
			age = time.Since(snapshot.FetchedAt)
		}
		metrics.ObserveSnapshot(len(snapshot.Aircraft), age)
		metrics.SetActiveAircraftProvider(snapshot.ActiveProvider)
		healthState.SetSource(snapshot.ActiveProvider, snapshot.FetchedAt)
		metrics.SetSourceHealth(snapshot.Health)
		healthState.SetComponent("aircraft_source", string(snapshot.Health.Aircraft.Status), sourceHealthMessage(snapshot.Health.Aircraft))
		healthState.SetComponent("receiver_source", string(snapshot.Health.Receiver.Status), sourceHealthMessage(snapshot.Health.Receiver))
		healthState.SetComponent("stats_source", string(snapshot.Health.Stats.Status), sourceHealthMessage(snapshot.Health.Stats))
		initialized(sourcesInitialized(snapshot.Health))
		manager.Publish(domain.FeederLocal, snapshot)
	}
}
