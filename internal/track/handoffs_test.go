package track

import (
	"errors"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"testing"
	"time"
)

func TestCoverageTracksChangesAndGapsWithoutPosition(t *testing.T) {
	start := time.Now().UTC()
	now := start
	store := NewStore()
	store.clock = func() time.Time { return now }
	observe := func(ids ...domain.FeederID) {
		snap := &domain.Snapshot{PublishedAt: now}
		if len(ids) > 0 {
			snap.Aircraft = []domain.Aircraft{{ICAO: "ABC123", SeenBy: ids}}
		}
		store.Observe(snap)
		now = now.Add(DefaultSampleInterval)
	}
	ids := []domain.FeederID{"east"}
	observe(ids...)
	ids[0] = "alien"
	observe("east")
	observe("east", "west")
	observe()
	observe("west")
	spans := store.Coverage("abc123")
	if len(spans) != 3 || spans[0].Feeders[0] != "east" || !spans[0].Through.Equal(start.Add(DefaultSampleInterval)) || len(spans[1].Feeders) != 2 || spans[1].GapBefore || !spans[2].GapBefore {
		t.Fatalf("coverage=%+v", spans)
	}
	spans[0].Feeders[0] = "changed"
	if store.Coverage("abc123")[0].Feeders[0] != "east" {
		t.Fatal("reader modified history")
	}
	if _, err := store.Summary("ABC123"); !errors.Is(err, ErrNotFound) {
		t.Fatal("invented positions for coverage-only aircraft")
	}
	now = now.Add(time.Minute)
	observe("west")
	if spans := store.Coverage("ABC123"); len(spans) != 4 || !spans[3].GapBefore {
		t.Fatal("lost gap when all receivers silent")
	}
	now = now.Add(DefaultRetention)
	if got := store.Coverage("ABC123"); len(got) != 0 {
		t.Fatal("coverage retained after expiry")
	}
}

func TestCoverageLimitsSpansAndFeederIDs(t *testing.T) {
	s := NewStore()
	now := time.Now().UTC()
	s.clock = func() time.Time { return now }
	for i := range maxCoverageSpans + 5 {
		ids := []domain.FeederID{"one"}
		if i%2 == 0 {
			ids = append(ids, "two", "three", "four", "five", "six", "seven", "eight", "nine")
		}
		s.Observe(&domain.Snapshot{PublishedAt: now, Aircraft: []domain.Aircraft{{ICAO: "ABC123", SeenBy: ids}}})
		now = now.Add(DefaultSampleInterval)
	}
	spans := s.Coverage("ABC123")
	if len(spans) != maxCoverageSpans || len(spans[len(spans)-1].Feeders) != maxCoverageFeeders || !spans[len(spans)-1].Truncated {
		t.Fatalf("%+v", spans)
	}
}
