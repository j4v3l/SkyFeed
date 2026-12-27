package discord

import "testing"

func FuzzCommandFilters(f *testing.F) {
	f.Add("distance", 10)
	f.Add("altitude", -100)
	f.Add("unknown", 1_000_000)
	f.Fuzz(func(t *testing.T, ordering string, limit int) {
		if len(ordering) > 256 {
			t.Skip()
		}
		d, err := aircraftFilters(CommandRequest{Strings: map[string]string{"sort": ordering}, Ints: map[string]int{"limit": limit}})
		valid := validSort(ordering) && limit >= 1 && limit <= 25
		if valid != (err == nil) || (valid && (d.Sort != ordering || d.PageSize != limit)) {
			t.Fatalf("unexpected aircraft filters %+v, err=%v", d, err)
		}
		bounded := boundedInt(limit, 1, 25, 10)
		if bounded < 1 || bounded > 25 {
			t.Fatalf("limit escaped bounds: %d", bounded)
		}
	})
}
