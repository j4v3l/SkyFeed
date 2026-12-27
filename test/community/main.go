// Command community measures a synthetic one-leader, many-receiver pipeline.
// It never contacts Discord, a receiver or a provider.
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/rules"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/track"
)

func main() {
	duration := flag.Duration("duration", 15*time.Minute, "time to sample the pipeline")
	cadence := flag.Duration("cadence", time.Second, "time between batches")
	flag.Parse()
	if *duration <= 0 || *cadence <= 0 {
		fmt.Fprintln(os.Stderr, "duration and cadence must be positive")
		os.Exit(2)
	}
	const feeders, observations = 100, 250
	const unique = observations + (feeders-1)*observations/2
	registry := state.NewFeederManager(state.DefaultAggregateInterval)
	history := track.NewStore()
	frames := make([]domain.Snapshot, feeders)
	for i := range frames {
		id := domain.FeederID(fmt.Sprintf("station-%03d", i))
		if err := registry.Register(domain.FeederDescriptor{ID: id, DisplayName: string(id), Enabled: true, SourceKind: domain.FeederSourceAgent}); err != nil {
			panic(err)
		}
		frames[i] = domain.Snapshot{FeederID: id, Aircraft: make([]domain.Aircraft, observations), Health: domain.Health{Aircraft: domain.SourceHealth{Status: domain.HealthHealthy}}}
		for j := range frames[i].Aircraft {
			index := i*observations/2 + j
			frames[i].Aircraft[j] = domain.Aircraft{ICAO: fmt.Sprintf("%06X", index), Callsign: fmt.Sprintf("SKY%05d", index), HasDistance: true, DistanceNM: float64(index % 100)}
		}
	}
	watches := make([]domain.WatchRule, 500)
	for i := range watches {
		watches[i] = domain.WatchRule{ID: int64(i + 1), Type: domain.RuleICAO, Value: fmt.Sprintf("%06X", i), FeederScope: domain.FeederAll, Enabled: true, MinimumObservations: 2, Cooldown: time.Hour}
	}
	engine := rules.NewEngine(watches, nil)
	started := time.Now()
	tick := time.NewTicker(*cadence)
	defer tick.Stop()
	iterations := 0
	measure := func() {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fds, _ := os.ReadDir("/proc/self/fd")
		fmt.Printf("elapsed=%s batches=%d tracks=%d goroutines=%d fds=%d heap_bytes=%d\n", time.Since(started).Round(time.Millisecond), iterations, history.Len(), runtime.NumGoroutine(), len(fds), m.HeapAlloc)
	}
	next := started
	for time.Since(started) < *duration {
		now := time.Now().UTC()
		for i := range frames {
			frames[i].FetchedAt = now
			if !registry.Publish(frames[i].FeederID, &frames[i]) {
				panic("publication failed")
			}
		}
		snapshot := registry.Rebuild()
		if len(snapshot.Aircraft) != unique || len(registry.DeliveryStats()) != feeders {
			panic("coverage mismatch")
		}
		engine.Evaluate(snapshot)
		history.Observe(snapshot)
		if history.Len() > track.DefaultMaxAircraft || len(history.Coverage("000000")) == 0 {
			panic("bounded history mismatch")
		}
		iterations++
		if !now.Before(next) {
			measure()
			next = next.Add(time.Minute)
		}
		<-tick.C
	}
	measure()
}
