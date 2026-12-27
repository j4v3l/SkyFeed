package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/bits"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

type sqlExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func addReportRollup(ctx context.Context, db sqlExecutor, r storage.ReportRollup) error {
	if r.FeederScope == "" {
		r.FeederScope = domain.FeederAll
	}
	_, err := db.ExecContext(ctx, `INSERT INTO report_rollups(guild_id,feeder_scope,bucket_start,aircraft_observations,messages,
 emergency_observations,emergency_events,maximum_range,peak_tracked,sample_minutes) VALUES (?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(guild_id,feeder_scope,bucket_start) DO UPDATE SET
 aircraft_observations=aircraft_observations+excluded.aircraft_observations,
 messages=messages+excluded.messages, emergency_observations=emergency_observations+excluded.emergency_observations,
 emergency_events=emergency_events+excluded.emergency_events, maximum_range=MAX(maximum_range,excluded.maximum_range),
 peak_tracked=MAX(peak_tracked,excluded.peak_tracked), sample_minutes=sample_minutes | excluded.sample_minutes`,
		r.GuildID, r.FeederScope, formatTime(r.BucketStart.UTC().Truncate(time.Hour)), r.AircraftObservations, r.Messages,
		r.EmergencyObservations, r.EmergencyEvents, r.MaximumRange, r.PeakTracked, r.SampleMinutes)
	return wrap("add report rollup", err)
}

// CompareTraffic reads both adjacent windows from one consistent SQLite
// snapshot. At most 336 hourly rows are needed for a week-on-week comparison.
func (store *Store) CompareTraffic(ctx context.Context, guild uint64, scope domain.FeederID, end time.Time, period time.Duration) (storage.TrafficComparison, error) {
	if (period != time.Hour && period != 24*time.Hour && period != 7*24*time.Hour) || !end.Equal(end.Truncate(time.Hour)) || !scope.Valid() {
		return storage.TrafficComparison{}, errors.New("invalid traffic comparison window or scope")
	}
	end = end.UTC()
	mid := end.Add(-period)
	result := storage.TrafficComparison{
		Previous: storage.TrafficWindow{From: mid.Add(-period), To: mid},
		Recent:   storage.TrafficWindow{From: mid, To: end},
	}
	rows, err := store.db.QueryContext(ctx, `SELECT bucket_start,aircraft_observations,messages,peak_tracked,emergency_events,maximum_range,sample_minutes
 FROM report_rollups WHERE guild_id=? AND feeder_scope=? AND bucket_start>=? AND bucket_start<? ORDER BY bucket_start`, guild, scope, formatTime(result.Previous.From), formatTime(end))
	if err != nil {
		return storage.TrafficComparison{}, fmt.Errorf("compare traffic: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var bucket string
		var sightings, messages, peak, events int64
		var distance float64
		var minutes sql.NullInt64
		if err := rows.Scan(&bucket, &sightings, &messages, &peak, &events, &distance, &minutes); err != nil {
			return storage.TrafficComparison{}, err
		}
		at, err := parseTime(bucket)
		if err != nil {
			return storage.TrafficComparison{}, err
		}
		target := &result.Previous
		if !at.Before(mid) {
			target = &result.Recent
		}
		target.Observations += sightings
		target.Messages += messages
		target.PeakTracked = max(target.PeakTracked, peak)
		target.EmergencyEvents += events
		target.MaximumRangeNM = max(target.MaximumRangeNM, distance)
		if minutes.Valid {
			target.SampledMinutes += bits.OnesCount64(uint64(minutes.Int64))
		} else {
			target.LegacyHours++
		}
	}
	return result, rows.Err()
}
