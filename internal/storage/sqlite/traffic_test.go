package sqlite

import (
	"github.com/j4v3l/SkyFeed/internal/storage"
	"path/filepath"
	"testing"
	"time"
)

func TestTrafficComparisonCombinesMinutesAcrossWritesAndScopes(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "compare.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.EnsureGuild(ctx, 42); err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC)
	full := uint64(1<<60 - 1)
	rollups := []storage.ReportRollup{
		{GuildID: 42, FeederScope: "west", BucketStart: end.Add(-time.Hour), SampleMinutes: 1 << 59, AircraftObservations: 2, PeakTracked: 2, MaximumRange: 3},
		{GuildID: 42, FeederScope: "west", BucketStart: end.Add(-time.Hour), SampleMinutes: 1<<59 | 1, AircraftObservations: 3, PeakTracked: 3, MaximumRange: 2},
		{GuildID: 42, FeederScope: "west", BucketStart: end.Add(-2 * time.Hour), SampleMinutes: full, AircraftObservations: 42, PeakTracked: 5},
		{GuildID: 42, FeederScope: "east", BucketStart: end.Add(-time.Hour), SampleMinutes: full, AircraftObservations: 50},
		{GuildID: 42, FeederScope: "west", BucketStart: end, SampleMinutes: full, AircraftObservations: 500},
	}
	if err := store.AddReportRollup(ctx, rollups[0]); err != nil {
		t.Fatal(err)
	}
	for _, value := range rollups[1:] {
		if err := store.ApplyBatch(ctx, []storage.WriteEvent{{Kind: storage.WriteReportRollup, Rollup: value}}); err != nil {
			t.Fatal(err)
		}
	}
	cmp, err := store.CompareTraffic(ctx, 42, "west", end, time.Hour)
	if err != nil || cmp.Recent.Observations != 5 || cmp.Recent.PeakTracked != 3 || cmp.Recent.MaximumRangeNM != 3 || cmp.Recent.SampledMinutes != 2 || cmp.Recent.MissingMinutes() != 58 || cmp.Recent.Complete() || cmp.Previous.Observations != 42 || !cmp.Previous.Complete() {
		t.Fatalf("comparison: %+v %v", cmp, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE report_rollups SET sample_minutes=NULL WHERE feeder_scope='west'"); err != nil {
		t.Fatal(err)
	}
	if err := store.AddReportRollup(ctx, rollups[0]); err != nil {
		t.Fatal(err)
	}
	cmp, err = store.CompareTraffic(ctx, 42, "west", end, 24*time.Hour)
	if err != nil || cmp.Recent.LegacyHours != 2 || cmp.Recent.SampledMinutes != 0 || cmp.Recent.MissingMinutes() != 22*60 || cmp.Recent.Complete() || cmp.Previous.MissingMinutes() != 1440 {
		t.Fatalf("legacy coverage: %+v %v", cmp, err)
	}
	if _, err := store.CompareTraffic(ctx, 42, "west", end, 365*24*time.Hour); err == nil {
		t.Fatal("accepted unbounded period")
	}
}
