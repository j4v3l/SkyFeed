package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("storage record not found")

const (
	moderationCaseSelect  = `SELECT id, guild_id, moderator_id, target_user_id, target_channel_id, target_message_id, target_message_created_at, action, reason, duration_seconds, delete_message_seconds, status, dm_status, error_code, created_at, completed_at FROM moderation_cases`
	moderationCaseColumns = `c.id, c.guild_id, c.moderator_id, c.target_user_id, c.target_channel_id, c.target_message_id, c.target_message_created_at, c.action, c.reason, c.duration_seconds, c.delete_message_seconds, c.status, c.dm_status, c.error_code, c.created_at, c.completed_at`
)

type rowScanner interface {
	Scan(...any) error
}

type Store struct {
	db *sql.DB
	tx *sql.Tx
}

func Open(ctx context.Context, databasePath string) (*Store, error) {
	if !filepath.IsAbs(databasePath) {
		return nil, errors.New("SQLite database path must be absolute")
	}
	if err := os.MkdirAll(filepath.Dir(databasePath), 0o700); err != nil {
		return nil, fmt.Errorf("create SQLite directory: %w", err)
	}
	// Create new databases privately even when the parent directory is shared.
	// Leave permissions on existing operator-managed files intact.
	file, err := os.OpenFile(databasePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		if err := file.Close(); err != nil {
			return nil, fmt.Errorf("close new SQLite file: %w", err)
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("create SQLite file: %w", err)
	}
	db, err := sql.Open("sqlite", databasePath)
	if err != nil {
		return nil, fmt.Errorf("open SQLite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, pragma := range []string{`PRAGMA journal_mode=WAL`, `PRAGMA foreign_keys=ON`, `PRAGMA busy_timeout=5000`, `PRAGMA synchronous=NORMAL`} {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure SQLite: %w", err)
		}
	}
	if err := storage.ApplyMigrations(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (store *Store) Close() error { return store.db.Close() }

func (store *Store) EnsureGuild(ctx context.Context, guildID uint64) error {
	now := formatTime(time.Now().UTC())
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin ensure guild: %w", err)
	}
	if _, err = transaction.ExecContext(ctx, `INSERT INTO guild_settings(guild_id, units, timezone, created_at, updated_at) VALUES (?, 'imperial', 'UTC', ?, ?) ON CONFLICT(guild_id) DO NOTHING`, guildID, now, now); err == nil {
		_, err = transaction.ExecContext(ctx, `INSERT INTO feeders(id, guild_id, display_name, source_kind, enabled, created_at, updated_at) VALUES ('local', ?, 'Local feeder', 'local', 1, ?, ?) ON CONFLICT(id) DO NOTHING`, guildID, now, now)
	}
	if err != nil {
		_ = transaction.Rollback()
		return wrap("ensure guild", err)
	}
	return transaction.Commit()
}

func (store *Store) UpsertGuildSettings(ctx context.Context, settings storage.GuildSettings) error {
	now := settings.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	created := settings.CreatedAt.UTC()
	if created.IsZero() {
		created = now
	}
	feeder := settings.DefaultFeederID
	if feeder == "" {
		feeder = domain.FeederAll
	}
	result, err := store.q().ExecContext(ctx, `INSERT INTO guild_settings(guild_id, units, timezone, alerts_paused, muted_squawks, default_feeder_id, live_layout, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(guild_id) DO UPDATE SET units=excluded.units, timezone=excluded.timezone, alerts_paused=excluded.alerts_paused, muted_squawks=excluded.muted_squawks, default_feeder_id=excluded.default_feeder_id, live_layout=excluded.live_layout, updated_at=excluded.updated_at
WHERE ?=0 OR guild_settings.config_revision=?`,
		settings.GuildID, valueOr(settings.Units, string(domain.DefaultUnitSystem)), valueOr(settings.Timezone, "UTC"), boolToInt(settings.AlertsPaused), settings.MutedSquawks, feeder, valueOr(settings.LiveLayout, "standard"), formatTime(created), formatTime(now), settings.Revision, settings.Revision)
	if err == nil {
		if n, rowsErr := result.RowsAffected(); rowsErr != nil {
			return rowsErr
		} else if n == 0 {
			return storage.ErrRevision
		}
	}
	return wrap("upsert guild settings", err)
}

func (store *Store) GuildSettings(ctx context.Context, guildID uint64) (storage.GuildSettings, error) {
	var settings storage.GuildSettings
	var created, updated string
	var paused int
	err := store.q().QueryRowContext(ctx, `SELECT guild_id, units, timezone, alerts_paused, muted_squawks, default_feeder_id, live_layout, config_revision, created_at, updated_at FROM guild_settings WHERE guild_id=?`, guildID).
		Scan(&settings.GuildID, &settings.Units, &settings.Timezone, &paused, &settings.MutedSquawks, &settings.DefaultFeederID, &settings.LiveLayout, &settings.Revision, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.GuildSettings{}, ErrNotFound
	}
	if err != nil {
		return storage.GuildSettings{}, fmt.Errorf("get guild settings: %w", err)
	}
	settings.AlertsPaused = paused == 1
	settings.CreatedAt, err = parseTime(created)
	if err == nil {
		settings.UpdatedAt, err = parseTime(updated)
	}
	return settings, err
}

func (store *Store) UpsertUserPreference(ctx context.Context, preference storage.UserPreference) error {
	units, ok := domain.ParseUnitSystem(preference.Units)
	if !ok {
		return errors.New("user preference units must be imperial, aviation, or metric")
	}
	now := preference.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := store.db.ExecContext(ctx, `INSERT INTO user_preferences(guild_id, user_id, units, updated_at) VALUES (?, ?, ?, ?)
ON CONFLICT(guild_id, user_id) DO UPDATE SET units=excluded.units, updated_at=excluded.updated_at`, preference.GuildID, preference.UserID, units, formatTime(now))
	return wrap("upsert user preference", err)
}

func (store *Store) UserPreference(ctx context.Context, guildID, userID uint64) (storage.UserPreference, error) {
	var preference storage.UserPreference
	var updated string
	err := store.db.QueryRowContext(ctx, `SELECT guild_id, user_id, units, updated_at FROM user_preferences WHERE guild_id=? AND user_id=?`, guildID, userID).
		Scan(&preference.GuildID, &preference.UserID, &preference.Units, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.UserPreference{}, ErrNotFound
	}
	if err != nil {
		return storage.UserPreference{}, fmt.Errorf("get user preference: %w", err)
	}
	preference.UpdatedAt, err = parseTime(updated)
	return preference, err
}

func (store *Store) UpsertChannelBinding(ctx context.Context, binding storage.ChannelBinding) error {
	now := binding.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := store.q().ExecContext(ctx, `INSERT INTO channel_bindings(guild_id, purpose, channel_id, updated_at) VALUES (?, ?, ?, ?)
ON CONFLICT(guild_id, purpose) DO UPDATE SET channel_id=excluded.channel_id, updated_at=excluded.updated_at`, binding.GuildID, binding.Purpose, binding.ChannelID, formatTime(now))
	return wrap("upsert channel binding", err)
}

func (store *Store) ChannelBindings(ctx context.Context, guildID uint64) ([]storage.ChannelBinding, error) {
	rows, err := store.q().QueryContext(ctx, `SELECT guild_id, purpose, channel_id, updated_at FROM channel_bindings WHERE guild_id=? ORDER BY purpose LIMIT 20`, guildID)
	if err != nil {
		return nil, fmt.Errorf("list channel bindings: %w", err)
	}
	defer rows.Close()
	result := make([]storage.ChannelBinding, 0, 5)
	for rows.Next() {
		var binding storage.ChannelBinding
		var updated string
		if err := rows.Scan(&binding.GuildID, &binding.Purpose, &binding.ChannelID, &updated); err != nil {
			return nil, fmt.Errorf("scan channel binding: %w", err)
		}
		binding.UpdatedAt, err = parseTime(updated)
		if err != nil {
			return nil, err
		}
		result = append(result, binding)
	}
	return result, rows.Err()
}

func (store *Store) UpsertRoleBinding(ctx context.Context, binding storage.RoleBinding) error {
	now := binding.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := store.q().ExecContext(ctx, `INSERT INTO role_bindings(guild_id, purpose, role_id, updated_at) VALUES (?, ?, ?, ?)
ON CONFLICT(guild_id, purpose) DO UPDATE SET role_id=excluded.role_id, updated_at=excluded.updated_at`, binding.GuildID, binding.Tier, binding.RoleID, formatTime(now))
	return wrap("upsert role binding", err)
}

func (store *Store) DeleteRoleBinding(ctx context.Context, guildID uint64, tier string) error {
	result, err := store.q().ExecContext(ctx, `DELETE FROM role_bindings WHERE guild_id=? AND purpose=?`, guildID, tier)
	if err != nil {
		return fmt.Errorf("delete role binding: %w", err)
	}
	return requireChanged(result)
}

func (store *Store) RoleBindings(ctx context.Context, guildID uint64) ([]storage.RoleBinding, error) {
	rows, err := store.q().QueryContext(ctx, `SELECT guild_id, purpose, role_id, updated_at FROM role_bindings WHERE guild_id=? ORDER BY purpose LIMIT 10`, guildID)
	if err != nil {
		return nil, fmt.Errorf("list role bindings: %w", err)
	}
	defer rows.Close()
	result := make([]storage.RoleBinding, 0, 3)
	for rows.Next() {
		var binding storage.RoleBinding
		var updated string
		if err := rows.Scan(&binding.GuildID, &binding.Tier, &binding.RoleID, &updated); err != nil {
			return nil, fmt.Errorf("scan role binding: %w", err)
		}
		binding.UpdatedAt, err = parseTime(updated)
		if err != nil {
			return nil, err
		}
		result = append(result, binding)
	}
	return result, rows.Err()
}

func (store *Store) CreateWatchRule(ctx context.Context, rule domain.WatchRule) (domain.WatchRule, error) {
	now := time.Now().UTC()
	if !rule.CreatedAt.IsZero() {
		now = rule.CreatedAt.UTC()
	}
	if rule.Cooldown == 0 {
		rule.Cooldown = 15 * time.Minute
	}
	if rule.MinimumObservations == 0 {
		rule.MinimumObservations = 2
	}
	if rule.FeederScope == "" {
		rule.FeederScope = domain.FeederLocal
	}
	result, err := store.q().ExecContext(ctx, `INSERT INTO watch_rules(guild_id, feeder_scope, user_id, server_scope, rule_type, rule_value, enabled, cooldown_seconds, minimum_observations, enter_threshold, exit_threshold, best_effort_enrichment, created_at, updated_at)
SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
WHERE ?=0 OR (SELECT count(*) FROM watch_rules WHERE guild_id=? AND enabled=1) < ?`, rule.GuildID, rule.FeederScope, rule.UserID, rule.ServerScope, rule.Type, strings.ToUpper(strings.TrimSpace(rule.Value)), rule.Enabled, int64(rule.Cooldown/time.Second), rule.MinimumObservations, rule.EnterThreshold, rule.ExitThreshold, rule.BestEffortEnrichment, formatTime(now), formatTime(now), rule.Enabled, rule.GuildID, storage.MaxEnabledWatches)
	if err != nil {
		return domain.WatchRule{}, fmt.Errorf("create watch rule: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil {
		return domain.WatchRule{}, err
	} else if n == 0 {
		return domain.WatchRule{}, storage.ErrWatchLimit
	}
	rule.ID, err = result.LastInsertId()
	if err != nil {
		return domain.WatchRule{}, fmt.Errorf("watch rule ID: %w", err)
	}
	rule.Value = strings.ToUpper(strings.TrimSpace(rule.Value))
	rule.CreatedAt, rule.UpdatedAt = now, now
	return rule, nil
}

func (store *Store) UpdateWatchRule(ctx context.Context, rule domain.WatchRule) error {
	now := time.Now().UTC()
	if rule.FeederScope == "" {
		rule.FeederScope = domain.FeederLocal
	}
	result, err := store.q().ExecContext(ctx, `UPDATE watch_rules SET feeder_scope=?, rule_type=?, rule_value=?, enabled=?, cooldown_seconds=?, minimum_observations=?, enter_threshold=?, exit_threshold=?, best_effort_enrichment=?, updated_at=? WHERE id=? AND guild_id=? AND server_scope=?
 AND (enabled=1 OR ?=0 OR (SELECT count(*) FROM watch_rules WHERE guild_id=? AND enabled=1) < ?)`, rule.FeederScope, rule.Type, strings.ToUpper(strings.TrimSpace(rule.Value)), rule.Enabled, int64(rule.Cooldown/time.Second), rule.MinimumObservations, rule.EnterThreshold, rule.ExitThreshold, rule.BestEffortEnrichment, formatTime(now), rule.ID, rule.GuildID, rule.ServerScope, rule.Enabled, rule.GuildID, storage.MaxEnabledWatches)
	if err != nil {
		return fmt.Errorf("update watch rule: %w", err)
	}
	if err = requireChanged(result); errors.Is(err, ErrNotFound) && rule.Enabled {
		var exists bool
		if queryErr := store.q().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM watch_rules WHERE guild_id=? AND id=? AND server_scope=?)`, rule.GuildID, rule.ID, rule.ServerScope).Scan(&exists); queryErr != nil {
			return queryErr
		}
		if exists {
			return storage.ErrWatchLimit
		}
	}
	return err
}

func (store *Store) DeleteWatchRule(ctx context.Context, id int64, guildID uint64) error {
	result, err := store.q().ExecContext(ctx, `DELETE FROM watch_rules WHERE id=? AND guild_id=?`, id, guildID)
	if err != nil {
		return fmt.Errorf("delete watch rule: %w", err)
	}
	return requireChanged(result)
}

func (store *Store) WatchRules(ctx context.Context, guildID, userID uint64, limit int) ([]domain.WatchRule, error) {
	return store.watchRules(ctx, visibleWatch, []any{guildID, userID}, limit, 0)
}

const visibleWatch = `w.guild_id=? AND (w.server_scope=1 OR w.user_id=?)`

// Apply visibility, feeder and search filters before limiting the page.
// Disabled rows remain manageable even when the enabled index is full.
func (store *Store) VisibleWatchPage(ctx context.Context, guildID, userID uint64, filter storage.WatchFilter) ([]domain.WatchRule, int, error) {
	predicate := visibleWatch
	args := []any{guildID, userID}
	if filter.Feeder != "" && filter.Feeder != domain.FeederAll {
		predicate += ` AND w.feeder_scope=?`
		args = append(args, filter.Feeder)
	}
	if q := strings.ToUpper(strings.TrimSpace(filter.Search)); q != "" {
		predicate += ` AND instr(upper('#' || w.id || ' • ' || w.rule_type || ' • ' || w.rule_value),?)>0`
		args = append(args, q)
	}
	var total int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM watch_rules w WHERE `+predicate, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	size := min(max(filter.Size, 1), 25)
	page := min(max(filter.Page, 0), max(0, total-1)/size)
	rules, err := store.watchRules(ctx, predicate, args, size, page*size)
	return rules, total, err
}

func (store *Store) VisibleWatchRule(ctx context.Context, guildID, userID uint64, id int64) (domain.WatchRule, bool, error) {
	rules, err := store.watchRules(ctx, visibleWatch+` AND w.id=?`, []any{guildID, userID, id}, 1, 0)
	if err != nil || len(rules) == 0 {
		return domain.WatchRule{}, false, err
	}
	return rules[0], true, nil
}

func (store *Store) WatchCounts(ctx context.Context, guildID uint64) (total, enabled int, err error) {
	err = store.db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE enabled=1) FROM watch_rules WHERE guild_id=?`, guildID).Scan(&total, &enabled)
	return
}

// Load in ID order so legacy excess rules remain stored and can be disabled.
func (store *Store) EnabledWatchRules(ctx context.Context, guildID uint64) ([]domain.WatchRule, error) {
	return store.watchRules(ctx, `w.guild_id=? AND w.enabled=1`, []any{guildID}, storage.MaxEnabledWatches, 0)
}

func (store *Store) AllWatchRules(ctx context.Context, guildID uint64, limit int) ([]domain.WatchRule, error) {
	return store.watchRules(ctx, `w.guild_id=?`, []any{guildID}, limit, 0)
}

func (store *Store) watchRules(ctx context.Context, predicate string, arguments []any, limit, offset int) ([]domain.WatchRule, error) {
	limit = min(max(limit, 1), storage.MaxEnabledWatches)
	arguments = append(arguments, limit, offset)
	// Load schedules with the rule index. The live evaluation path never queries SQLite.
	query := `SELECT w.id, w.guild_id, w.feeder_scope, w.user_id, w.server_scope, w.rule_type, w.rule_value, w.enabled, w.cooldown_seconds, w.minimum_observations, w.enter_threshold, w.exit_threshold, w.best_effort_enrichment, w.created_at, w.updated_at,
 COALESCE(q.start_minute,0), COALESCE(q.end_minute,0), COALESCE(q.timezone,'')
 FROM watch_rules w LEFT JOIN quiet_hours q ON w.server_scope=0 AND w.guild_id=q.guild_id AND w.user_id=q.user_id
 WHERE ` + predicate + ` ORDER BY w.id LIMIT ? OFFSET ?`
	rows, err := store.q().QueryContext(ctx, query, arguments...)
	if err != nil {
		return nil, fmt.Errorf("list watch rules: %w", err)
	}
	defer rows.Close()
	result := make([]domain.WatchRule, 0, min(limit, 32))
	for rows.Next() {
		var rule domain.WatchRule
		var start, end int
		var zone string
		var cooldown int64
		var created, updated string
		if err := rows.Scan(&rule.ID, &rule.GuildID, &rule.FeederScope, &rule.UserID, &rule.ServerScope, &rule.Type, &rule.Value, &rule.Enabled, &cooldown, &rule.MinimumObservations, &rule.EnterThreshold, &rule.ExitThreshold, &rule.BestEffortEnrichment, &created, &updated, &start, &end, &zone); err != nil {
			return nil, fmt.Errorf("scan watch rule: %w", err)
		}
		if zone != "" {
			rule.QuietHours, err = domain.NewQuietHours(start, end, zone)
			if err != nil {
				return nil, fmt.Errorf("load quiet hours: %w", err)
			}
		}
		rule.Cooldown = time.Duration(cooldown) * time.Second
		rule.CreatedAt, err = parseTime(created)
		if err == nil {
			rule.UpdatedAt, err = parseTime(updated)
		}
		if err != nil {
			return nil, err
		}
		result = append(result, rule)
	}
	return result, rows.Err()
}

func (store *Store) UpsertAlertState(ctx context.Context, state domain.AlertState) error {
	if state.FeederScope == "" {
		state.FeederScope = domain.FeederLocal
	}
	if state.RuleID <= 0 {
		_, err := store.db.ExecContext(ctx, `INSERT INTO system_alert_state(rule_id, feeder_scope, aircraft_icao, condition_fingerprint, last_fired_at, last_clear_at, consecutive_matches, active) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(rule_id, feeder_scope, aircraft_icao, condition_fingerprint) DO UPDATE SET last_fired_at=excluded.last_fired_at, last_clear_at=excluded.last_clear_at, consecutive_matches=excluded.consecutive_matches, active=excluded.active`, state.RuleID, state.FeederScope, state.AircraftICAO, state.ConditionFingerprint, nullableTime(state.LastFiredAt), nullableTime(state.LastClearAt), state.ConsecutiveMatches, state.Active)
		return wrap("upsert system alert state", err)
	}
	_, err := store.db.ExecContext(ctx, `INSERT INTO alert_state(rule_id, feeder_scope, aircraft_icao, condition_fingerprint, last_fired_at, last_clear_at, consecutive_matches, active) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(rule_id, feeder_scope, aircraft_icao, condition_fingerprint) DO UPDATE SET last_fired_at=excluded.last_fired_at, last_clear_at=excluded.last_clear_at, consecutive_matches=excluded.consecutive_matches, active=excluded.active`, state.RuleID, state.FeederScope, state.AircraftICAO, state.ConditionFingerprint, nullableTime(state.LastFiredAt), nullableTime(state.LastClearAt), state.ConsecutiveMatches, state.Active)
	return wrap("upsert alert state", err)
}

func (store *Store) AlertStates(ctx context.Context, limit int) ([]domain.AlertState, error) {
	limit = min(max(limit, 1), 10_000)
	rows, err := store.db.QueryContext(ctx, `SELECT rule_id, feeder_scope, aircraft_icao, condition_fingerprint, last_fired_at, last_clear_at, consecutive_matches, active FROM (
SELECT rule_id, feeder_scope, aircraft_icao, condition_fingerprint, last_fired_at, last_clear_at, consecutive_matches, active FROM alert_state
UNION ALL
SELECT rule_id, feeder_scope, aircraft_icao, condition_fingerprint, last_fired_at, last_clear_at, consecutive_matches, active FROM system_alert_state
) ORDER BY rule_id, aircraft_icao LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list alert states: %w", err)
	}
	defer rows.Close()
	result := make([]domain.AlertState, 0, min(limit, 64))
	for rows.Next() {
		var state domain.AlertState
		var fired, cleared sql.NullString
		if err := rows.Scan(&state.RuleID, &state.FeederScope, &state.AircraftICAO, &state.ConditionFingerprint, &fired, &cleared, &state.ConsecutiveMatches, &state.Active); err != nil {
			return nil, err
		}
		if fired.Valid {
			state.LastFiredAt, err = parseTime(fired.String)
		}
		if err == nil && cleared.Valid {
			state.LastClearAt, err = parseTime(cleared.String)
		}
		if err != nil {
			return nil, err
		}
		result = append(result, state)
	}
	return result, rows.Err()
}

