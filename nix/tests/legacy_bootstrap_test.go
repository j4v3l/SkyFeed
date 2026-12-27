//go:build linux && skyfeedlegacy

// This test is compiled inside a clean v0.1.3 source archive. Exercise the
// old release's startup binding code without ever creating a Discord client.
package app

import (
	"database/sql"
	"log/slog"
	"os"
	"testing"

	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

func TestRestoredLegacyStartup(t *testing.T) {
	if os.Getenv("SKYFEED_TEST_LEGACY") != "1" {
		t.Skip("dedicated downgrade VM only")
	}
	cfg, err := config.Load()
	if err != nil || cfg.Discord.ApplicationID != 9 || cfg.Discord.GuildID != 42 || cfg.Discord.Token.Reveal() != "synthetic.test.token" || cfg.DatabasePath != "/var/lib/skyfeed/skyfeed.db" {
		t.Fatal("expected isolated fixture")
	}
	ctx := t.Context()
	db, err := sql.Open("sqlite", "file:"+cfg.DatabasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := db.QueryRowContext(ctx, "SELECT max(version) FROM schema_migrations").Scan(&version); err != nil || version != 15 {
		t.Fatal("downgrade must restore the compatible database first")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	repo, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	check := func(want map[string]uint64) {
		t.Helper()
		roles, err := repo.RoleBindings(ctx, 42)
		if err != nil || len(roles) != len(want) {
			t.Fatal("unexpected role count")
		}
		for _, row := range roles {
			if want[row.Tier] != row.RoleID {
				t.Fatalf("unexpected %s binding", row.Tier)
			}
		}
	}
	check(map[string]uint64{"admin": 88, "operator": 33})
	bootstrapRoleBindings(ctx, repo, cfg.Discord, slog.Default())
	check(map[string]uint64{"admin": 88, "operator": 99, "moderator": 55})
	settings, err := repo.GuildSettings(ctx, 42)
	if err != nil || settings.Units != "imperial" {
		t.Fatal("unexpected restored settings")
	}
}
