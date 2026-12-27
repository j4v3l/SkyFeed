package app

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/j4v3l/SkyFeed/internal/config"
	skydiscord "github.com/j4v3l/SkyFeed/internal/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/enrichment"
	"github.com/j4v3l/SkyFeed/internal/enrichment/adsbdb"
	"github.com/j4v3l/SkyFeed/internal/enrichment/adsblol"
	"github.com/j4v3l/SkyFeed/internal/health"
	"github.com/j4v3l/SkyFeed/internal/planealert"
	"github.com/j4v3l/SkyFeed/internal/privacy"
	"github.com/j4v3l/SkyFeed/internal/report"
	"github.com/j4v3l/SkyFeed/internal/rules"
	agentsource "github.com/j4v3l/SkyFeed/internal/source/agent"
	"github.com/j4v3l/SkyFeed/internal/source/airplaneslive"
	"github.com/j4v3l/SkyFeed/internal/source/readsb"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
	"github.com/j4v3l/SkyFeed/internal/telemetry"
	"github.com/j4v3l/SkyFeed/internal/track"
	"github.com/j4v3l/SkyFeed/internal/weather/aviationweather"
)

func movementConfigForFeeder(descriptor domain.FeederDescriptor) rules.MovementConfig {
	return rules.MovementConfig{
		AirportCode: descriptor.AirportICAO,
		Latitude:    descriptor.Latitude,
		Longitude:   descriptor.Longitude,
		HasCenter:   descriptor.Enabled && descriptor.HasCenter && descriptor.AirportICAO != "",
	}
}

