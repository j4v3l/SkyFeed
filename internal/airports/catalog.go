// Package airports selects public airports without querying a location service.
// Only airport records leave this package. The receiver position is never cached.
package airports

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/csv"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/state"
)

const MaxDistanceNM = 100

//go:embed catalog.csv
var catalog []byte

type entry struct {
	airport domain.Airport
	key     string
}

var entries = sync.OnceValue(func() []entry {
	r := csv.NewReader(bytes.NewReader(catalog))
	r.FieldsPerRecord = 9
	records, err := r.ReadAll()
	if err != nil {
		panic("invalid embedded airport catalog")
	}
	values := make([]entry, 0, len(records))
	for _, row := range records {
		lat, e1 := strconv.ParseFloat(row[5], 64)
		lon, e2 := strconv.ParseFloat(row[6], 64)
		if e1 != nil || e2 != nil || !valid(lat, lon) {
			panic("invalid public airport location")
		}
		elevation, e := strconv.ParseFloat(row[7], 64)
		airport := domain.Airport{
			ICAO: row[0], IATA: row[1], CountryCode: row[2], Municipality: row[3], Name: row[4],
			Latitude: lat, Longitude: lon, HasPosition: true, ElevationFeet: elevation, HasElevation: e == nil,
			Attribution: "OurAirports",
		}
		values = append(values, entry{airport: airport, key: strings.ToUpper(strings.Join(row[:5], " ") + " " + row[8])})
	}
	return values
})

func valid(lat, lon float64) bool {
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 && (lat != 0 || lon != 0)
}

// Lookup accepts an exact ICAO or a unique three-letter IATA code.
func Lookup(code string) (domain.Airport, bool) {
	code = strings.ToUpper(strings.TrimSpace(code))
	var found domain.Airport
	switch len(code) {
	case 4:
		all := entries()
		i, ok := slices.BinarySearchFunc(all, code, func(e entry, k string) int { return strings.Compare(e.airport.ICAO, k) })
		if ok {
			return all[i].airport, true
		}
	case 3:
		for _, e := range entries() {
			if e.airport.IATA != code {
				continue
			}
			if found.ICAO != "" {
				return domain.Airport{}, false
			}
			found = e.airport
		}
	}
	return found, found.ICAO != ""
}

// Search ranks exact codes before code prefixes, then city and airport matches.
// Catalog keys include unaccented aliases while display names keep their spelling.
func Search(query string, limit int) []domain.Airport {
	q := strings.ToUpper(strings.TrimSpace(query))
	if q == "" || limit < 1 {
		return nil
	}
	limit = min(25, limit)
	result := make([]domain.Airport, 0, limit)
	for priority := 0; priority < 3; priority++ {
		for _, e := range entries() {
			a := e.airport
			rank := 2
			switch {
			case a.ICAO == q || a.IATA == q:
				rank = 0
			case strings.HasPrefix(a.ICAO, q) || strings.HasPrefix(a.IATA, q):
				rank = 1
			case !strings.Contains(e.key, q):
				continue
			}
			if rank == priority {
				result = append(result, a)
				if len(result) == limit {
					return result
				}
			}
		}
	}
	return result
}

// Nearest ignores absent fixes, out-of-range coordinates, Null Island and
// positions too far from a supported airport. Ties are resolved by ICAO.
func Nearest(receiver domain.Receiver) (domain.Airport, bool) {
	if !receiver.HasPosition || !valid(receiver.Latitude, receiver.Longitude) {
		return domain.Airport{}, false
	}
	best := float64(MaxDistanceNM)
	var selected domain.Airport
	for _, e := range entries() {
		a := e.airport
		if math.Abs(a.Latitude-receiver.Latitude) > 2 {
			continue
		}
		d, _ := state.DistanceBearing(receiver.Latitude, receiver.Longitude, a.Latitude, a.Longitude)
		if d < best || (d == best && selected.ICAO == "") {
			best, selected = d, a
		}
	}
	return selected, selected.ICAO != ""
}

// Alternatives returns other scheduled airports near a public reference.
// Distances are calculated only between airports in the embedded catalog.
func Alternatives(code string, limit int) []domain.Airport {
	center, ok := Lookup(code)
	if !ok || limit < 1 {
		return nil
	}
	type neighbor struct {
		airport  domain.Airport
		distance float64
	}
	var candidates []neighbor
	for _, e := range entries() {
		a := e.airport
		if a.ICAO == center.ICAO || math.Abs(a.Latitude-center.Latitude) > 3 {
			continue
		}
		d, _ := state.DistanceBearing(center.Latitude, center.Longitude, a.Latitude, a.Longitude)
		if d <= 150 {
			candidates = append(candidates, neighbor{a, d})
		}
	}
	slices.SortStableFunc(candidates, func(a, b neighbor) int { return cmp.Compare(a.distance, b.distance) })
	result := make([]domain.Airport, 0, min(limit, len(candidates)))
	for _, c := range candidates[:cap(result)] {
		result = append(result, c.airport)
	}
	return result
}