func (store *Store) PurgeAlertStates(ctx context.Context, before time.Time, limit int) (int64, error) {
	limit = min(max(limit, 1), 10_000)
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin alert-state purge: %w", err)
	}
	var removed int64
	for _, table := range []string{"alert_state", "system_alert_state"} {
		result, execErr := transaction.ExecContext(ctx, `DELETE FROM `+table+` WHERE rowid IN (
SELECT rowid FROM `+table+` WHERE active=0 AND COALESCE(NULLIF(last_clear_at, ''), NULLIF(last_fired_at, ''), '0001-01-01T00:00:00Z')<? ORDER BY COALESCE(NULLIF(last_clear_at, ''), NULLIF(last_fired_at, ''), '0001-01-01T00:00:00Z') LIMIT ?)`, formatTime(before.UTC()), limit)
		if execErr != nil {
			_ = transaction.Rollback()
			return 0, fmt.Errorf("purge %s: %w", table, execErr)
		}
		count, countErr := result.RowsAffected()
		if countErr != nil {
			_ = transaction.Rollback()
			return 0, countErr
		}
		removed += count
	}
	if err := transaction.Commit(); err != nil {
		return 0, fmt.Errorf("commit alert-state purge: %w", err)
	}
	return removed, nil
}

func (store *Store) AppendFeederEvent(ctx context.Context, event storage.FeederEvent) error {
	if event.FeederID == "" {
		event.FeederID = domain.FeederLocal
	}
	_, err := store.db.ExecContext(ctx, `INSERT INTO feeder_events(guild_id, feeder_id, kind, status, detail, occurred_at) VALUES (?, ?, ?, ?, ?, ?)`, event.GuildID, event.FeederID, event.Kind, event.Status, event.Detail, formatTime(event.Occurred.UTC()))
	return wrap("append feeder event", err)
}

