package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyBackupIsIsolatedAndValidatesMigratedData(t *testing.T) {
	ctx := t.Context()
	for _, test := range []struct {
		name, mutate string
		ok           bool
	}{
		{"good", "", true}, {"empty", "", true}, {"original schema", "", true},
		{"unknown migration", `INSERT INTO schema_migrations VALUES(9999,'future')`, false},
		{"missing table", `DROP TABLE watch_rules`, false},
		{"bad time", `UPDATE guild_settings SET updated_at='invalid'`, false},
		{"broken references", `PRAGMA foreign_keys=OFF; UPDATE feeders SET guild_id=99`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			original := filepath.Join(dir, "snapshot.db")
			if test.name == "original schema" {
				createOriginalBackup(t, ctx, original)
			} else {
				store, err := Open(ctx, filepath.Join(dir, "live.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				if test.name != "empty" {
					if err := store.EnsureGuild(ctx, 42); err != nil {
						t.Fatal(err)
					}
				}
				if test.mutate != "" {
					if _, err := store.db.ExecContext(ctx, test.mutate); err != nil {
						t.Fatal(err)
					}
				}
				if err := store.Backup(ctx, original); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(original)
			if err != nil {
				t.Fatal(err)
			}
			work := t.TempDir()
			if err := VerifyBackup(ctx, original, work); (err == nil) != test.ok {
				t.Fatalf("verify: %v", err)
			}
			after, err := os.ReadFile(original)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("input changed")
			}
			if files, err := os.ReadDir(work); err != nil || len(files) != 0 {
				t.Fatalf("temporary files retained: %v %v", files, err)
			}
		})
	}
}

func createOriginalBackup(t *testing.T, ctx context.Context, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first, err := os.ReadFile("../migrations/001_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(first)+`
 CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,applied_at TEXT NOT NULL);
 INSERT INTO schema_migrations VALUES(1,'2026-01-01T00:00:00Z');
 INSERT INTO guild_settings(guild_id,created_at,updated_at) VALUES(42,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');`); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyBackupRejectsLiveDatabaseAndBadInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live.db")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := VerifyBackup(t.Context(), path, ""); err == nil {
		t.Fatal("accepted a live database")
	}
	invalid := filepath.Join(dir, "invalid.db")
	if err := os.WriteFile(invalid, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"relative", dir, invalid} {
		if VerifyBackup(t.Context(), file, "") == nil {
			t.Fatalf("accepted %s", file)
		}
	}
}
