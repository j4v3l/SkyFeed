package state

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/rules"
	"github.com/j4v3l/SkyFeed/internal/track"
)

func TestFeederManagerDeduplicatesByFreshestObservation(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	manager := NewFeederManager(time.Millisecond)
	manager.now = func() time.Time { return now }
	for _, descriptor := range []domain.FeederDescriptor{
		{ID: "north", DisplayName: "North Field", Enabled: true, SourceKind: domain.FeederSourceAgent},
		{ID: "south", DisplayName: "South Field", Enabled: true, SourceKind: domain.FeederSourceAgent},
	} {
		if err := manager.Register(descriptor); err != nil {
			t.Fatal(err)
		}
	}
	manager.Publish("north", feederSnapshot("north", now, []domain.Aircraft{{ICAO: "ABC123", Callsign: "OLD", Seen: 5 * time.Second}, {ICAO: "DEF456", HasPosition: true, Seen: time.Second, SeenPosition: 3 * time.Second}}))
	manager.Publish("south", feederSnapshot("south", now.Add(time.Second), []domain.Aircraft{{ICAO: "ABC123", Callsign: "NEW", HasPosition: true}, {ICAO: "FED321"}}))
	aggregate := manager.Rebuild()
	if len(aggregate.Aircraft) != 3 || aggregate.FeederID != domain.FeederAll || len(aggregate.Feeders) != 2 {
		t.Fatalf("aggregate = %+v", aggregate)
	}
	aircraft, ok := aggregate.LookupICAO("ABC123")
	if !ok || aircraft.Callsign != "NEW" || len(aircraft.SeenBy) != 2 || aircraft.SeenBy[0] != "north" || aircraft.SeenBy[1] != "south" {
		t.Fatalf("deduplicated aircraft = %+v, %t", aircraft, ok)
	}
	if older, ok := aggregate.LookupICAO("DEF456"); !ok || older.Seen != 2*time.Second || older.SeenPosition != 4*time.Second {
		t.Fatalf("wrong age of the older sample in the aggregate: %+v", older)
	}
	if north, _ := manager.Feeder("north"); north.Aircraft[1].Seen != time.Second || north.Aircraft[1].SeenPosition != 3*time.Second {
		t.Fatal("mutated source ages")
	}
	if original, _ := manager.Feeder("south"); original.Aircraft[0].SeenBy != nil {
		t.Fatalf("source snapshot mutated: %+v", original.Aircraft[0])
	}
}