func Run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	startedAt := time.Now()
	healthState := health.NewState(startedAt)
	healthState.SetPrivacyDisclosure(privacyDisclosure(cfg))
	healthState.SetComponent("bootstrap", "healthy", "application initialized")
	healthState.SetReady(false)
	server := health.NewServer(cfg.HealthAddr, healthState, logger)
	metrics := telemetry.NewMetrics(startedAt)
	server.SetMetrics(metrics)
	var sourceKnown atomic.Bool
	var discordReady atomic.Bool
	var databaseReady atomic.Bool
	databaseReady.Store(cfg.DatabasePath == "")
	if cfg.Discord.ApplicationID == 0 {
		discordReady.Store(true)
		healthState.SetComponent("discord", "disabled", "not configured in this process")
	} else {
		healthState.SetComponent("discord", "starting", "Gateway connection not ready")
	}
	var readinessMu sync.Mutex
	setReadiness := func() {
		readinessMu.Lock()
		defer readinessMu.Unlock()
		healthState.SetReady(sourceKnown.Load() && discordReady.Load() && databaseReady.Load())
	}

	var repository *sqlite.Store
	var ownership storage.RoleOwnership
	var persistence *storage.Writer
	var ruleEngine *rules.Engine
	if cfg.DatabasePath != "" {
		var err error
		ownership, err = roleOwnership(ctx, cfg)
		if err != nil {
			return err
		}
		repository, err = sqlite.Open(ctx, cfg.DatabasePath)
		if err != nil {
			return err
		}
		defer repository.Close()
		databaseReady.Store(true)
		healthState.SetComponent("database", "healthy", "SQLite initialized")
		if cfg.Discord.GuildID != 0 {
			if err := repository.EnsureGuild(ctx, cfg.Discord.GuildID); err != nil {
				return err
			}
			if err := bootstrapRoleBindings(ctx, repository, cfg.Discord.GuildID, ownership); err != nil {
				return err
			}
		}
		persistence = storage.NewWriter(repository, 1_024, 64, 250*time.Millisecond)
		persistence.SetObserver(func(writeErr error) {
			if writeErr != nil {
				databaseReady.Store(false)
				healthState.SetComponent("database", "degraded", "SQLite writes are retrying")
				logger.Error("SQLite persistence degraded", "component", "storage", "event", "writer_degraded", "error", writeErr)
			} else {
				databaseReady.Store(true)
				healthState.SetComponent("database", "healthy", "SQLite writer recovered")
				logger.Info("SQLite persistence recovered", "component", "storage", "event", "writer_recovered")
			}
			setReadiness()
		})
		storedRules, err := repository.EnabledWatchRules(ctx, cfg.Discord.GuildID)
		if err != nil {
			return err
		}
		storedStates, err := repository.AlertStates(ctx, 10_000)
		if err != nil {
			return err
		}
		ruleEngine = rules.NewEngine(storedRules, storedStates)
	} else {
		healthState.SetComponent("database", "disabled", "not configured in this process")
		ruleEngine = rules.NewEngine(nil, nil)
	}
	alertQueue := rules.NewQueue(64, 512)
	feederMonitor := rules.NewFeederMonitor()
	feederMonitors := map[domain.FeederID]*rules.FeederMonitor{domain.FeederLocal: feederMonitor}
	var feederMonitorsMu sync.Mutex
	if repository != nil {
		recent, err := repository.RecentFeederEvents(ctx, cfg.Discord.GuildID, 20)
		if err != nil {
			return err
		}
		fingerprints := make([]string, 0, len(recent))
		for _, event := range recent {
			if event.FeederID == domain.FeederLocal || event.FeederID == "" {
				fingerprints = append(fingerprints, event.Kind)
			}
		}
		feederMonitor.Restore(fingerprints)
	}
	reportAggregator := report.NewAggregator()
	routeStatsCollector := report.NewRouteStatsCollector()
	var planeAlertIndex *planealert.Index
	interestingMonitor := rules.NewInterestingMonitor(nil)
	if cfg.PlaneAlert.Enabled && repository != nil {
		planeAlertURL := cfg.PlaneAlert.URL
		if planeAlertURL == "" {
			planeAlertURL = planealert.DefaultCSVURL
		}
		planeAlertIndex = planealert.NewIndex(planealert.NewLoader(planeAlertURL, cfg.PlaneAlert.Timeout), repository, cfg.PlaneAlert.Refresh, logger)
		interestingMonitor = rules.NewInterestingMonitor(planeAlertIndex.Lookup)
		restoreContext, cancel := context.WithTimeout(ctx, 5*time.Second)
		seenICAOs, restoreErr := repository.InterestingSeenICAOs(restoreContext, cfg.Discord.GuildID)
		cancel()
		if restoreErr != nil {
			return restoreErr
		}
		interestingMonitor.Restore(seenICAOs)
		healthState.SetComponent("planealert", "healthy", "plane-alert-db interesting aircraft matching enabled")
	} else if !cfg.PlaneAlert.Enabled {
		healthState.SetComponent("planealert", "disabled", "interesting aircraft matching disabled")
	} else {
		healthState.SetComponent("planealert", "disabled", "database required for interesting aircraft matching")
	}
	movementRegistry := rules.NewMovementRegistry()
	trackStore := track.NewStore()
	feederManager := state.NewFeederManager(state.DefaultAggregateInterval)
	localDescriptor := domain.FeederDescriptor{
		ID: domain.FeederLocal, DisplayName: "Local feeder", PublicArea: cfg.AirplanesLive.PublicAirportCode,
		AirportICAO: cfg.AirplanesLive.PublicAirportCode, SourceKind: domain.FeederSourceLocal, Enabled: true,
	}
	if cfg.AirplanesLive.Latitude != nil && cfg.AirplanesLive.Longitude != nil {
		localDescriptor.Latitude, localDescriptor.Longitude, localDescriptor.HasCenter = *cfg.AirplanesLive.Latitude, *cfg.AirplanesLive.Longitude, true
	}
	if repository != nil {
		localRegistered := false
		storedFeeders, err := repository.Feeders(ctx, cfg.Discord.GuildID, cfg.AgentIngress.MaxFeeders+2)
		if err != nil {
			return err
		}
		remoteFeeders := 0
		for _, feeder := range storedFeeders {
			if feeder.Descriptor.SourceKind == domain.FeederSourceAgent {
				remoteFeeders++
			}
		}
		if remoteFeeders > cfg.AgentIngress.MaxFeeders {
			return errors.New("stored community feeder count exceeds SKYFEED_AGENT_MAX_FEEDERS")
		}
		for _, feeder := range storedFeeders {
			descriptor := feeder.Descriptor
			if descriptor.ID == domain.FeederLocal {
				localRegistered = true
				descriptor = mergeLocalFeederDescriptor(localDescriptor, descriptor)
				localDescriptor = descriptor
				feeder.Descriptor = descriptor
				feeder.UpdatedAt = time.Now().UTC()
				if err := repository.UpsertFeeder(ctx, feeder); err != nil {
					return err
				}
			}
			if err := feederManager.Register(descriptor); err != nil {
				return err
			}
		}
		if !localRegistered {
			if err := feederManager.Register(localDescriptor); err != nil {
				return err
			}
		}
	} else if err := feederManager.Register(localDescriptor); err != nil {
		return err
	}
	for _, feeder := range feederManager.ListFeeders() {
		movementRegistry.Register(feeder.ID, movementConfigForFeeder(feeder.FeederDescriptor))
	}
	var lastAircraftFetchMu sync.Mutex
	lastAircraftFetch := make(map[domain.FeederID]int64)
	var enrichmentService *enrichment.Service
	var routeService *enrichment.RouteService
	var adsbClient *adsbdb.Client
	if cfg.ADSBDB.Enabled {
		enrichmentConfig := enrichment.DefaultConfig()
		enrichmentConfig.Workers = cfg.ADSBDB.Workers
		enrichmentConfig.RouteEnabled = cfg.ADSBDB.RouteEnabled
		enrichmentConfig.AircraftTTL = cfg.ADSBDB.AircraftTTL
		enrichmentConfig.RouteTTL = cfg.ADSBDB.RouteTTL
		enrichmentConfig.NotFoundTTL = cfg.ADSBDB.NotFoundTTL
		enrichmentConfig.ErrorTTL = cfg.ADSBDB.ErrorTTL
		enrichmentConfig.StaleTTL = cfg.ADSBDB.StaleTTL
		adsbClient = adsbdb.NewClient(cfg.ADSBDB.BaseURL, cfg.ADSBDB.Timeout)
		enrichmentService = enrichment.NewService(adsbClient, enrichmentConfig)
		healthState.SetComponent("adsbdb", "healthy", "asynchronous enrichment enabled")
	} else {
		healthState.SetComponent("adsbdb", "disabled", "enrichment disabled")
	}
	if cfg.AdsbLol.Enabled {
		adsbClient, err := adsblol.NewClient(cfg.AdsbLol.BaseURL, cfg.AdsbLol.Timeout)
		if err != nil {
			return err
		}
		routeService = enrichment.NewRouteService(adsbClient, enrichment.DefaultRouteConfig())
		healthState.SetComponent("adsblol", "healthy", "route and airport enrichment enabled")
	} else {
		healthState.SetComponent("adsblol", "disabled", "route enrichment disabled")
	}
	discoveryTracker := enrichment.NewDiscoveryTracker()
	feederManager.SetPublishObserver(func(feederID domain.FeederID, snapshot *domain.Snapshot) {
		feederMonitorsMu.Lock()
		monitor := feederMonitors[feederID]
		if monitor == nil {
			monitor = rules.NewFeederMonitor()
			feederMonitors[feederID] = monitor
		}
		feederMonitorsMu.Unlock()
		for _, alert := range monitor.Evaluate(cfg.Discord.GuildID, snapshot) {
			alert.FeederID = feederID
			enqueueContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			if err := alertQueue.Enqueue(enqueueContext, alert); err != nil {
				logger.Error("feeder alert queue admission failed", "component", "rules", "event", "alert_drop", "priority", alert.Priority, "error", err)
			}
			cancel()
			if persistence != nil {
				_ = persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteFeederEvent, Feeder: storage.FeederEvent{GuildID: cfg.Discord.GuildID, FeederID: feederID, Kind: alert.ConditionFingerprint, Status: alert.Title, Detail: alert.Description, Occurred: alert.ObservedAt}})
			}
		}
		if feederID != domain.FeederLocal && (snapshot.Health.Aircraft.Status == domain.HealthOffline || snapshot.Health.Aircraft.Status == domain.HealthStale) {
			return
		}
		fetched := snapshot.FetchedAt.UnixNano()
		lastAircraftFetchMu.Lock()
		previousFetch := lastAircraftFetch[feederID]
		lastAircraftFetch[feederID] = fetched
		lastAircraftFetchMu.Unlock()
		if snapshot.FetchedAt.IsZero() || previousFetch == fetched {
			return
		}
		rulesStarted := time.Now()
		alerts, stateUpdates := ruleEngine.Evaluate(snapshot)
		if interestingMonitor != nil && planeAlertIndex != nil {
			for _, alert := range interestingMonitor.Evaluate(cfg.Discord.GuildID, snapshot) {
				alerts = append(alerts, alert)
				if persistence != nil {
					if err := persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteInterestingSeen, Interesting: storage.InterestingSeen{
						GuildID:     cfg.Discord.GuildID,
						ICAO:        alert.AircraftICAO,
						FirstSeenAt: alert.ObservedAt,
						Callsign:    alert.Callsign,
						FlightGroup: alert.InterestingGroup,
					}}); err != nil {
						logger.Error("interesting seen persistence failed", "component", "storage", "event", "write_drop", "error", err)
					}
				}
			}
		}
		alerts = append(alerts, movementRegistry.Evaluate(cfg.Discord.GuildID, snapshot)...)
		metrics.ObserveRules(time.Since(rulesStarted), len(alerts))
		for _, alert := range alerts {
			if alert.FeederID == "" {
				alert.FeederID = feederID
			}
			if alert.Priority == domain.AlertEmergency && alert.GuildID == 0 {
				alert.GuildID = cfg.Discord.GuildID
			}
			enqueueContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			if err := alertQueue.Enqueue(enqueueContext, alert); err != nil {
				logger.Error("alert queue admission failed", "component", "rules", "event", "alert_drop", "priority", alert.Priority, "error", err)
			}
			cancel()
			if persistence != nil && alert.Priority == domain.AlertEmergency {
				if err := persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteReportRollup, Rollup: report.EmergencyEventForScope(cfg.Discord.GuildID, domain.FeederAll, alert.ObservedAt)}); err != nil {
					logger.Error("emergency report event persistence failed", "component", "storage", "event", "write_drop", "error", err)
				}
				_ = persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteReportRollup, Rollup: report.EmergencyEventForScope(cfg.Discord.GuildID, feederID, alert.ObservedAt)})
			}
		}
		if persistence != nil {
			for _, update := range stateUpdates {
				if err := persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteAlertState, AlertState: update}); err != nil {
					logger.Error("persistence queue admission failed", "component", "storage", "event", "write_drop", "kind", "alert_state", "error", err)
				}
			}
			if err := persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteReportRollup, Rollup: reportAggregator.Observe(cfg.Discord.GuildID, snapshot)}); err != nil {
				logger.Error("persistence queue admission failed", "component", "storage", "event", "write_drop", "kind", "report_rollup", "error", err)
			}
			if routeService != nil {
				lookup := report.RouteStatsLookup{AdsbLol: routeService}
				if batch := routeStatsCollector.Observe(cfg.Discord.GuildID, snapshot, lookup, snapshot.PublishedAt); len(batch.Observations) > 0 {
					if err := persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteRouteSightings, RouteBatch: batch}); err != nil {
						logger.Error("persistence queue admission failed", "component", "storage", "event", "write_drop", "kind", "route_sightings", "error", err)
					}
				}
			}
		}
	})
	publish := localPublisher(feederManager, metrics, healthState, func(initialized bool) {
		sourceKnown.Store(initialized)
		setReadiness()
	})
	if cfg.AirplanesLive.AutoAirport {
		feederManager.SetLocalAirport(domain.Airport{})
		publish = withAutomaticAirport(publish, feederManager, movementRegistry, healthState, privacyDisclosure(cfg))
	}
	engine := state.NewEngine(publish)
	feederManager.SetAggregateObserver(func(snapshot *domain.Snapshot) {
		trackStore.Observe(snapshot)
		if snapshot == nil || snapshot.FetchedAt.IsZero() {
			return
		}
		if enrichmentService != nil {
			discoveryTracker.Observe(snapshot.Aircraft, snapshot.PublishedAt, func(icao, callsign string) {
				enrichmentService.Enqueue(icao, callsign)
			})
		}
		if routeService != nil {
			routeService.Prefetch(snapshot.Aircraft)
		}
		started := time.Now()
		alerts, updates := ruleEngine.Evaluate(snapshot)
		metrics.ObserveRules(time.Since(started), len(alerts))
		for _, alert := range alerts {
			if alert.GuildID == 0 {
				alert.GuildID = cfg.Discord.GuildID
			}
			enqueueContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			if err := alertQueue.Enqueue(enqueueContext, alert); err != nil {
				logger.Error("aggregate alert queue admission failed", "component", "rules", "event", "alert_drop", "error", err)
			}
			cancel()
		}
		if persistence == nil {
			return
		}
		for _, update := range updates {
			if err := persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteAlertState, AlertState: update}); err != nil {
				logger.Error("aggregate rule state persistence failed", "component", "storage", "event", "write_drop", "error", err)
			}
		}
		if rollup, accepted := reportAggregator.ObserveSampled(cfg.Discord.GuildID, snapshot, time.Second); accepted {
			if err := persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteReportRollup, Rollup: rollup}); err != nil {
				logger.Error("aggregate report persistence failed", "component", "storage", "event", "write_drop", "error", err)
			}
		}
		if routeService != nil {
			lookup := report.RouteStatsLookup{AdsbLol: routeService}
			if batch := routeStatsCollector.Observe(cfg.Discord.GuildID, snapshot, lookup, snapshot.PublishedAt); len(batch.Observations) > 0 {
				if err := persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteRouteSightings, RouteBatch: batch}); err != nil {
					logger.Error("aggregate route persistence failed", "component", "storage", "event", "write_drop", "error", err)
				}
			}
		}
	})
	upstreams, sourceErr := configureSources(cfg)
	if sourceErr != nil {
		return sourceErr
	}
	for _, provider := range upstreams.AircraftChecks {
		metrics.SetProviderCapabilities(provider.ProviderID(), provider.Capabilities())
	}
	upstreams.Readsb.SetObserver(func(observation readsb.Observation) {
		metrics.ObserveSource(observation.Provider, observation.Capability, observation.Duration, observation.Bytes, observation.Success, observation.At)
	})
	if upstreams.AirplanesLive != nil {
		upstreams.AirplanesLive.SetObserver(func(observation airplaneslive.Observation) {
			metrics.ObserveSource(observation.Provider, observation.Capability, observation.Duration, observation.Bytes, observation.Success, observation.At)
		})
	}
	sessions := skydiscord.NewSessionManager(2_000, 20, 15*time.Minute)
	router := skydiscord.NewRouter(feederManager, sessions, cfg.Discord.GuildID, startedAt)
	agentPublicURL := ""
	if cfg.AgentIngress.PublicURL != nil {
		agentPublicURL = cfg.AgentIngress.PublicURL.String()
	}
	router.SetFeederAdminConfig(skydiscord.FeederAdminConfig{
		Enabled: cfg.AgentIngress.Enabled, PublicURL: agentPublicURL, MaxFeeders: cfg.AgentIngress.MaxFeeders,
	})
	router.SetTracks(trackStore)
	router.SetAirportActivity(movementRegistry)
	router.SetFeederChanged(func(descriptor domain.FeederDescriptor) {
		if cfg.AirplanesLive.AutoAirport && descriptor.ID == domain.FeederLocal {
			for _, current := range feederManager.ListFeeders() {
				if current.ID == domain.FeederLocal {
					descriptor = current.FeederDescriptor
					break
				}
			}
		}
		movementRegistry.Register(descriptor.ID, movementConfigForFeeder(descriptor))
	})
	router.SetPrivacyDisclosure(privacyDisclosure(cfg))
	router.SetDomesticCountryISO(cfg.AirplanesLive.DomesticCountryISO)
	ruleReload := make(chan struct{}, 1)
	if repository != nil {
		router.SetRepository(repository)
		router.SetRuleReload(func() {
			select {
			case ruleReload <- struct{}{}:
			default:
			}
		})
	}
	if enrichmentService != nil {
		router.SetEnrichment(enrichmentService)
		router.SetEnrichmentAuditor(enrichmentService)
		enrichmentService.SetObserver(func(value domain.Enrichment, lookupErr error) {
			if lookupErr != nil && !errors.Is(lookupErr, enrichment.ErrNotFound) {
				return
			}
			snapshot := feederManager.Current()
			aircraft, visible := snapshot.LookupICAO(value.ICAO)
			if !visible {
				return
			}
			started := time.Now()
			alerts, updates := ruleEngine.EvaluateEnrichment(value, aircraft, time.Now().UTC())
			metrics.ObserveRules(time.Since(started), len(alerts))
			for _, alert := range alerts {
				enqueueContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
				if err := alertQueue.Enqueue(enqueueContext, alert); err != nil {
					logger.Error("enrichment alert queue admission failed", "component", "rules", "event", "alert_drop", "error", err)
				}
				cancel()
			}
			if persistence != nil {
				for _, update := range updates {
					if err := persistence.Enqueue(storage.WriteEvent{Kind: storage.WriteAlertState, AlertState: update}); err != nil {
						logger.Error("enrichment rule state persistence failed", "component", "storage", "event", "write_drop", "error", err)
					}
				}
			}
		})
	}
	if adsbClient != nil {
		router.SetDirectory(adsbClient)
	}
	if routeService != nil {
		router.SetRoutes(routeService)
		router.SetRouteAuditor(routeService)
	}
	weatherClient, weatherErr := aviationweather.NewClient(2 * time.Second)
	if weatherErr != nil {
		return weatherErr
	}
	router.SetWeather(weatherClient)
	healthState.SetComponent("weather", "healthy", "aviationweather.gov METAR/TAF")

	logger.Info("SkyFeed starting", "component", "app", "event", "start", "version", CurrentBuild().Version)
	services := []service{server.Run, feederManager.Run, func(serviceContext context.Context) error {
		return engine.Run(serviceContext, upstreams.Set, cfg.ADSB.AircraftPoll, cfg.ADSB.MetadataPoll)
	}, func(serviceContext context.Context) error {
		sessions.RunCleanup(serviceContext.Done(), time.Minute)
		return nil
	}, func(serviceContext context.Context) error {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-serviceContext.Done():
				return nil
			case <-ticker.C:
				emergencyDepth, normalDepth := alertQueue.Depth()
				persistenceDepth, enrichmentCache := 0, 0
				if persistence != nil {
					persistenceDepth = persistence.Depth()
					writerStats := persistence.Stats()
					metrics.SetSQLite(writerStats.LastSize, writerStats.Latency, writerStats.Failed)
				}
				if enrichmentService != nil {
					enrichmentCache = enrichmentService.CacheLen()
					enrichmentStats := enrichmentService.Stats()
					metrics.SetEnrichment(enrichmentStats.Hits, enrichmentStats.Misses, enrichmentStats.Requests, enrichmentStats.Failures, enrichmentStats.CircuitRejects)
				}
				if routeService != nil {
					routeStats := routeService.Stats()
					metrics.SetRouteEnrichment(
						routeStats.Hits, routeStats.Misses, routeStats.Requests, routeStats.Failures,
						routeStats.CircuitRejects, routeStats.Dropped, routeStats.Batches,
						routeService.RouteCacheLen(), routeService.AirportCacheLen(),
					)
					enrichmentCache += routeService.RouteCacheLen() + routeService.AirportCacheLen()
				}
				metrics.SetQueues(emergencyDepth, normalDepth, alertQueue.Dropped(), persistenceDepth, enrichmentCache)
			}
		}
	}}
	if cfg.AgentIngress.Enabled {
		ingress, ingressErr := agentsource.NewIngressServer(agentsource.IngressConfig{
			Addr: cfg.AgentIngress.Addr, Workers: cfg.AgentIngress.Workers, Queue: cfg.AgentIngress.Queue, MaxBodyBytes: cfg.AgentIngress.MaxBodyBytes,
		}, repository, feederManager, logger)
		if ingressErr != nil {
			return ingressErr
		}
		healthState.SetComponent("agent_ingress", "healthy", "community feeder ingress enabled")
		services = append(services, ingress.Run)
	} else {
		healthState.SetComponent("agent_ingress", "disabled", "community feeder ingress disabled")
	}
	if cfg.PprofAddr != "" {
		services = append(services, func(serviceContext context.Context) error {
			return telemetry.RunPprof(serviceContext, cfg.PprofAddr, logger)
		})
	}
	if persistence != nil {
		services = append(services, persistence.Run, func(serviceContext context.Context) error {
			for {
				select {
				case <-serviceContext.Done():
					return nil
				case <-ruleReload:
					reloadContext, cancel := context.WithTimeout(serviceContext, 2*time.Second)
					storedRules, err := repository.EnabledWatchRules(reloadContext, cfg.Discord.GuildID)
					cancel()
					if err != nil {
						logger.Error("watch rule reload failed", "component", "rules", "event", "reload_failure", "error", err)
						continue
					}
					ruleEngine.ReplaceRules(storedRules)
				}
			}
		}, func(serviceContext context.Context) error {
			purge := func(now time.Time) {
				purgeContext, cancel := context.WithTimeout(serviceContext, 2*time.Second)
				removed, err := repository.PurgeAlertStates(purgeContext, now.Add(-7*24*time.Hour), 10_000)
				cancel()
				if err != nil {
					logger.Warn("alert-state retention purge failed", "component", "storage", "event", "alert_state_retention_failure", "error", err)
				} else if removed > 0 {
					logger.Info("expired alert states purged", "component", "storage", "event", "alert_state_retention", "count", removed)
				}
			}
			purge(time.Now().UTC())
			ticker := time.NewTicker(6 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-serviceContext.Done():
					return nil
				case now := <-ticker.C:
					purge(now.UTC())
				}
			}
		})
	}
	if enrichmentService != nil {
		services = append(services, enrichmentService.Run)
	}
	if routeService != nil {
		services = append(services, routeService.Run)
	}
	if planeAlertIndex != nil {
		services = append(services, planeAlertIndex.Run)
	}
	if cfg.Discord.ApplicationID != 0 {
		var administration *skydiscord.Administration
		gateway := skydiscord.NewGatewayService(cfg.Discord, router, logger, func(ready bool) {
			discordReady.Store(ready)
			if !ready && administration != nil {
				administration.Disconnect()
			}
			if ready {
				healthState.SetComponent("discord", "healthy", "Gateway ready")
			} else {
				healthState.SetComponent("discord", "degraded", "Gateway unavailable")
			}
			setReadiness()
		})
		healthState.SetDiscordStatusProvider(func() health.DiscordStatus {
			status := gateway.Status()
			urgent, normal := alertQueue.Depth()
			status.QueueDepth += urgent + normal
			status.Dropped += alertQueue.Dropped()
			return status
		})
		gateway.SetRepository(repository)
		gateway.SetDashboardInterval(cfg.DashboardInterval)
		gateway.SetFlightLeadersInterval(cfg.FlightLeadersInterval)
		gateway.SetAdminDigestInterval(cfg.AdminDigestInterval)
		gateway.SetInteractionObserver(metrics.ObserveInteraction)
		gateway.SetInteractionHandlerObserver(metrics.ObserveInteractionHandler)

		router.SetModeration(gateway)
		router.SetMessageDeletion(gateway)
		router.SetGuildMemberProvider(gateway)
		router.SetHealth(healthState)
		if repository != nil {
			administration = skydiscord.NewAdministration(router, repository, gateway, skydiscord.AdministrationOptions{
				GuildID: cfg.Discord.GuildID, Station: cfg.Administration.Station, Enabled: cfg.Administration.Socket != "", Writes: cfg.Administration.WriteSections,
				Roles: ownership, Logger: logger,
				Ready: func() bool { return discordReady.Load() && databaseReady.Load() },
				StationReady: func() bool {
					status := gateway.Status()
					if !sourceKnown.Load() || status.Gateway != "connected" || status.LastHeartbeatAt == nil {
						return false
					}
					age := time.Since(*status.LastHeartbeatAt)
					return age >= 0 && age < 2*time.Minute
				},
			})
			if cfg.Administration.Socket != "" {
				services = append(services, func(ctx context.Context) error { return serveControl(ctx, cfg.Administration, administration.Handle) })
			}
			router.SetDashboardReset(func(resetContext context.Context) error {
				if err := repository.DeleteMessageBinding(resetContext, cfg.Discord.GuildID, "dashboard"); err != nil {
					return err
				}
				gateway.EnqueueDashboard()
				return nil
			})
		}
		services = append(services, gateway.Run, func(serviceContext context.Context) error {
			for {
				alert, ok := alertQueue.Pop(serviceContext)
				if !ok {
					return nil
				}
				submitContext, cancel := context.WithTimeout(serviceContext, 100*time.Millisecond)
				err := gateway.SubmitAlert(submitContext, alert)
				cancel()
				if err != nil {
					logger.Error("Discord alert scheduling failed", "component", "discord", "event", "alert_schedule_failure", "priority", alert.Priority, "error", err)
				}
			}
		}, func(serviceContext context.Context) error {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-serviceContext.Done():
					return nil
				case <-ticker.C:
					stats := gateway.OutboundStats()
					metrics.SetDiscord(stats.Succeeded, stats.Failed, stats.Retried, stats.Dropped, stats.Coalesced)
				}
			}
		})
	}
	err := runServices(ctx, services...)
	healthState.SetReady(false)
	healthState.SetLive(false)
	logger.Info("SkyFeed stopped", "component", "app", "event", "stop")
	return err
}

