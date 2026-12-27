package app

import (
	"context"
	"testing"

	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

func TestBootstrapRoleBindingsFromConfig(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(ctx, t.TempDir()+"/skyfeed.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.EnsureGuild(ctx, 42); err != nil {
		t.Fatal(err)
	}
	ownership, err := roleOwnership(ctx, config.Config{Discord: config.Discord{
		GuildID:         42,
		AdminRoleID:     100,
		OperatorRoleID:  200,
		ModeratorRoleID: 300,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = bootstrapRoleBindings(ctx, store, 42, ownership); err != nil {
		t.Fatal(err)
	}
	bindings, err := store.RoleBindings(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(bindings) != 3 {
		t.Fatalf("bindings=%+v", bindings)
	}
}

// Model the two candidate starts, a confirmed unbinding and a downgrade.
func TestReviewedRoleHandoff(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	cfg := config.Config{DatabasePath: dir + "/server.db", Discord: config.Discord{GuildID: 42, AdminRoleID: 11, OperatorRoleID: 12, ModeratorRoleID: 13}}
	s, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	current := func() storage.RoleSet {
		t.Helper()
		rows, err := s.RoleBindings(ctx, 42)
		check(err)
		return storage.Roles(rows)
	}
	check(s.EnsureGuild(ctx, 42))
	check(s.UpsertRoleBinding(ctx, storage.RoleBinding{GuildID: 42, Tier: "operator", RoleID: 17}))
	cfg.Administration.RoleBackup = dir + "/before.db"
	check(s.Backup(ctx, cfg.Administration.RoleBackup))
	pinned, err := roleOwnership(ctx, cfg)
	check(err)
	if pinned.Recorded.Operator != 17 || pinned.Recorded.Admin != 0 || pinned.BackupID == "" {
		t.Fatal("restore point not loaded")
	}
	check(bootstrapRoleBindings(ctx, s, 42, pinned))
	if current() != pinned.Pins {
		t.Fatal("startup did not enforce pins")
	}
	trial := pinned
	trial.Managed = true
	trial.Pins = storage.RoleSet{}
	if bootstrapRoleBindings(ctx, s, 42, trial) == nil {
		t.Fatal("unreviewed trial")
	}
	target := storage.RoleSet{Admin: 11, Operator: 17}
	state := storage.RoleTransition{Phase: "reviewed", Review: storage.RoleReview{Original: current(), Actor: 100, Recorded: pinned.Recorded, BackupID: pinned.BackupID, Pins: pinned.Pins, Target: target}}
	check(s.PutRoleTransition(ctx, 42, state))
	wrong := trial
	wrong.BackupID = "different"
	if bootstrapRoleBindings(ctx, s, 42, wrong) == nil || current() != pinned.Pins {
		t.Fatal("wrong backup accepted")
	}
	check(bootstrapRoleBindings(ctx, s, 42, trial))
	saved, err := s.RoleTransition(ctx, 42)
	check(err)
	if current() != target || saved.Starts != 1 || !trial.Locked("admin", saved) {
		t.Fatal("first start did not lock reviewed bindings")
	}
	check(s.UpsertRoleBinding(ctx, storage.RoleBinding{GuildID: 42, Tier: "operator", RoleID: 18}))
	if bootstrapRoleBindings(ctx, s, 42, trial) == nil || current().Operator != 18 {
		t.Fatal("drift silently overwritten")
	}
	check(s.UpsertRoleBinding(ctx, storage.RoleBinding{GuildID: 42, Tier: "operator", RoleID: 17}))
	check(bootstrapRoleBindings(ctx, s, 42, trial))
	saved, err = s.RoleTransition(ctx, 42)
	check(err)
	if current() != target || saved.Starts != 2 || !trial.Locked("operator", saved) {
		t.Fatal("second start skipped confirmation")
	}
	saved.Phase = "confirmed"
	check(s.PutRoleTransition(ctx, 42, saved))
	check(s.DeleteRoleBinding(ctx, 42, "operator"))
	trial.BackupID = ""
	check(bootstrapRoleBindings(ctx, s, 42, trial))
	if current().Operator != 0 || trial.Locked("operator", saved) {
		t.Fatal("unbinding lost on restart")
	}
	check(bootstrapRoleBindings(ctx, s, 42, pinned))
	if current() != pinned.Pins || bootstrapRoleBindings(ctx, s, 42, trial) == nil {
		t.Fatal("rollback failed to restore pins or revoke approval")
	}
}