func TestFeederManagerRejectsReservedAndDisabledFeeders(t *testing.T) {
	manager := NewFeederManager(time.Second)
	if err := manager.Register(domain.FeederDescriptor{ID: domain.FeederAll, Enabled: true}); err == nil {
		t.Fatal("reserved aggregate ID accepted")
	}
	if err := manager.Register(domain.FeederDescriptor{ID: "disabled", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if manager.Publish("disabled", feederSnapshot("disabled", time.Now(), nil)) {
		t.Fatal("disabled feeder publication accepted")
	}
}

func TestFeederManagerRejectsNonCanonicalAircraft(t *testing.T) {
	manager := NewFeederManager(time.Second)
	if err := manager.Register(domain.FeederDescriptor{ID: "feed", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for name, aircraft := range map[string][]domain.Aircraft{
		"lowercase": {{ICAO: "abc123"}},
		"unsorted":  {{ICAO: "DEF456"}, {ICAO: "ABC123"}},
		"duplicate": {{ICAO: "ABC123"}, {ICAO: "ABC123"}},
	} {
		t.Run(name, func(t *testing.T) {
			if manager.Publish("feed", feederSnapshot("feed", time.Now(), aircraft)) {
				t.Fatal("non-canonical snapshot was published")
			}
		})
	}
}

func TestAggregatePreservesEmergencyReportedByAnyFeeder(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	manager := NewFeederManager(time.Millisecond)
	for _, id := range []domain.FeederID{"east", "west"} {
		if err := manager.Register(domain.FeederDescriptor{ID: id, DisplayName: string(id), Enabled: true, SourceKind: domain.FeederSourceAgent}); err != nil {
			t.Fatal(err)
		}
	}
	manager.Publish("east", feederSnapshot("east", now, []domain.Aircraft{{ICAO: "ABC123", Squawk: "7700"}}))
	manager.Publish("west", feederSnapshot("west", now.Add(time.Second), []domain.Aircraft{{ICAO: "ABC123", Squawk: "1200"}}))
	aggregate := manager.Rebuild()
	aircraft, ok := aggregate.LookupICAO("ABC123")
	if !ok || !domain.EmergencyActive(aircraft) || aircraft.Squawk != "7700" || len(aircraft.SeenBy) != 2 {
		t.Fatalf("aggregate emergency = %+v", aircraft)
	}
}

func BenchmarkAggregateTwentyFiveThousandObservations(b *testing.B) {
	benchmarkAggregate(b, 250)
}

func BenchmarkAggregateHundredThousandObservations(b *testing.B) {
	benchmarkAggregate(b, 1_000)
}

func benchmarkAggregate(b *testing.B, aircraftPerFeeder int) {
	b.Helper()
	manager := NewFeederManager(time.Second)
	now := time.Unix(1_800_000_000, 0)
	for feederIndex := 0; feederIndex < 100; feederIndex++ {
		id := domain.FeederID(fmt.Sprintf("feed-%03d", feederIndex))
		_ = manager.Register(domain.FeederDescriptor{ID: id, DisplayName: string(id), Enabled: true, SourceKind: domain.FeederSourceAgent})
		aircraft := make([]domain.Aircraft, aircraftPerFeeder)
		for aircraftIndex := range aircraft {
			// Adjacent feeds overlap by half, exercising both selection and insertion.
			aircraft[aircraftIndex] = domain.Aircraft{ICAO: fmt.Sprintf("%06X", feederIndex*(aircraftPerFeeder/2)+aircraftIndex), Messages: uint64(feederIndex)}
		}
		manager.Publish(id, feederSnapshot(id, now, aircraft))
	}
	b.ReportAllocs()
	for range b.N {
		manager.Rebuild()
	}
}

func BenchmarkPublishOneThousandAircraft(b *testing.B) {
	manager := NewFeederManager(time.Second)
	_ = manager.Register(domain.FeederDescriptor{ID: "bench", DisplayName: "bench", Enabled: true, SourceKind: domain.FeederSourceAgent})
	aircraft := make([]domain.Aircraft, 1_000)
	for index := range aircraft {
		aircraft[index].ICAO = fmt.Sprintf("%06X", index)
	}
	snapshot := feederSnapshot("bench", time.Unix(1_800_000_000, 0), aircraft)
	b.ReportAllocs()
	for range b.N {
		manager.Publish("bench", snapshot)
	}
}

func BenchmarkCommunityPipelineHundredFeeders(b *testing.B) {
	manager := NewFeederManager(time.Second)
	now := time.Unix(1_800_000_000, 0)
	// The input fixtures represent the same 100 active feeders on every iteration.
	// Only advance the observer clock so that every iteration samples tracks.
	manager.now = func() time.Time { return now }
	sampleTime := now
	for feederIndex := range 100 {
		id := domain.FeederID(fmt.Sprintf("feed-%03d", feederIndex))
		_ = manager.Register(domain.FeederDescriptor{ID: id, DisplayName: string(id), Enabled: true, SourceKind: domain.FeederSourceAgent})
		aircraft := make([]domain.Aircraft, 250)
		for aircraftIndex := range aircraft {
			aircraft[aircraftIndex] = domain.Aircraft{
				ICAO: fmt.Sprintf("%06X", feederIndex*125+aircraftIndex), Callsign: fmt.Sprintf("SF%04d", aircraftIndex),
				HasDistance: true, DistanceNM: float64(aircraftIndex) / 10,
			}
		}
		manager.Publish(id, feederSnapshot(id, now, aircraft))
	}
	ruleSet := make([]domain.WatchRule, 1_000)
	for index := range ruleSet {
		ruleSet[index] = domain.WatchRule{ID: int64(index + 1), FeederScope: domain.FeederAll, Type: domain.RuleICAO, Value: fmt.Sprintf("%06X", index), Enabled: true}
	}
	ruleEngine := rules.NewEngine(ruleSet, nil)
	trackStore := track.NewStore()
	manager.SetAggregateObserver(func(snapshot *domain.Snapshot) {
		sampleTime = sampleTime.Add(track.DefaultSampleInterval)
		sample := *snapshot
		sample.PublishedAt = sampleTime
		ruleEngine.Evaluate(&sample)
		trackStore.Observe(&sample)
	})
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if got := len(manager.Rebuild().Aircraft); got != 12_625 {
			b.Fatalf("got %d unique aircraft from 100 overlapping feeders", got)
		}
	}
}

func feederSnapshot(id domain.FeederID, fetched time.Time, aircraft []domain.Aircraft) *domain.Snapshot {
	byICAO := make(map[string]int, len(aircraft))
	for index := range aircraft {
		byICAO[aircraft[index].ICAO] = index
	}
	return &domain.Snapshot{
		FeederID: id, FetchedAt: fetched, PublishedAt: fetched, Aircraft: aircraft, ByICAO: byICAO,
		Health: domain.Health{Aircraft: domain.SourceHealth{Status: domain.HealthHealthy}, Stats: domain.SourceHealth{Status: domain.HealthHealthy}},
	}
}

func TestSilentAgentExpiresWithoutFurtherPublications(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := NewFeederManager(time.Millisecond)
		if err := manager.Register(domain.FeederDescriptor{ID: "north", Enabled: true, SourceKind: domain.FeederSourceAgent}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { _ = manager.Run(ctx) }()
		now := time.Now()
		// A remote clock ahead of the server cannot extend the expiry.
		first := feederSnapshot("north", now.Add(time.Minute), []domain.Aircraft{{ICAO: "ABC123", Squawk: "7700"}})
		manager.Publish("north", first)
		time.Sleep(2 * time.Millisecond)
		synctest.Wait()
		original := manager.Current()
		if len(original.Aircraft) != 1 {
			t.Fatal("agent was not published")
		}
		time.Sleep(agentDeliveryTimeout)
		synctest.Wait()
		if snapshot := manager.Current(); len(snapshot.Aircraft) != 0 || len(snapshot.Feeders) != 1 || snapshot.Feeders[0].Health != domain.HealthOffline {
			t.Fatalf("expired aggregate = %+v", snapshot)
		}
		if _, ok := manager.Feeder("north"); ok || manager.ListFeeders()[0].Aircraft != 0 {
			t.Fatal("expired agent remained in a scoped view")
		}
		if len(original.Aircraft) != 1 || first.PublishedAt != now.Add(time.Minute) {
			t.Fatal("expiry mutated a prior snapshot")
		}
		manager.Publish("north", feederSnapshot("north", time.Now(), []domain.Aircraft{{ICAO: "DEF456"}}))
		time.Sleep(2 * time.Millisecond)
		synctest.Wait()
		if _, ok := manager.Current().LookupICAO("DEF456"); !ok {
			t.Fatal("fresh publication did not restore coverage")
		}
	})
}

func TestFeederAdministrationDuringPublication(t *testing.T) {
	manager := NewFeederManager(time.Millisecond)
	desc := domain.FeederDescriptor{ID: "north", Enabled: true, SourceKind: domain.FeederSourceAgent}
	if err := manager.Register(desc); err != nil {
		t.Fatal(err)
	}
	frame := feederSnapshot("north", time.Now(), []domain.Aircraft{{ICAO: "ABC123"}})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 1000 {
			manager.Publish("north", frame)
			manager.Feeder("north")
		}
	}()
	for i := range 1000 {
		desc.Enabled = i%2 == 0
		if err := manager.Register(desc); err != nil {
			t.Fatal(err)
		}
	}
	<-done
	desc.Enabled = true
	if err := manager.Register(desc); err != nil {
		t.Fatal(err)
	}
	if _, ok := manager.Feeder(desc.ID); ok || len(manager.Rebuild().Aircraft) != 0 {
		t.Fatal("re-enabling restored pre-disable aircraft")
	}
}

func TestNewObservationCannotReviveExpiredEmergency(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	manager := NewFeederManager(time.Second)
	for _, id := range []domain.FeederID{"east", "west"} {
		if err := manager.Register(domain.FeederDescriptor{ID: id, DisplayName: string(id), Enabled: true, SourceKind: domain.FeederSourceAgent}); err != nil {
			t.Fatal(err)
		}
	}
	manager.Publish("west", feederSnapshot("west", now, []domain.Aircraft{{ICAO: "ABC123", Squawk: "1200"}}))
	for _, tc := range []struct {
		delay  time.Duration
		active bool
	}{
		{domain.LiveObservationMaxAge - time.Second, true},
		{domain.LiveObservationMaxAge, false},
	} {
		manager.Publish("east", feederSnapshot("east", now.Add(-tc.delay), []domain.Aircraft{{ICAO: "ABC123", Squawk: "7700", Seen: time.Second}}))
		a, ok := manager.Rebuild().LookupICAO("ABC123")
		if !ok || domain.EmergencyActive(a) != tc.active {
			t.Fatalf("after %v: %s", tc.delay, a.Squawk)
		}
	}
}

func TestOfflineLocalReceiverDoesNotLookPartiallyLive(t *testing.T) {
	manager := NewFeederManager(time.Second)
	if err := manager.Register(domain.FeederDescriptor{ID: domain.FeederLocal, DisplayName: "Home", Enabled: true, SourceKind: domain.FeederSourceLocal}); err != nil {
		t.Fatal(err)
	}
	sample := feederSnapshot(domain.FeederLocal, time.Now(), nil)
	sample.Health.Aircraft.Status = domain.HealthOffline
	manager.Publish(domain.FeederLocal, sample)
	if manager.Rebuild().Health.Aircraft.Status != domain.HealthOffline {
		t.Fatal("offline traffic appeared usable")
	}
}
