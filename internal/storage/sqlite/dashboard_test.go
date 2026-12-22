package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

func TestDashboardWriteChecksScopeAndPreservesExistingView(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "skyfeed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, g := range []uint64{42, 43} {
		if err := s.EnsureGuild(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	saved := storage.Dashboard{FeederID: domain.FeederAll, Sort: "distance", PageSize: 5}
	if err := s.SetPersonalDashboard(ctx, 42, 7, &saved); err != nil {
		t.Fatal(err)
	}
	feeder := storage.Feeder{GuildID: 43, Descriptor: domain.FeederDescriptor{ID: "east", SourceKind: domain.FeederSourceAgent, DisplayName: "East", Enabled: true}}
	if err := s.UpsertFeeder(ctx, feeder); err != nil {
		t.Fatal(err)
	}
	invalid := saved
	invalid.FeederID = feeder.Descriptor.ID
	if err := s.SetPersonalDashboard(ctx, 42, 7, &invalid); err == nil {
		t.Fatal("accepted foreign feeder")
	}
	if err := s.SetPersonalDashboard(ctx, 43, 7, &invalid); err != nil {
		t.Fatal(err)
	}
	feeder.Descriptor.Enabled = false
	if err := s.UpsertFeeder(ctx, feeder); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPersonalDashboard(ctx, 43, 7, &invalid); err == nil {
		t.Fatal("accepted disabled feeder")
	}
	low, high := 100, 99
	for _, change := range []func(*storage.Dashboard){
		func(d *storage.Dashboard) { d.PageSize = 26 },
		func(d *storage.Dashboard) { d.Squawk = "9999" },
		func(d *storage.Dashboard) { d.RadiusNM = -1 },
		func(d *storage.Dashboard) { d.Sort = "unsupported" },
		func(d *storage.Dashboard) { d.MinFeet, d.MaxFeet = &low, &high },
	} {
		candidate := saved
		change(&candidate)
		if err := s.SetPersonalDashboard(ctx, 42, 7, &candidate); err == nil {
			t.Fatalf("accepted invalid view %+v", candidate)
		}
	}
	if got, exists, err := s.PersonalDashboard(ctx, 42, 7); err != nil || !exists || got != saved {
		t.Fatalf("damaged prior view: %+v %v", got, err)
	}
	if err := s.SetPersonalDashboard(ctx, 42, 7, nil); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := s.PersonalDashboard(ctx, 43, 7); err != nil || !exists {
		t.Fatal("reset crossed guilds")
	}
}