func (store *Store) RecentFeederEvents(ctx context.Context, guildID uint64, limit int) ([]storage.FeederEvent, error) {
	limit = min(max(limit, 1), 100)
	rows, err := store.db.QueryContext(ctx, `SELECT guild_id, feeder_id, kind, status, detail, occurred_at FROM feeder_events WHERE guild_id=? ORDER BY occurred_at DESC, id DESC LIMIT ?`, guildID, limit)
	if err != nil {
		return nil, fmt.Errorf("list feeder events: %w", err)
	}
	defer rows.Close()
	result := make([]storage.FeederEvent, 0, min(limit, 10))
	for rows.Next() {
		var event storage.FeederEvent
		var occurred string
		if err := rows.Scan(&event.GuildID, &event.FeederID, &event.Kind, &event.Status, &event.Detail, &occurred); err != nil {
			return nil, err
		}
		event.Occurred, err = parseTime(occurred)
		if err != nil {
			return nil, err
		}
		result = append(result, event)
	}
	return result, rows.Err()
}

func (store *Store) AddReportRollup(ctx context.Context, rollup storage.ReportRollup) error {
	return addReportRollup(ctx, store.db, rollup)
}

func (store *Store) UpsertAlertConfig(ctx context.Context, value storage.AlertConfig) error {
	now := value.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := store.q().ExecContext(ctx, `INSERT INTO alert_configs(guild_id, category, enabled, cooldown_seconds, destination_channel_id, updated_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(guild_id, category) DO UPDATE SET enabled=excluded.enabled, cooldown_seconds=excluded.cooldown_seconds, destination_channel_id=excluded.destination_channel_id, updated_at=excluded.updated_at`, value.GuildID, value.Category, value.Enabled, int64(value.Cooldown/time.Second), value.Destination, formatTime(now))
	return wrap("upsert alert config", err)
}

