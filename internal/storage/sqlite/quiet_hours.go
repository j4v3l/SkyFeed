package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/j4v3l/SkyFeed/internal/domain"
)

func (store *Store) SetQuietHours(ctx context.Context, guild, user uint64, schedule domain.QuietHours) error {
	if schedule.Location == nil {
		_, err := store.db.ExecContext(ctx, `DELETE FROM quiet_hours WHERE guild_id=? AND user_id=?`, guild, user)
		return wrap("clear quiet hours", err)
	}
	zone := schedule.Location.String()
	if _, err := domain.NewQuietHours(schedule.StartMinute, schedule.EndMinute, zone); err != nil {
		return err
	}
	_, err := store.db.ExecContext(ctx, `INSERT INTO quiet_hours(guild_id,user_id,start_minute,end_minute,timezone) VALUES (?,?,?,?,?)
ON CONFLICT(guild_id,user_id) DO UPDATE SET start_minute=excluded.start_minute,end_minute=excluded.end_minute,timezone=excluded.timezone`, guild, user, schedule.StartMinute, schedule.EndMinute, zone)
	return wrap("save quiet hours", err)
}

func (store *Store) QuietHours(ctx context.Context, guild, user uint64) (domain.QuietHours, error) {
	var start, end int
	var zone string
	err := store.db.QueryRowContext(ctx, `SELECT start_minute,end_minute,timezone FROM quiet_hours WHERE guild_id=? AND user_id=?`, guild, user).Scan(&start, &end, &zone)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.QuietHours{}, nil
	}
	if err != nil {
		return domain.QuietHours{}, wrap("read quiet hours", err)
	}
	return domain.NewQuietHours(start, end, zone)
}
