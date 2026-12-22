package track

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestPointHistoryMatchesChronologicalWindow(t *testing.T) {
	for _, limit := range []int{1, 9, 32, 33, 71, DefaultMaxPoints} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			var history pointHistory
			var want []Point
			now := time.Unix(1700000000, 0).UTC()
			for i := range 4*limit + 60 {
				now = now.Add(DefaultSampleInterval)
				// Include a partial expiry before the next growth, multiple wraps,
				// and removal of a whole wrapped buffer.
				if i == 28 || i == 2*limit || i == 3*limit+31 {
					cutoff := now.Add(-11 * DefaultSampleInterval)
					if i == 3*limit+31 {
						cutoff = now
					}
					before := len(want)
					for len(want) > 0 && want[0].At.Before(cutoff) {
						want = want[1:]
					}
					if changed := history.expire(cutoff); changed != (len(want) != before) {
						t.Fatal("incorrect expiry result")
					}
				}
				p := Point{At: now, DistanceNM: float64(i), AltitudeFeet: 1000 + i, HasAltitude: true}
				history.add(p, limit)
				want = append(want, p)
				if len(want) > limit {
					want = want[1:]
				}
				got := history.snapshot()
				if cap(history.slots) > limit || !slices.Equal(got, want) || history.latest() != now {
					t.Fatalf("iteration %d, count=%d cap=%d want=%d", i, history.count, cap(history.slots), len(want))
				}
				got[0].DistanceNM = -1
				if history.snapshot()[0].DistanceNM == -1 {
					t.Fatal("reader modified track")
				}
			}
			if !history.expire(now.Add(time.Second)) || history.count != 0 || len(history.snapshot()) != 0 {
				t.Fatal("full expiry failed")
			}
		})
	}
}