func (store *Store) AlertConfigs(ctx context.Context, guildID uint64) ([]storage.AlertConfig, error) {
	rows, err := store.q().QueryContext(ctx, `SELECT guild_id, category, enabled, cooldown_seconds, destination_channel_id, updated_at FROM alert_configs WHERE guild_id=? ORDER BY category LIMIT 10`, guildID)
	if err != nil {
		return nil, fmt.Errorf("list alert configs: %w", err)
	}
	defer rows.Close()
	result := make([]storage.AlertConfig, 0, 3)
	for rows.Next() {
		var value storage.AlertConfig
		var cooldown int64
		var updated string
		if err := rows.Scan(&value.GuildID, &value.Category, &value.Enabled, &cooldown, &value.Destination, &updated); err != nil {
			return nil, err
		}
		value.Cooldown = time.Duration(cooldown) * time.Second
		value.UpdatedAt, err = parseTime(updated)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func (store *Store) UpsertReportSchedule(ctx context.Context, value storage.ReportSchedule) (storage.ReportSchedule, error) {
	now := value.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	lastRun := value.LastRun.UTC()
	if lastRun.IsZero() {
		lastRun = now
	}
	var savedRun sql.NullString
	err := store.q().QueryRowContext(ctx, `INSERT INTO report_schedules(guild_id, cadence, destination_channel_id, enabled, updated_at, last_run_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(guild_id, cadence, destination_channel_id) DO UPDATE SET enabled=excluded.enabled, updated_at=excluded.updated_at RETURNING id,last_run_at`, value.GuildID, value.Cadence, value.Destination, value.Enabled, formatTime(now), formatTime(lastRun)).Scan(&value.ID, &savedRun)
	if err != nil {
		return storage.ReportSchedule{}, fmt.Errorf("upsert report schedule: %w", err)
	}
	value.UpdatedAt = now
	if savedRun.Valid {
		value.LastRun, err = parseTime(savedRun.String)
		if err != nil {
			return storage.ReportSchedule{}, err
		}
	}
	return value, nil
}

func (store *Store) ReportSchedules(ctx context.Context, guildID uint64) ([]storage.ReportSchedule, error) {
	return store.ReportPage(ctx, guildID, 100, 0)
}

func (store *Store) ReportPage(ctx context.Context, guildID uint64, limit, offset int) ([]storage.ReportSchedule, error) {
	return store.reports(ctx, guildID, 0, limit, offset)
}

func (store *Store) reports(ctx context.Context, guildID uint64, id int64, limit, offset int) ([]storage.ReportSchedule, error) {
	rows, err := store.q().QueryContext(ctx, `SELECT id, guild_id, cadence, destination_channel_id, enabled, updated_at, last_run_at FROM report_schedules WHERE guild_id=? AND (?=0 OR id=?) ORDER BY id LIMIT ? OFFSET ?`, guildID, id, id, min(max(limit, 1), 100), max(offset, 0))
	if err != nil {
		return nil, fmt.Errorf("list report schedules: %w", err)
	}
	defer rows.Close()
	result := make([]storage.ReportSchedule, 0, 8)
	for rows.Next() {
		var value storage.ReportSchedule
		var updated string
		var lastRun sql.NullString
		if err := rows.Scan(&value.ID, &value.GuildID, &value.Cadence, &value.Destination, &value.Enabled, &updated, &lastRun); err != nil {
			return nil, err
		}
		value.UpdatedAt, err = parseTime(updated)
		if err == nil && lastRun.Valid {
			value.LastRun, err = parseTime(lastRun.String)
		}
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func (store *Store) MarkReportScheduleRun(ctx context.Context, id int64, guildID uint64, ranAt time.Time) error {
	result, err := store.q().ExecContext(ctx, `UPDATE report_schedules SET last_run_at=? WHERE id=? AND guild_id=?`, formatTime(ranAt.UTC()), id, guildID)
	if err != nil {
		return fmt.Errorf("mark report schedule run: %w", err)
	}
	return requireChanged(result)
}

func (store *Store) ReportSummary(ctx context.Context, guildID uint64, from, to time.Time) (storage.ReportSummary, error) {
	return store.ReportSummaryForScope(ctx, guildID, domain.FeederAll, from, to)
}

func (store *Store) ReportSummaryForScope(ctx context.Context, guildID uint64, feederScope domain.FeederID, from, to time.Time) (storage.ReportSummary, error) {
	if feederScope == "" {
		feederScope = domain.FeederAll
	}
	// Rollups are hour buckets. Report only complete buckets and make the
	// displayed range match the data that was actually queried.
	from = from.UTC().Truncate(time.Hour)
	to = to.UTC().Truncate(time.Hour)
	result := storage.ReportSummary{From: from, To: to}
	err := store.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(aircraft_observations), 0), COALESCE(SUM(messages), 0), COALESCE(SUM(emergency_observations), 0), COALESCE(SUM(emergency_events), 0), COALESCE(MAX(maximum_range), 0), COALESCE(MAX(peak_tracked), 0)
FROM report_rollups WHERE guild_id=? AND feeder_scope=? AND bucket_start>=? AND bucket_start<?`, guildID, feederScope, formatTime(from.UTC()), formatTime(to.UTC())).Scan(&result.AircraftObservations, &result.Messages, &result.EmergencyObservations, &result.EmergencyEvents, &result.MaximumRangeNM, &result.PeakTracked)
	if err != nil {
		return storage.ReportSummary{}, fmt.Errorf("report summary: %w", err)
	}
	var peakBucket sql.NullString
	var peakAircraft sql.NullInt64
	err = store.db.QueryRowContext(ctx, `SELECT bucket_start, peak_tracked FROM report_rollups
WHERE guild_id=? AND feeder_scope=? AND bucket_start>=? AND bucket_start<?
ORDER BY peak_tracked DESC, bucket_start ASC LIMIT 1`, guildID, feederScope, formatTime(from.UTC()), formatTime(to.UTC())).Scan(&peakBucket, &peakAircraft)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return storage.ReportSummary{}, fmt.Errorf("report peak hour: %w", err)
	}
	if peakBucket.Valid {
		result.PeakHour, err = parseTime(peakBucket.String)
		if err != nil {
			return storage.ReportSummary{}, err
		}
		result.PeakAircraft = peakAircraft.Int64
	}
	return result, nil
}

func (store *Store) UpsertMessageBinding(ctx context.Context, value storage.MessageBinding) error {
	now := value.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := store.db.ExecContext(ctx, `INSERT INTO message_bindings(guild_id, purpose, channel_id, message_id, updated_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(guild_id, purpose) DO UPDATE SET channel_id=excluded.channel_id, message_id=excluded.message_id, updated_at=excluded.updated_at`, value.GuildID, value.Purpose, value.ChannelID, value.MessageID, formatTime(now))
	return wrap("upsert message binding", err)
}

func (store *Store) DeleteMessageBinding(ctx context.Context, guildID uint64, purpose string) error {
	_, err := store.db.ExecContext(ctx, `DELETE FROM message_bindings WHERE guild_id=? AND purpose=?`, guildID, purpose)
	return wrap("delete message binding", err)
}

func (store *Store) DeleteMessageBindingByTarget(ctx context.Context, guildID, channelID, messageID uint64) error {
	_, err := store.db.ExecContext(ctx, `DELETE FROM message_bindings WHERE guild_id=? AND channel_id=? AND message_id=?`, guildID, channelID, messageID)
	return wrap("delete message binding by target", err)
}

func (store *Store) PlaneAlertReferenceCount(ctx context.Context) (int, error) {
	var count int
	err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM plane_alert_reference`).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count plane alert reference: %w", err)
	}
	return count, nil
}

func (store *Store) PlaneAlertCommitHash(ctx context.Context) (string, error) {
	var hash string
	err := store.db.QueryRowContext(ctx, `SELECT commit_hash FROM plane_alert_reference LIMIT 1`).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get plane alert commit hash: %w", err)
	}
	return hash, nil
}

func (store *Store) ReplacePlaneAlertReference(ctx context.Context, records []storage.PlaneAlertReference, commitHash string) error {
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin plane alert reference replace: %w", err)
	}
	if _, err := transaction.ExecContext(ctx, `DELETE FROM plane_alert_reference`); err != nil {
		_ = transaction.Rollback()
		return fmt.Errorf("clear plane alert reference: %w", err)
	}
	now := formatTime(time.Now().UTC())
	statement := `INSERT INTO plane_alert_reference(
		icao, registration, operator, aircraft_type, icao_type, flight_group, tag1, tag2, tag3, category, link,
		image_link_1, image_link_2, image_link_3, image_link_4, commit_hash, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	prepared, err := transaction.PrepareContext(ctx, statement)
	if err != nil {
		_ = transaction.Rollback()
		return fmt.Errorf("prepare plane alert reference insert: %w", err)
	}
	defer prepared.Close()
	for _, record := range records {
		hash := record.CommitHash
		if hash == "" {
			hash = commitHash
		}
		updated := now
		if !record.UpdatedAt.IsZero() {
			updated = formatTime(record.UpdatedAt.UTC())
		}
		if _, err := prepared.ExecContext(ctx,
			record.ICAO, record.Registration, record.Operator, record.AircraftType, record.ICAOType, record.FlightGroup,
			record.Tag1, record.Tag2, record.Tag3, record.Category, record.Link,
			record.ImageLink1, record.ImageLink2, record.ImageLink3, record.ImageLink4, hash, updated,
		); err != nil {
			_ = transaction.Rollback()
			return fmt.Errorf("insert plane alert reference: %w", err)
		}
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit plane alert reference replace: %w", err)
	}
	return nil
}

func (store *Store) PlaneAlertReferences(ctx context.Context) ([]storage.PlaneAlertReference, error) {
	rows, err := store.db.QueryContext(ctx, `SELECT icao, registration, operator, aircraft_type, icao_type, flight_group, tag1, tag2, tag3, category, link, image_link_1, image_link_2, image_link_3, image_link_4, commit_hash, updated_at FROM plane_alert_reference`)
	if err != nil {
		return nil, fmt.Errorf("list plane alert references: %w", err)
	}
	defer rows.Close()
	result := make([]storage.PlaneAlertReference, 0, 1024)
	for rows.Next() {
		var reference storage.PlaneAlertReference
		var updated string
		if err := rows.Scan(&reference.ICAO, &reference.Registration, &reference.Operator, &reference.AircraftType, &reference.ICAOType, &reference.FlightGroup, &reference.Tag1, &reference.Tag2, &reference.Tag3, &reference.Category, &reference.Link, &reference.ImageLink1, &reference.ImageLink2, &reference.ImageLink3, &reference.ImageLink4, &reference.CommitHash, &updated); err != nil {
			return nil, fmt.Errorf("scan plane alert reference: %w", err)
		}
		reference.UpdatedAt, err = parseTime(updated)
		if err != nil {
			return nil, err
		}
		result = append(result, reference)
	}
	return result, rows.Err()
}

func (store *Store) InterestingSeenICAOs(ctx context.Context, guildID uint64) ([]string, error) {
	rows, err := store.db.QueryContext(ctx, `SELECT icao FROM interesting_aircraft_seen WHERE guild_id=?`, guildID)
	if err != nil {
		return nil, fmt.Errorf("list interesting seen: %w", err)
	}
	defer rows.Close()
	result := make([]string, 0, 256)
	for rows.Next() {
		var icao string
		if err := rows.Scan(&icao); err != nil {
			return nil, fmt.Errorf("scan interesting seen: %w", err)
		}
		result = append(result, icao)
	}
	return result, rows.Err()
}

func (store *Store) UpsertInterestingSeen(ctx context.Context, value storage.InterestingSeen) error {
	seenAt := value.FirstSeenAt.UTC()
	if seenAt.IsZero() {
		seenAt = time.Now().UTC()
	}
	_, err := store.db.ExecContext(ctx, `INSERT INTO interesting_aircraft_seen(guild_id, icao, first_seen_at, callsign, flight_group) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(guild_id, icao) DO NOTHING`, value.GuildID, value.ICAO, formatTime(seenAt), value.Callsign, value.FlightGroup)
	return wrap("upsert interesting seen", err)
}

func (store *Store) MessageBinding(ctx context.Context, guildID uint64, purpose string) (storage.MessageBinding, bool, error) {
	var value storage.MessageBinding
	var updated string
	err := store.db.QueryRowContext(ctx, `SELECT guild_id, purpose, channel_id, message_id, updated_at FROM message_bindings WHERE guild_id=? AND purpose=?`, guildID, purpose).Scan(&value.GuildID, &value.Purpose, &value.ChannelID, &value.MessageID, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.MessageBinding{}, false, nil
	}
	if err != nil {
		return storage.MessageBinding{}, false, fmt.Errorf("get message binding: %w", err)
	}
	value.UpdatedAt, err = parseTime(updated)
	return value, err == nil, err
}

func (store *Store) CreateModerationCase(ctx context.Context, value storage.ModerationCase) (storage.ModerationCase, error) {
	now := value.CreatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	result, err := store.db.ExecContext(ctx, `INSERT INTO moderation_cases(guild_id, moderator_id, target_user_id, target_channel_id, target_message_id, target_message_created_at, action, reason, duration_seconds, delete_message_seconds, status, dm_status, error_code, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', 'not-attempted', '', ?)`, value.GuildID, value.ModeratorID, value.TargetUserID, nullableUint64(value.TargetChannelID), nullableUint64(value.TargetMessageID), nullableTime(value.TargetMessageCreatedAt), value.Action, strings.TrimSpace(value.Reason), int64(value.Duration/time.Second), int64(value.DeleteMessageDuration/time.Second), formatTime(now))
	if err != nil {
		return storage.ModerationCase{}, fmt.Errorf("create moderation case: %w", err)
	}
	value.ID, err = result.LastInsertId()
	if err != nil {
		return storage.ModerationCase{}, fmt.Errorf("moderation case ID: %w", err)
	}
	value.Status = "pending"
	value.DMStatus = "not-attempted"
	value.CreatedAt = now
	return value, nil
}

func (store *Store) CompleteModerationCase(ctx context.Context, id int64, guildID uint64, status, dmStatus, errorCode string, completedAt time.Time) error {
	completedAt = completedAt.UTC()
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin moderation completion: %w", err)
	}
	result, err := transaction.ExecContext(ctx, `UPDATE moderation_cases SET status=?, dm_status=?, error_code=?, completed_at=? WHERE id=? AND guild_id=? AND status='pending'`, status, dmStatus, truncateStorage(errorCode, 160), formatTime(completedAt), id, guildID)
	if err == nil {
		var changed int64
		changed, err = result.RowsAffected()
		if err == nil && changed == 0 {
			err = ErrNotFound
		}
	}
	if err == nil {
		_, err = transaction.ExecContext(ctx, `DELETE FROM moderation_log_outbox WHERE id=(
SELECT id FROM moderation_log_outbox ORDER BY CASE WHEN delivered_at IS NOT NULL THEN 0 ELSE 1 END, created_at, id LIMIT 1
) AND (SELECT COUNT(*) FROM moderation_log_outbox)>=10000`)
	}
	if err == nil {
		_, err = transaction.ExecContext(ctx, `INSERT INTO moderation_log_outbox(case_id, guild_id, attempts, next_attempt_at, delivered_at, last_error, created_at) VALUES (?, ?, 0, ?, NULL, '', ?)`, id, guildID, formatTime(completedAt), formatTime(completedAt))
	}
	if err != nil {
		_ = transaction.Rollback()
		return fmt.Errorf("complete moderation case: %w", err)
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit moderation completion: %w", err)
	}
	return nil
}

