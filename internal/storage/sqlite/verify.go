package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

// VerifyBackup exercises the real restore and upgrade paths against a private
// temporary database. Never open the source with SQLite or use a live DB path.
func VerifyBackup(ctx context.Context, source, workDir string) (err error) {
	if workDir == "" {
		workDir = filepath.Dir(source)
	}
	if !filepath.IsAbs(source) || !filepath.IsAbs(workDir) || strings.Contains(workDir, "?") {
		return errors.New("absolute backup and working paths are required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("stat backup: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("expected a standalone backup file")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(source + suffix); !errors.Is(err, os.ErrNotExist) {
			return errors.New("use a standalone backup without SQLite sidecars")
		}
	}
	dir, err := os.MkdirTemp(workDir, ".skyfeed-verify-*")
	if err != nil {
		return fmt.Errorf("create verification directory: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	path := filepath.Join(dir, "verify.db")
	if _, err := Restore(ctx, source, path); err != nil {
		return err
	}
	store, err := Open(ctx, path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	return store.verifyRestored(ctx)
}

func (store *Store) verifyRestored(ctx context.Context) error {
	var version, applied int
	if err := store.db.QueryRowContext(ctx, `SELECT MAX(version),COUNT(*) FROM schema_migrations`).Scan(&version, &applied); err != nil {
		return err
	}
	if version != storage.SchemaVersion || applied != storage.SchemaVersion {
		return errors.New("unsupported backup schema")
	}
	var integrity string
	if err := store.db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("migrated backup failed SQLite integrity check")
	}
	var broken bool
	if err := store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)`).Scan(&broken); err != nil {
		return err
	}
	if broken {
		return errors.New("migrated backup failed foreign key checks")
	}
	// A new database can have no guilds. Execute the same bounded queries even
	// then, so a missing table or column still fails the rehearsal.
	var guild uint64
	err := store.db.QueryRowContext(ctx, `SELECT guild_id FROM guild_settings LIMIT 1`).Scan(&guild)
	empty := errors.Is(err, sql.ErrNoRows)
	if err != nil && !empty {
		return err
	}
	if _, err := store.GuildSettings(ctx, guild); err != nil && !(empty && errors.Is(err, ErrNotFound)) {
		return err
	}
	if _, err := store.Feeders(ctx, guild, 1); err != nil {
		return err
	}
	if _, err := store.AllWatchRules(ctx, guild, 1); err != nil {
		return err
	}
	if _, _, err := store.PersonalDashboard(ctx, guild, 0); err != nil {
		return err
	}
	now := time.Now().UTC()
	if _, err = store.ReportSummaryForScope(ctx, guild, domain.FeederAll, now.Add(-time.Hour), now); err != nil {
		return err
	}
	_, err = store.CompareTraffic(ctx, guild, domain.FeederAll, now.Truncate(time.Hour), time.Hour)
	return err
}
