package airports

import (
	"math"
	"testing"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/state"
)

func TestCatalogIsOrderedAndSearchable(t *testing.T) {
	previous := ""
	for _, e := range entries() {
		a := e.airport
		if a.ICAO <= previous || len(a.ICAO) != 4 || !a.HasPosition || a.Attribution == "" {
			t.Fatalf("bad entry %+v", a)
		}
		previous = a.ICAO
	}
	for _, key := range []string{"  lHr ", "egll", "Heathrow"} {
		result := Search(key, 50)
		if len(result) < 1 || len(result) > 25 || result[0].ICAO != "EGLL" {
			t.Fatalf("query %s: %v", key, result)
		}
	}
	if a, ok := Lookup(" jfk "); !ok || a.ICAO != "KJFK" {
		t.Fatal(a)
	}
	if matches := Search("a", 300); len(matches) != 25 {
		t.Fatal("search must respect the Discord cap")
	}
}

func TestNearestAirportRejectsInvalidOrRemoteFix(t *testing.T) {
	for _, r := range []domain.Receiver{{}, {HasPosition: true}, {HasPosition: true, Latitude: 120}, {HasPosition: true, Longitude: 181}, {HasPosition: true, Latitude: math.NaN()}, {HasPosition: true, Latitude: -88, Longitude: 160}} {
		if _, ok := Nearest(r); ok {
			t.Fatal("unexpected airport for invalid or remote position")
		}
	}
	for _, key := range []string{"EGLL", "KJFK", "NZAA", "RJTT"} {
		a, ok := Lookup(key)
		if !ok {
			t.Fatal(key)
		}
		got, ok := Nearest(domain.Receiver{HasPosition: true, Latitude: a.Latitude + 0.001, Longitude: a.Longitude - 0.001})
		if !ok || got != a {
			t.Fatalf("expected public record for %s", key)
		}
	}
}

func TestAlternativesAreLocalAndDeterministic(t *testing.T) {
	list := Alternatives("okc", 5)
	if len(list) == 0 || len(list) > 5 || len(Alternatives("x", 5)) != 0 || len(Alternatives("KOKC", 0)) != 0 {
		t.Fatal("unexpected nearby result count")
	}
	center, _ := Lookup("KOKC")
	last := 0.0
	for _, a := range list {
		d, _ := state.DistanceBearing(center.Latitude, center.Longitude, a.Latitude, a.Longitude)
		if d > 150 || d < last || a.ICAO == "KOKC" {
			t.Fatalf("invalid alternative %s", a.ICAO)
		}
		last = d
	}
}

func TestSearchMatchesUnaccentedCityWithoutChangingName(t *testing.T) {
	for _, query := range []string{"sao paulo", "São Paulo"} {
		found := false
		for _, a := range Search(query, 25) {
			if a.ICAO == "SBGR" && a.Municipality == "São Paulo" {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing Guarulhos for %s", query)
		}
	}
}
