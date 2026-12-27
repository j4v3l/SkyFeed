package discord

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

func TestAdministrativeCommandsPersistAndAuthorize(t *testing.T) {
	repository, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "skyfeed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	router := NewRouter(snapshotStub{testSnapshot(time.Now())}, NewSessionManager(100, 10, time.Minute), 42, time.Now())
	router.SetRepository(repository)
	fake := testControl(t, router, repository)

	unauthorized := &responseRecorder{}
	request := CommandRequest{Name: "watch", Subcommand: "add", UserID: 7, GuildID: 42, ChannelID: 9, Strings: map[string]string{"kind": "icao", "value": "abc123"}, Bools: map[string]bool{"server": true}}
	if err := router.HandleCommand(request, unauthorized); err != nil {
		t.Fatal(err)
	}
	if len(unauthorized.created) != 1 || unauthorized.created[0].Flags == 0 {
		t.Fatal("unauthorized server rule was not rejected privately")
	}

	roleResponse := &responseRecorder{}
	if err := router.HandleCommand(CommandRequest{Name: "settings", Group: "roles", Subcommand: "bind", UserID: 7, GuildID: 42, ChannelID: 9, ManageGuild: true, Administrator: true, Strings: map[string]string{"tier": "admin"}, IDs: map[string]uint64{"role": 88}}, roleResponse); err != nil {
		t.Fatal(err)
	}
	approveInteraction(t, router, 7, roleResponse)
	request.ManageGuild = true
	request.Administrator = true
	request.RoleIDs = []uint64{88}
	created := &responseRecorder{}
	if err := router.HandleCommand(request, created); err != nil {
		t.Fatal(err)
	}
	rules, err := repository.AllWatchRules(context.Background(), 42, 10)
	if err != nil || len(rules) != 1 || rules[0].Value != "ABC123" || !rules[0].ServerScope {
		t.Fatalf("rules=%+v err=%v", rules, err)
	}

	settings := &responseRecorder{}
	if err := router.HandleCommand(CommandRequest{Name: "settings", Subcommand: "channels", UserID: 7, GuildID: 42, ChannelID: 9, ManageGuild: true, RoleIDs: []uint64{88}, Strings: map[string]string{"purpose": "alerts"}, IDs: map[string]uint64{"channel": 99}}, settings); err != nil {
		t.Fatal(err)
	}
	bindings, err := repository.ChannelBindings(context.Background(), 42)
	if err != nil || len(bindings) != 1 || bindings[0].ChannelID != 99 {
		t.Fatalf("bindings=%+v err=%v", bindings, err)
	}

	response := &responseRecorder{}
	if err := router.HandleCommand(CommandRequest{Name: "settings", Subcommand: "test", UserID: 7, GuildID: 42, ManageGuild: true, RoleIDs: []uint64{88}, Strings: map[string]string{"purpose": "alerts"}}, response); err != nil {
		t.Fatal(err)
	}
	if fake.sends.Load() != 0 {
		t.Fatal("sent without confirmation")
	}
	approveInteraction(t, router, 7, response)
	if fake.sends.Load() != 1 {
		t.Fatal("test did not send exactly once")
	}
	paused := &responseRecorder{}
	if err := router.HandleCommand(CommandRequest{Name: "settings", Subcommand: "pause-alerts", UserID: 7, GuildID: 42, ManageGuild: true, RoleIDs: []uint64{88}}, paused); err != nil {
		t.Fatal(err)
	}
	settingsValue, err := repository.GuildSettings(context.Background(), 42)
	if err != nil || !settingsValue.AlertsPaused {
		t.Fatalf("paused settings=%+v err=%v", settingsValue, err)
	}
	muted := &responseRecorder{}
	if err := router.HandleCommand(CommandRequest{Name: "settings", Subcommand: "mute-squawk", UserID: 7, GuildID: 42, ManageGuild: true, RoleIDs: []uint64{88}, Strings: map[string]string{"code": "1200"}}, muted); err != nil {
		t.Fatal(err)
	}
	settingsValue, err = repository.GuildSettings(context.Background(), 42)
	if err != nil || settingsValue.MutedSquawks != "1200" {
		t.Fatalf("muted settings=%+v err=%v", settingsValue, err)
	}

	resetCalled := false
	router.SetDashboardReset(func(context.Context) error {
		resetCalled = true
		return nil
	})
	reset := &responseRecorder{}
	if err := router.HandleCommand(CommandRequest{Name: "settings", Subcommand: "recreate-dashboard", UserID: 7, GuildID: 42, ManageGuild: true, RoleIDs: []uint64{88}}, reset); err != nil {
		t.Fatal(err)
	}
	if !resetCalled || len(reset.created) != 1 {
		t.Fatalf("resetCalled=%v responses=%d", resetCalled, len(reset.created))
	}
}