// mergeLocalFeederDescriptor keeps durable administrator-owned presentation
// values while refreshing receiver-derived public location metadata.
func mergeLocalFeederDescriptor(configured, stored domain.FeederDescriptor) domain.FeederDescriptor {
	stored.PublicArea = configured.PublicArea
	stored.AirportICAO = configured.AirportICAO
	stored.Latitude, stored.Longitude, stored.HasCenter = configured.Latitude, configured.Longitude, configured.HasCenter
	return stored
}

func sourcesInitialized(value domain.Health) bool {
	return !value.Aircraft.LastSuccess.IsZero() &&
		sourceInitialized(value.Receiver) &&
		sourceInitialized(value.Stats)
}

func sourceInitialized(value domain.SourceHealth) bool {
	return value.Status == domain.HealthDisabled || !value.LastSuccess.IsZero()
}

func sourceHealthMessage(value domain.SourceHealth) string {
	message := string(value.Provider)
	if value.ErrorClass != "" {
		if message != "" {
			message += ": "
		}
		message += value.ErrorClass
	}
	return message
}

func privacyDisclosure(cfg config.Config) privacy.Disclosure {
	providers := []string{"readsb"}
	attribution := []privacy.Attribution{}
	publicAirportCode := cfg.AirplanesLive.PublicAirportCode
	radiusNM := 0
	if publicAirportCode != "" || cfg.AirplanesLive.AutoAirport {
		radiusNM = cfg.AirplanesLive.RadiusNM
	}
	if airplanesLiveConfigured(cfg) {
		providers = append(providers, "airplanes.live")
		attribution = append(attribution, privacy.Attribution{
			Provider: "airplanes.live",
			Notice:   airplaneslive.Attribution,
		})
	}
	if cfg.AdsbLol.Enabled {
		providers = append(providers, "adsb.lol")
		attribution = append(attribution, privacy.Attribution{Provider: "adsb.lol", Notice: adsblol.Attribution})
	}
	if cfg.ADSBDB.Enabled {
		providers = append(providers, "ADSBDB")
		notice := "Aircraft metadata by ADSBDB"
		if cfg.ADSBDB.RouteEnabled {
			notice += ". Routes by David Taylor and Jim Mason via ADSBDB"
		}
		attribution = append(attribution, privacy.Attribution{Provider: "ADSBDB", Notice: notice})
	}
	providers = append(providers, "aviationweather.gov")
	attribution = append(attribution, privacy.Attribution{Provider: "aviationweather.gov", Notice: aviationweather.Attribution})
	if cfg.PlaneAlert.Enabled {
		providers = append(providers, "plane-alert-db")
		notice := planealert.Attribution
		if cfg.PlaneAlert.URL != "" && cfg.PlaneAlert.URL != planealert.DefaultCSVURL {
			notice = "Custom aircraft reference list configured by the operator"
		}
		attribution = append(attribution, privacy.Attribution{Provider: "plane-alert-db", Notice: notice})
	}
	retention := []privacy.Retention{
		{Category: "raw aircraft snapshots", Period: "memory only. Feeder handoffs and track points expire after 15 minutes"},
		{Category: "weather observations", Period: "bounded in-memory TTL cache only"},
		{Category: "interaction sessions", Period: "up to 15 minutes"},
		{Category: "display units, dashboard filters and quiet hours", Period: "SQLite until changed or removed"},
		{Category: "hourly traffic totals and sample coverage", Period: "SQLite until operator purge"},
		{Category: "moderation cases", Period: "365 days"},
	}
	if cfg.ADSBDB.Enabled {
		retention = append(retention, privacy.Retention{Category: "ADSBDB enrichment", Period: "in-memory TTL cache only; route values are never stored in SQLite"})
	}
	if cfg.AdsbLol.Enabled {
		retention = append(retention,
			privacy.Retention{Category: "adsb.lol route analytics", Period: "derived source-labeled catalog and hourly sightings in SQLite until operator purge"},
			privacy.Retention{Category: "adsb.lol route and airport responses", Period: "bounded in-memory TTL cache only"},
		)
	}
	if cfg.PlaneAlert.Enabled {
		retention = append(retention,
			privacy.Retention{Category: "plane-alert-db reference", Period: "SQLite reference table, refreshed periodically"},
			privacy.Retention{Category: "interesting aircraft sightings", Period: "SQLite, one row per ICAO per guild"},
		)
	}
	disclosure := privacy.NewDisclosure(
		providers,
		publicAirportCode,
		radiusNM,
		retention,
		attribution,
	)
	disclosure.AutomaticAirport = cfg.AirplanesLive.AutoAirport
	return disclosure
}

func airplanesLiveConfigured(cfg config.Config) bool {
	for _, provider := range cfg.ADSB.ProviderOrder {
		if provider == domain.ProviderAirplanesLive {
			return true
		}
	}
	return false
}
