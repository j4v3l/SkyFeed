package discord

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

func TestTrafficComparisonAccessCoverageAndUnits(t *testing.T) {
	repo, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	now := time.Date(2026, 8, 12, 13, 45, 0, 0, time.UTC)
	manager := state.NewFeederManager(time.Second)
	router := NewRouter(manager, NewSessionManager(10, 10, time.Minute), 42, now)
	router.now = func() time.Time { return now }
	router.SetRepository(repo)
	request := CommandRequest{Name: "reports", Subcommand: "compare", UserID: 7, GuildID: 42, Strings: map[string]string{"feeder": "local", "period": "1h"}}
	denied := &responseRecorder{}
	if err := router.HandleCommand(request, denied); err != nil {
		t.Fatal(err)
	}
	assertPrivateRejection(t, denied)
	request.ManageGuild = true
	request.RoleIDs = []uint64{11}
	if err := repo.UpsertRoleBinding(t.Context(), storage.RoleBinding{GuildID: 42, Tier: "operator", RoleID: 11}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertUserPreference(t.Context(), storage.UserPreference{GuildID: 42, UserID: 7, Units: "metric"}); err != nil {
		t.Fatal(err)
	}
	run := func() string {
		t.Helper()
		output := &responseRecorder{}
		if err := router.HandleCommand(request, output); err != nil {
			t.Fatal(err)
		}
		msg := output.created[0]
		if msg.Flags&disgocord.MessageFlagEphemeral == 0 || !deferredEphemeral(request) {
			t.Fatal("comparison must be private")
		}
		return fmt.Sprint(msg.Embeds)
	}
	if got := run(); !strings.Contains(got, "No traffic samples") || !strings.Contains(got, "Change unavailable") {
		t.Fatal(got)
	}
	for i, value := range []int64{7, 10} {
		if err := repo.AddReportRollup(t.Context(), storage.ReportRollup{GuildID: 42, FeederScope: domain.FeederLocal, BucketStart: now.UTC().Truncate(time.Hour).Add(time.Duration(i-2) * time.Hour), SampleMinutes: 1<<60 - 1, AircraftObservations: value, MaximumRange: 10}); err != nil {
			t.Fatal(err)
		}
	}
	got := run()
	for _, want := range []string{"Local feeder", "Sightings** +3", "18.5 km", "Unique aircraft", "12:00", "13:00"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q: %s", want, got)
		}
	}
	request.Strings["feeder"] = "unknown"
	if !strings.Contains(run(), "Error") {
		t.Fatal("unapproved scope accepted")
	}
}
