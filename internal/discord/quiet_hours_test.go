package discord

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

func TestQuietHoursArePrivateAndReloadWithoutAffectingUnitsOrServerRules(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hours.db")
	repo, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureGuild(ctx, 42); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertUserPreference(ctx, storage.UserPreference{GuildID: 42, UserID: 7, Units: "metric"}); err != nil {
		t.Fatal(err)
	}
	for _, server := range []bool{true, false} {
		if _, err := repo.CreateWatchRule(ctx, domain.WatchRule{GuildID: 42, UserID: 7, Enabled: true, Type: domain.RuleICAO, Value: "ABC123", ServerScope: server}); err != nil {
			t.Fatal(err)
		}
	}
	router := NewRouter(snapshotStub{testSnapshot(time.Now())}, NewSessionManager(10, 10, time.Minute), 42, time.Now())
	router.SetRepository(repo)
	reloads := 0
	router.SetRuleReload(func() { reloads++ })
	run := func(user uint64, options map[string]string, clear bool) disgocord.Embed {
		t.Helper()
		req := CommandRequest{Name: "preferences", Subcommand: "quiet-hours", UserID: user, GuildID: 42, Strings: options, Bools: map[string]bool{"clear": clear}}
		result := &responseRecorder{}
		if err := router.HandleCommand(req, result); err != nil {
			t.Fatal(err)
		}
		if result.created[0].Flags&disgocord.MessageFlagEphemeral == 0 || !deferredEphemeral(req) {
			t.Fatal("public schedule")
		}
		return result.created[0].Embeds[0]
	}
	for _, bad := range []map[string]string{{"start": "21:00"}, {"start": "9:00", "end": "10:00"}, {"start": "20:00", "end": "06:00", "timezone": "invalid"}} {
		if !strings.Contains(run(7, bad, false).Title, "Error") {
			t.Fatalf("accepted %v", bad)
		}
	}
	if !strings.Contains(run(7, map[string]string{"start": "21:15", "end": "06:30"}, false).Description, "21:15") {
		t.Fatal("schedule not confirmed")
	}
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}
	repo, err = sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	router.SetRepository(repo)
	rules, err := repo.AllWatchRules(ctx, 42, 10)
	if err != nil || len(rules) != 2 || rules[0].QuietHours.Location != nil || rules[1].QuietHours.StartMinute != 1275 {
		t.Fatalf("rule schedules: %+v %v", rules, err)
	}
	if !strings.Contains(run(7, nil, false).Description, "06:30") || !strings.Contains(run(8, nil, false).Description, "off") {
		t.Fatal("wrong user schedule")
	}
	if !strings.Contains(run(7, nil, true).Description, "off") || reloads != 2 {
		t.Fatalf("clear failed, reloads=%d", reloads)
	}
	if value, err := repo.QuietHours(ctx, 42, 7); err != nil || value.Location != nil {
		t.Fatal("schedule remained")
	}
	if preference, err := repo.UserPreference(ctx, 42, 7); err != nil || preference.Units != "metric" {
		t.Fatal("unit preference changed")
	}
}
