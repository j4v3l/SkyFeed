package sqlite

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

func settingsDB(t *testing.T) *Store {
	t.Helper()
	db, err := Open(t.Context(), t.TempDir()+"/settings.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.EnsureGuild(t.Context(), 42); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestServerConfigurationRevision(t *testing.T) {
	db, ctx := settingsDB(t), t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	revision := func(want int64) storage.GuildSettings {
		t.Helper()
		s, err := db.GuildSettings(ctx, 42)
		check(err)
		if s.Revision != want {
			t.Fatalf("revision=%d want=%d", s.Revision, want)
		}
		return s
	}
	original := revision(1)
	check(db.UpsertGuildSettings(ctx, original))
	check(db.UpsertUserPreference(ctx, storage.UserPreference{GuildID: 42, UserID: 71, Units: "metric"}))
	personal, err := db.CreateWatchRule(ctx, domain.WatchRule{GuildID: 42, UserID: 71, Type: domain.RuleICAO, Value: "ABC123", Enabled: true})
	check(err)
	if _, found, err := db.ServerWatch(ctx, 42, personal.ID); err != nil || found {
		t.Fatal("private watch exposed", err)
	}
	check(db.DeleteWatchRule(ctx, personal.ID, 42))
	revision(1)
	channel := storage.ChannelBinding{GuildID: 42, Purpose: "live", ChannelID: 57}
	check(db.UpsertChannelBinding(ctx, channel))
	check(db.UpsertChannelBinding(ctx, channel))
	revision(2)
	original.Units = "metric"
	if err = db.UpsertGuildSettings(ctx, original); !errors.Is(err, storage.ErrRevision) {
		t.Fatalf("stale settings accepted: %v", err)
	}
	check(db.UpsertRoleBinding(ctx, storage.RoleBinding{GuildID: 42, Tier: "admin", RoleID: 97}))
	check(db.DeleteRoleBinding(ctx, 42, "admin"))
	check(db.UpsertAlertConfig(ctx, storage.AlertConfig{GuildID: 42, Category: "emergency", Enabled: true}))
	revision(5)
	report, err := db.UpsertReportSchedule(ctx, storage.ReportSchedule{GuildID: 42, Cadence: "daily", Enabled: true, Destination: 57})
	check(err)
	check(db.MarkReportScheduleRun(ctx, report.ID, 42, time.Now()))
	retry, err := db.UpsertReportSchedule(ctx, storage.ReportSchedule{GuildID: 42, Cadence: "daily", Enabled: true, Destination: 57})
	check(err)
	if retry.ID != report.ID {
		t.Fatal("wrong schedule ID")
	}
	revision(6)
	personal.ServerScope = true
	server, err := db.CreateWatchRule(ctx, personal)
	check(err)
	server.Enabled = false
	check(db.UpdateWatchRule(ctx, server))
	check(db.DeleteWatchRule(ctx, server.ID, 42))
	revision(9)
	_, err = db.db.ExecContext(ctx, "UPDATE feeders SET last_sequence=last_sequence+1, last_seen_at=? WHERE id='local'", formatTime(time.Now().UTC()))
	check(err)
	revision(9)
	_, err = db.db.ExecContext(ctx, "UPDATE feeders SET display_name='Airport feeder' WHERE id='local'")
	check(err)
	revision(10)
}

func TestReviewedSettingsAtomicity(t *testing.T) {
	db, ctx := settingsDB(t), t.Context()
	r := storage.Receipt{GuildID: 42, Actor: 71, PriorRevision: 1, Scope: "channels", Fields: "live", Result: "applied", RequestID: "one"}
	write := func(tx storage.SettingsTx) (int64, error) {
		return 0, tx.UpsertChannelBinding(ctx, storage.ChannelBinding{GuildID: 42, Purpose: "live", ChannelID: 57})
	}
	failure := errors.New("fail after mutation")
	if _, _, err := db.CommitSettings(ctx, r, func(tx storage.SettingsTx) (int64, error) {
		if _, err := write(tx); err != nil {
			return 0, err
		}
		return 0, failure
	}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, ok, err := db.Receipt(ctx, 42, 71, r.RequestID); err != nil || ok {
		t.Fatal("orphan receipt", err)
	}
	if rows, err := db.ChannelBindings(ctx, 42); err != nil || len(rows) != 0 {
		t.Fatal("failed transaction persisted", err)
	}
	var group sync.WaitGroup
	for i := range 8 {
		group.Go(func() {
			other := r
			other.RequestID = fmt.Sprint(i)
			_, _, err := db.CommitSettings(ctx, other, write)
			if err != nil && !errors.Is(err, storage.ErrRevision) {
				t.Error(err)
			}
		})
	}
	group.Wait()
	var n int
	if err := db.db.QueryRowContext(ctx, "SELECT count(*) FROM settings_receipts").Scan(&n); err != nil || n != 1 {
		t.Fatalf("winners=%d err=%v", n, err)
	}
	r.PriorRevision = 2
	r.Result = "uncertain"
	first, duplicate, err := db.CommitSettings(ctx, r, func(storage.SettingsTx) (int64, error) { return 0, nil })
	if err != nil || duplicate {
		t.Fatal(first, duplicate, err)
	}
	checkRetry := func(ctx context.Context, status string) {
		t.Helper()
		retry, duplicate, err := db.CommitSettings(ctx, r, func(storage.SettingsTx) (int64, error) { t.Fatal("duplicate would send"); return 0, nil })
		if err != nil || !duplicate || retry.Result != status {
			t.Fatal(retry, duplicate, err)
		}
	}
	checkRetry(ctx, "uncertain")
	if err := db.MarkTestSent(ctx, r); err != nil {
		t.Fatal(err)
	}
	checkRetry(ctx, "sent")
	if _, ok, err := db.Receipt(ctx, 42, 99, r.RequestID); err != nil || ok {
		t.Fatal("receipt leaked", err)
	}
}
