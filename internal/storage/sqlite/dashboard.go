package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/j4v3l/SkyFeed/internal/storage"
)

func (store *Store) PersonalDashboard(ctx context.Context, guild, user uint64) (storage.Dashboard, bool, error) {
	var d storage.Dashboard
	err := store.db.QueryRowContext(ctx, `SELECT feeder_id,ordering,page_size,radius_nm,altitude_min,altitude_max,squawk
 FROM personal_dashboards WHERE guild_id=? AND user_id=?`, guild, user).Scan(&d.FeederID, &d.Sort, &d.PageSize, &d.RadiusNM, &d.MinFeet, &d.MaxFeet, &d.Squawk)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Dashboard{}, false, nil
	}
	if err != nil {
		return storage.Dashboard{}, false, fmt.Errorf("read personal dashboard: %w", err)
	}
	return d, true, nil
}

// SetPersonalDashboard replaces only this member's filters. A nil preference
// removes the row, leaving units, watches and shared message bindings alone.
func (store *Store) SetPersonalDashboard(ctx context.Context, guild, user uint64, d *storage.Dashboard) error {
	if d == nil {
		_, err := store.db.ExecContext(ctx, `DELETE FROM personal_dashboards WHERE guild_id=? AND user_id=?`, guild, user)
		return wrap("clear personal dashboard", err)
	}
	if !d.FeederID.Valid() {
		return errors.New("invalid dashboard feeder")
	}
	result, err := store.db.ExecContext(ctx, `INSERT INTO personal_dashboards(guild_id,user_id,feeder_id,ordering,page_size,radius_nm,altitude_min,altitude_max,squawk)
 SELECT ?,?,?,?,?,?,?,?,? WHERE ?='all' OR EXISTS(SELECT 1 FROM feeders WHERE guild_id=? AND id=? AND enabled=1)
 ON CONFLICT(guild_id,user_id) DO UPDATE SET feeder_id=excluded.feeder_id,ordering=excluded.ordering,
 page_size=excluded.page_size,radius_nm=excluded.radius_nm,altitude_min=excluded.altitude_min,altitude_max=excluded.altitude_max,squawk=excluded.squawk`,
		guild, user, d.FeederID, d.Sort, d.PageSize, d.RadiusNM, d.MinFeet, d.MaxFeet, d.Squawk, d.FeederID, guild, d.FeederID)
	if err != nil {
		return wrap("save personal dashboard", err)
	}
	return requireChanged(result)
}
