package track

import (
	"slices"
	"strings"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
)

const (
	maxCoverageSpans   = 12
	maxCoverageFeeders = 8
)

// CoverageSpan records a run of sampled aggregate snapshots with the same
// reporting feeders. It contains neither coordinates nor receiver addresses.
type CoverageSpan struct {
	From, Through        time.Time
	Feeders              []domain.FeederID
	Truncated, GapBefore bool
}

// The aggregate's SeenBy slices are already sorted. Never hold the shared
// backing array, which can cover every observation in a large snapshot.
func (r *record) observeCoverage(now time.Time, ids []domain.FeederID, missed bool, interval time.Duration) {
	if len(ids) == 0 {
		return
	}
	clipped := len(ids) > maxCoverageFeeders
	ids = ids[:min(len(ids), maxCoverageFeeders)]
	gap := false
	if n := len(r.coverage); n > 0 {
		last := &r.coverage[n-1]
		gap = missed || now.Sub(last.Through) > 3*interval
		if !gap && last.Truncated == clipped && slices.Equal(last.Feeders, ids) {
			last.Through = now
			return
		}
		if n == maxCoverageSpans {
			copy(r.coverage, r.coverage[1:])
			r.coverage = r.coverage[:n-1]
		}
	}
	r.coverage = append(r.coverage, CoverageSpan{From: now, Through: now, Feeders: slices.Clone(ids), GapBefore: gap, Truncated: clipped})
}

func (r *record) expireCoverage(cutoff time.Time) {
	expired := 0
	for expired < len(r.coverage) && r.coverage[expired].Through.Before(cutoff) {
		expired++
	}
	if expired > 0 {
		r.coverage = slices.Delete(r.coverage, 0, expired)
	}
	if len(r.coverage) > 0 && r.coverage[0].From.Before(cutoff) {
		r.coverage[0].From = cutoff
	}
}

func (store *Store) Coverage(icao string) []CoverageSpan {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.pruneLocked(store.clock().UTC())
	r := store.records[strings.ToUpper(strings.TrimSpace(icao))]
	if r == nil {
		return nil
	}
	result := slices.Clone(r.coverage)
	for i := range result {
		result[i].Feeders = slices.Clone(result[i].Feeders)
	}
	return result
}