func (store *Store) ModerationCase(ctx context.Context, id int64, guildID uint64) (storage.ModerationCase, error) {
	row := store.db.QueryRowContext(ctx, moderationCaseSelect+` WHERE id=? AND guild_id=?`, id, guildID)
	value, err := scanModerationCase(row)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ModerationCase{}, ErrNotFound
	}
	if err != nil {
		return storage.ModerationCase{}, fmt.Errorf("get moderation case: %w", err)
	}
	return value, nil
}

func (store *Store) ModerationCases(ctx context.Context, guildID, targetUserID uint64, limit int) ([]storage.ModerationCase, error) {
	limit = min(max(limit, 1), 100)
	predicate := ` WHERE guild_id=?`
	arguments := []any{guildID}
	if targetUserID != 0 {
		predicate += ` AND target_user_id=?`
		arguments = append(arguments, targetUserID)
	}
	arguments = append(arguments, limit)
	rows, err := store.db.QueryContext(ctx, moderationCaseSelect+predicate+` ORDER BY created_at DESC, id DESC LIMIT ?`, arguments...)
	if err != nil {
		return nil, fmt.Errorf("list moderation cases: %w", err)
	}
	defer rows.Close()
	result := make([]storage.ModerationCase, 0, min(limit, 20))
	for rows.Next() {
		value, scanErr := scanModerationCase(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan moderation case: %w", scanErr)
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func (store *Store) PendingModerationLogs(ctx context.Context, now time.Time, limit int) ([]storage.ModerationLog, error) {
	limit = min(max(limit, 1), 100)
	rows, err := store.db.QueryContext(ctx, `SELECT o.id, o.attempts, o.next_attempt_at, o.created_at, `+moderationCaseColumns+`
FROM moderation_log_outbox o JOIN moderation_cases c ON c.id=o.case_id
WHERE o.delivered_at IS NULL AND o.next_attempt_at<=? ORDER BY o.next_attempt_at, o.id LIMIT ?`, formatTime(now.UTC()), limit)
	if err != nil {
		return nil, fmt.Errorf("list moderation log outbox: %w", err)
	}
	defer rows.Close()
	result := make([]storage.ModerationLog, 0, min(limit, 20))
	for rows.Next() {
		var value storage.ModerationLog
		var nextAttempt, created string
		var duration, deleteDuration int64
		var caseCreated string
		var targetChannel, targetMessage sql.NullInt64
		var targetCreated, completed sql.NullString
		if err := rows.Scan(&value.ID, &value.Attempts, &nextAttempt, &created, &value.Case.ID, &value.Case.GuildID, &value.Case.ModeratorID, &value.Case.TargetUserID, &targetChannel, &targetMessage, &targetCreated, &value.Case.Action, &value.Case.Reason, &duration, &deleteDuration, &value.Case.Status, &value.Case.DMStatus, &value.Case.ErrorCode, &caseCreated, &completed); err != nil {
			return nil, fmt.Errorf("scan moderation log: %w", err)
		}
		if targetChannel.Valid {
			value.Case.TargetChannelID = uint64(targetChannel.Int64)
		}
		if targetMessage.Valid {
			value.Case.TargetMessageID = uint64(targetMessage.Int64)
		}
		value.Case.Duration = time.Duration(duration) * time.Second
		value.Case.DeleteMessageDuration = time.Duration(deleteDuration) * time.Second
		if value.NextAttemptAt, err = parseTime(nextAttempt); err == nil {
			value.CreatedAt, err = parseTime(created)
		}
		if err == nil {
			value.Case.CreatedAt, err = parseTime(caseCreated)
		}
		if err == nil && targetCreated.Valid {
			value.Case.TargetMessageCreatedAt, err = parseTime(targetCreated.String)
		}
		if err == nil && completed.Valid {
			value.Case.CompletedAt, err = parseTime(completed.String)
		}
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func (store *Store) MarkModerationLogDelivered(ctx context.Context, id int64, deliveredAt time.Time) error {
	result, err := store.db.ExecContext(ctx, `UPDATE moderation_log_outbox SET delivered_at=?, last_error='' WHERE id=? AND delivered_at IS NULL`, formatTime(deliveredAt.UTC()), id)
	if err != nil {
		return fmt.Errorf("mark moderation log delivered: %w", err)
	}
	return requireChanged(result)
}

func (store *Store) MarkModerationLogFailed(ctx context.Context, id int64, lastError string, nextAttemptAt time.Time) error {
	result, err := store.db.ExecContext(ctx, `UPDATE moderation_log_outbox SET attempts=attempts+1, last_error=?, next_attempt_at=? WHERE id=? AND delivered_at IS NULL`, truncateStorage(lastError, 160), formatTime(nextAttemptAt.UTC()), id)
	if err != nil {
		return fmt.Errorf("mark moderation log failed: %w", err)
	}
	return requireChanged(result)
}

func (store *Store) PurgeModerationCases(ctx context.Context, before time.Time, limit int) (int64, error) {
	limit = min(max(limit, 1), 1000)
	result, err := store.db.ExecContext(ctx, `DELETE FROM moderation_cases WHERE id IN (SELECT id FROM moderation_cases WHERE created_at<? ORDER BY created_at LIMIT ?)`, formatTime(before.UTC()), limit)
	if err != nil {
		return 0, fmt.Errorf("purge moderation cases: %w", err)
	}
	return result.RowsAffected()
}

func (store *Store) ApplyBatch(ctx context.Context, events []storage.WriteEvent) error {
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin persistence batch: %w", err)
	}
	for _, event := range events {
		switch event.Kind {
		case storage.WriteAlertState:
			state := event.AlertState
			if state.FeederScope == "" {
				state.FeederScope = domain.FeederLocal
			}
			table := "alert_state"
			if state.RuleID <= 0 {
				table = "system_alert_state"
			}
			_, err = transaction.ExecContext(ctx, `INSERT INTO `+table+`(rule_id, feeder_scope, aircraft_icao, condition_fingerprint, last_fired_at, last_clear_at, consecutive_matches, active) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(rule_id, feeder_scope, aircraft_icao, condition_fingerprint) DO UPDATE SET last_fired_at=excluded.last_fired_at, last_clear_at=excluded.last_clear_at, consecutive_matches=excluded.consecutive_matches, active=excluded.active`, state.RuleID, state.FeederScope, state.AircraftICAO, state.ConditionFingerprint, nullableTime(state.LastFiredAt), nullableTime(state.LastClearAt), state.ConsecutiveMatches, state.Active)
		case storage.WriteFeederEvent:
			value := event.Feeder
			if value.FeederID == "" {
				value.FeederID = domain.FeederLocal
			}
			_, err = transaction.ExecContext(ctx, `INSERT INTO feeder_events(guild_id, feeder_id, kind, status, detail, occurred_at) VALUES (?, ?, ?, ?, ?, ?)`, value.GuildID, value.FeederID, value.Kind, value.Status, value.Detail, formatTime(value.Occurred.UTC()))
		case storage.WriteReportRollup:
			err = addReportRollup(ctx, transaction, event.Rollup)
		case storage.WriteInterestingSeen:
			value := event.Interesting
			seenAt := value.FirstSeenAt.UTC()
			if seenAt.IsZero() {
				seenAt = time.Now().UTC()
			}
			_, err = transaction.ExecContext(ctx, `INSERT INTO interesting_aircraft_seen(guild_id, icao, first_seen_at, callsign, flight_group) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(guild_id, icao) DO NOTHING`, value.GuildID, value.ICAO, formatTime(seenAt), value.Callsign, value.FlightGroup)
		case storage.WriteRouteSightings:
			if err = store.recordRouteSightingsTx(ctx, transaction, event.RouteBatch); err != nil {
				_ = transaction.Rollback()
				return err
			}
			continue
		default:
			err = fmt.Errorf("unsupported persistence event kind %d", event.Kind)
		}
		if err != nil {
			_ = transaction.Rollback()
			return fmt.Errorf("apply persistence batch: %w", err)
		}
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit persistence batch: %w", err)
	}
	return nil
}

func (store *Store) Checkpoint(ctx context.Context) error {
	_, err := store.db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`)
	return wrap("checkpoint WAL", err)
}

// Backup creates a transactionally consistent SQLite copy using VACUUM INTO.
// The destination must be a new absolute path controlled by the operator.
func (store *Store) Backup(ctx context.Context, destination string) error {
	if !filepath.IsAbs(destination) {
		return errors.New("SQLite backup path must be absolute")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return fmt.Errorf("create backup directory: %w", err)
	}
	// SQLite normally creates the destination using the process umask.
	// Stage with owner-only permissions and publish without replacing an existing file.
	staged, err := os.CreateTemp(filepath.Dir(destination), ".skyfeed-backup-*.db")
	if err != nil {
		return fmt.Errorf("create backup file: %w", err)
	}
	defer os.Remove(staged.Name())
	if err := staged.Close(); err != nil {
		return fmt.Errorf("close backup file: %w", err)
	}
	if _, err := store.db.ExecContext(ctx, "VACUUM INTO ?", staged.Name()); err != nil {
		return fmt.Errorf("backup SQLite: %w", err)
	}
	if err := os.Link(staged.Name(), destination); err != nil {
		return fmt.Errorf("publish backup: %w", err)
	}
	return nil
}

func validateBackup(ctx context.Context, path string) error {
	// Validate the exact standalone copy that will be activated, without WAL sidecars.
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	backup, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return fmt.Errorf("open backup: %w", err)
	}
	defer backup.Close()
	var integrity string
	if err := backup.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return fmt.Errorf("check backup integrity: %w", err)
	}
	if integrity != "ok" {
		return errors.New("backup failed SQLite integrity check")
	}
	// Both tables have been present since SkyFeed's first migration.
	var recognized bool
	err = backup.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = 1)
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = 'guild_settings')`).Scan(&recognized)
	if err != nil || !recognized {
		return errors.New("backup is not a SkyFeed database")
	}
	return nil
}

// Restore replaces a stopped database with a validated backup and preserves
// the former database beside it as a timestamped pre-restore copy.
func Restore(ctx context.Context, backupPath, databasePath string) (string, error) {
	if !filepath.IsAbs(backupPath) || !filepath.IsAbs(databasePath) {
		return "", errors.New("SQLite restore paths must be absolute")
	}
	if err := os.MkdirAll(filepath.Dir(databasePath), 0o700); err != nil {
		return "", err
	}
	temporary, err := os.CreateTemp(filepath.Dir(databasePath), ".skyfeed-restore-*.db")
	if err != nil {
		return "", fmt.Errorf("create restore file: %w", err)
	}
	temporaryPath := temporary.Name()
	cleanup := true
	defer func() {
		_ = temporary.Close()
		if cleanup {
			_ = os.Remove(temporaryPath)
		}
	}()
	source, err := os.Open(backupPath)
	if err != nil {
		return "", fmt.Errorf("read backup: %w", err)
	}
	if _, err := io.Copy(temporary, source); err != nil {
		_ = source.Close()
		return "", fmt.Errorf("copy backup: %w", err)
	}
	_ = source.Close()
	if err := temporary.Sync(); err != nil {
		return "", fmt.Errorf("sync restore: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return "", fmt.Errorf("close restore: %w", err)
	}
	if err := validateBackup(ctx, temporaryPath); err != nil {
		return "", err
	}
	preserved := ""
	preservedSidecars := make(map[string]string)
	if _, err := os.Stat(databasePath); err == nil {
		preserved = databasePath + ".pre-restore-" + time.Now().UTC().Format("20060102T150405.000000000Z")
		if err := os.Rename(databasePath, preserved); err != nil {
			return "", fmt.Errorf("preserve current database: %w", err)
		}
		for _, suffix := range []string{"-wal", "-shm"} {
			sidecar := databasePath + suffix
			preservedSidecar := preserved + suffix
			if err := os.Rename(sidecar, preservedSidecar); err == nil {
				preservedSidecars[preservedSidecar] = sidecar
			} else if !errors.Is(err, os.ErrNotExist) {
				_ = os.Rename(preserved, databasePath)
				for from, to := range preservedSidecars {
					_ = os.Rename(from, to)
				}
				return "", fmt.Errorf("preserve SQLite sidecar %s: %w", suffix, err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	} else {
		for _, suffix := range []string{"-wal", "-shm"} {
			if _, err := os.Lstat(databasePath + suffix); !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("cannot restore over orphaned SQLite sidecar %s", suffix)
			}
		}
	}
	if err := os.Rename(temporaryPath, databasePath); err != nil {
		if preserved != "" {
			_ = os.Rename(preserved, databasePath)
			for from, to := range preservedSidecars {
				_ = os.Rename(from, to)
			}
		}
		return "", fmt.Errorf("activate restored database: %w", err)
	}
	cleanup = false
	return preserved, nil
}

func wrap(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func requireChanged(result sql.Result) error {
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func formatTime(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }

func parseTime(value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse stored time: %w", err)
	}
	return parsed, nil
}

func nullableTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return formatTime(value)
}

func scanModerationCase(scanner rowScanner) (storage.ModerationCase, error) {
	var value storage.ModerationCase
	var duration, deleteDuration int64
	var created string
	var targetChannel, targetMessage sql.NullInt64
	var targetCreated, completed sql.NullString
	if err := scanner.Scan(&value.ID, &value.GuildID, &value.ModeratorID, &value.TargetUserID, &targetChannel, &targetMessage, &targetCreated, &value.Action, &value.Reason, &duration, &deleteDuration, &value.Status, &value.DMStatus, &value.ErrorCode, &created, &completed); err != nil {
		return storage.ModerationCase{}, err
	}
	if targetChannel.Valid {
		value.TargetChannelID = uint64(targetChannel.Int64)
	}
	if targetMessage.Valid {
		value.TargetMessageID = uint64(targetMessage.Int64)
	}
	value.Duration = time.Duration(duration) * time.Second
	value.DeleteMessageDuration = time.Duration(deleteDuration) * time.Second
	var err error
	value.CreatedAt, err = parseTime(created)
	if err == nil && targetCreated.Valid {
		value.TargetMessageCreatedAt, err = parseTime(targetCreated.String)
	}
	if err == nil && completed.Valid {
		value.CompletedAt, err = parseTime(completed.String)
	}
	return value, err
}

func nullableUint64(value uint64) any {
	if value == 0 {
		return nil
	}
	return value
}

func truncateStorage(value string, maximum int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= maximum {
		return value
	}
	return string(runes[:maximum])
}

var _ storage.Repository = (*Store)(nil)
var _ storage.BatchSink = (*Store)(nil)
