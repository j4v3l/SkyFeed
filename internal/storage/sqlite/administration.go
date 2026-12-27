package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

var _ storage.SettingsRepository = (*Store)(nil)

type settingsExecutor interface {
	sqlExecutor
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (store *Store) q() settingsExecutor {
	if store.tx != nil {
		return store.tx
	}
	return store.db
}

// Use a distinct transaction-scoped receiver. Never change the executor on
// the shared Store or call the network inside the transaction.
func (store *Store) settingsTransaction(ctx context.Context, write bool, fn func(*Store) error) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if write {
		// Reserve the writer before reading the revision (also across processes).
		if _, err = tx.ExecContext(ctx, "UPDATE guild_settings SET config_revision=config_revision WHERE 0"); err != nil {
			return err
		}
	}
	if err = fn(&Store{tx: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func (store *Store) ViewSettings(ctx context.Context, fn func(storage.SettingsReader) error) error {
	return store.settingsTransaction(ctx, false, func(s *Store) error { return fn(s) })
}

func (store *Store) UpdateSettings(ctx context.Context, fn func(storage.SettingsTx) error) error {
	return store.settingsTransaction(ctx, true, func(s *Store) error { return fn(s) })
}

func (store *Store) ServerWatchPage(ctx context.Context, guildID uint64, limit, offset int) ([]domain.WatchRule, error) {
	return store.watchRules(ctx, "w.guild_id=? AND w.server_scope=1", []any{guildID}, limit, max(0, offset))
}

func (store *Store) ServerWatch(ctx context.Context, guildID uint64, id int64) (domain.WatchRule, bool, error) {
	rows, err := store.watchRules(ctx, "w.guild_id=? AND w.server_scope=1 AND w.id=?", []any{guildID, id}, 1, 0)
	if err != nil || len(rows) == 0 {
		return domain.WatchRule{}, false, err
	}
	return rows[0], true, nil
}

func (store *Store) ReportByID(ctx context.Context, guildID uint64, id int64) (storage.ReportSchedule, bool, error) {
	if id <= 0 {
		return storage.ReportSchedule{}, false, nil
	}
	rows, err := store.reports(ctx, guildID, id, 1, 0)
	if err != nil || len(rows) == 0 {
		return storage.ReportSchedule{}, false, err
	}
	return rows[0], true, nil
}

func (store *Store) DeleteChannelBinding(ctx context.Context, guildID uint64, purpose string) error {
	result, err := store.q().ExecContext(ctx, "DELETE FROM channel_bindings WHERE guild_id=? AND purpose=?", guildID, purpose)
	if err != nil {
		return err
	}
	return requireChanged(result)
}

// Editing a schedule must retain its ID, even if the destination moves.
// Start a new period for a new cadence. A destination-only edit preserves
// the last delivery, including deliveries that ran during a review.
func (store *Store) UpdateReportSchedule(ctx context.Context, value storage.ReportSchedule) error {
	now := formatTime(time.Now().UTC())
	result, err := store.q().ExecContext(ctx, `UPDATE report_schedules
        SET last_run_at = CASE WHEN cadence <> ? THEN ? ELSE last_run_at END,
            cadence=?, destination_channel_id=?, enabled=?, updated_at=?
        WHERE guild_id=? AND id=?`,
		value.Cadence, now, value.Cadence, value.Destination, value.Enabled, now, value.GuildID, value.ID)
	if err != nil {
		return err
	}
	return requireChanged(result)
}

func (store *Store) DeleteReport(ctx context.Context, guildID uint64, id int64) error {
	result, err := store.q().ExecContext(ctx, "DELETE FROM report_schedules WHERE guild_id=? AND id=?", guildID, id)
	if err != nil {
		return err
	}
	return requireChanged(result)
}

func (store *Store) RoleTransition(ctx context.Context, guildID uint64) (storage.RoleTransition, error) {
	var state storage.RoleTransition
	var data []byte
	err := store.q().QueryRowContext(ctx, "SELECT phase,starts,review FROM role_transitions WHERE guild_id=?", guildID).Scan(&state.Phase, &state.Starts, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(data, &state.Review)
	return state, err
}

func (store *Store) PutRoleTransition(ctx context.Context, guildID uint64, state storage.RoleTransition) error {
	if state.Phase == "" {
		_, err := store.q().ExecContext(ctx, "DELETE FROM role_transitions WHERE guild_id=?", guildID)
		return err
	}
	data, err := json.Marshal(state.Review)
	if err != nil {
		return err
	}
	_, err = store.q().ExecContext(ctx, `INSERT INTO role_transitions(guild_id,phase,starts,review) VALUES(?,?,?,?)
 ON CONFLICT(guild_id) DO UPDATE SET phase=excluded.phase,starts=excluded.starts,review=excluded.review`, guildID, state.Phase, state.Starts, string(data))
	return err
}

// CommitSettings commits the change and its retry receipt together. An
// outbound test reserves its ID as uncertain BEFORE handing anything to Discord.
// Only the winner of that reservation is allowed to attempt the delivery.
func (store *Store) CommitSettings(ctx context.Context, r storage.Receipt, fn func(storage.SettingsTx) (int64, error)) (storage.Receipt, bool, error) {
	if r.GuildID == 0 || r.Actor == 0 || r.RequestID == "" || r.PriorRevision < 1 || r.Scope == "" || r.Fields == "" || (r.Result != "applied" && r.Result != "uncertain") {
		return storage.Receipt{}, false, storage.ErrReceipt
	}
	var duplicate bool
	err := store.settingsTransaction(ctx, true, func(s *Store) error {
		saved, found, err := s.Receipt(ctx, r.GuildID, r.Actor, r.RequestID)
		if err != nil {
			return err
		}
		if found {
			if saved.PriorRevision != r.PriorRevision || saved.Scope != r.Scope || saved.Fields != r.Fields || (saved.Result == "applied") != (r.Result == "applied") {
				return storage.ErrReceipt
			}
			r, duplicate = saved, true
			return nil
		}
		settings, err := s.GuildSettings(ctx, r.GuildID)
		if err != nil {
			return err
		}
		if settings.Revision != r.PriorRevision {
			return storage.ErrRevision
		}
		if r.ItemID, err = fn(s); err != nil {
			return err
		}
		if err = s.q().QueryRowContext(ctx, "SELECT config_revision FROM guild_settings WHERE guild_id=?", r.GuildID).Scan(&r.Revision); err != nil {
			return err
		}
		if r.Result == "uncertain" && r.Revision != r.PriorRevision {
			return storage.ErrReceipt
		}
		now := time.Now().UTC()
		if _, err = s.q().ExecContext(ctx, "DELETE FROM settings_receipts WHERE created_at < ?", now.AddDate(0, 0, -90).Unix()); err != nil {
			return err
		}
		_, err = s.q().ExecContext(ctx, `INSERT INTO settings_receipts(guild_id,request_id,actor_id,scope,fields,result,item_id,prior_revision,revision,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, r.GuildID, r.RequestID, r.Actor, r.Scope, r.Fields, r.Result, r.ItemID, r.PriorRevision, r.Revision, now.Unix())
		return err
	})
	if err != nil {
		return storage.Receipt{}, false, err
	}
	return r, duplicate, nil
}

func (store *Store) Receipt(ctx context.Context, guildID, actor uint64, id string) (storage.Receipt, bool, error) {
	r := storage.Receipt{GuildID: guildID, Actor: actor, RequestID: id}
	err := store.q().QueryRowContext(ctx, "SELECT scope,fields,result,item_id,prior_revision,revision FROM settings_receipts WHERE guild_id=? AND request_id=? AND actor_id=?", guildID, id, actor).Scan(&r.Scope, &r.Fields, &r.Result, &r.ItemID, &r.PriorRevision, &r.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Receipt{}, false, nil
	}
	return r, err == nil, err
}

func (store *Store) MarkTestSent(ctx context.Context, r storage.Receipt) error {
	result, err := store.q().ExecContext(ctx, "UPDATE settings_receipts SET result='sent' WHERE guild_id=? AND request_id=? AND actor_id=? AND result='uncertain'", r.GuildID, r.RequestID, r.Actor)
	if err != nil {
		return err
	}
	return requireChanged(result)
}