func TestSettingsPermissionAgreementForRoleChanges(t *testing.T) {
	repository, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "skyfeed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.EnsureGuild(context.Background(), 42); err != nil {
		t.Fatal(err)
	}
	if err := repository.UpsertRoleBinding(context.Background(), storage.RoleBinding{GuildID: 42, Tier: "admin", RoleID: 88}); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(snapshotStub{testSnapshot(time.Now())}, NewSessionManager(100, 10, time.Minute), 42, time.Now())
	router.SetRepository(repository)
	testControl(t, router, repository)
	base := CommandRequest{Name: "settings", UserID: 7, GuildID: 42, ChannelID: 9, ManageGuild: true, Permissions: disgocord.PermissionManageGuild, RoleIDs: []uint64{88}}
	normal := &responseRecorder{}
	request := base
	request.Subcommand = "units"
	request.Strings = map[string]string{"system": "metric"}
	if err := router.HandleCommand(request, normal); err != nil || len(normal.created) != 1 || strings.Contains(normal.created[0].Embeds[0].Title, "Error") {
		t.Fatalf("general setting denied: err=%v response=%#v", err, normal.created)
	}
	roleChange := &responseRecorder{}
	request = base
	request.Group, request.Subcommand = "roles", "bind"
	request.Strings, request.IDs = map[string]string{"tier": "operator"}, map[string]uint64{"role": 99}
	if err := router.HandleCommand(request, roleChange); err != nil {
		t.Fatal(err)
	}
	if len(roleChange.created) != 1 || !strings.Contains(roleChange.created[0].Embeds[0].Description, "Manage Roles") {
		t.Fatalf("role change was not denied consistently: %#v", roleChange.created)
	}
	roleList := &responseRecorder{}
	request = base
	request.Group, request.Subcommand = "roles", "list"
	if err := router.HandleCommand(request, roleList); err != nil || len(roleList.created) != 1 || strings.Contains(roleList.created[0].Embeds[0].Title, "Error") {
		t.Fatalf("read-only role list denied: err=%v response=%#v", err, roleList.created)
	}
}

func TestAlertCooldownOmittedVersusExplicitZero(t *testing.T) {
	store, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "alerts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	router := NewRouter(snapshotStub{testSnapshot(time.Now())}, nil, 42, time.Now())
	router.SetRepository(store)
	testControl(t, router, store)
	if err := store.EnsureGuild(t.Context(), 42); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertRoleBinding(t.Context(), storage.RoleBinding{GuildID: 42, Tier: "operator", RoleID: 99}); err != nil {
		t.Fatal(err)
	}
	request := CommandRequest{Name: "alerts", Subcommand: "configure", RoleIDs: []uint64{99}, GuildID: 42, UserID: 7, Administrator: true, ManageGuild: true, Strings: map[string]string{"category": "watch"}, Bools: map[string]bool{"enabled": true}}
	for _, want := range []time.Duration{15 * time.Minute, 0} {
		if err := router.HandleCommand(request, &responseRecorder{}); err != nil {
			t.Fatal(err)
		}
		configs, err := store.AlertConfigs(t.Context(), 42)
		if err != nil || len(configs) != 1 || configs[0].Cooldown != want {
			t.Fatalf("want %s: %+v, %v", want, configs, err)
		}
		request.Ints = map[string]int{"cooldown-minutes": 0}
	}
}
