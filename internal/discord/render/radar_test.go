package render

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/report"
)

func TestNorthUpRadarUsesAirportOffsetsOnly(t *testing.T) {
	t.Parallel()
	const step = mapRadius / 2
	points := []image.Point{image.Pt(cx, cy-step), image.Pt(cx+step, cy), image.Pt(cx, cy+step), image.Pt(cx-step, cy)}
	aircraft := []domain.Aircraft{
		{ICAO: "ABC001", HasTrack: true, TrackDegrees: 90},
		{ICAO: "ABC002", OnGround: true},
		{ICAO: "ABC003", HasTrack: true, TrackDegrees: 0, Squawk: "7700"},
		{ICAO: "ABC004"},
	}
	for i, p := range points {
		a := &aircraft[i]
		a.HasDistance, a.DistanceNM, a.BearingDegrees = true, 5, float64(i*90)
		if got := scopePoint(a.BearingDegrees, .5); got != p {
			t.Fatalf("bearing %.0f placed at %v, want %v", a.BearingDegrees, got, p)
		}
	}
	draw := func() []byte {
		t.Helper()
		data, err := RadarMap("KOKC", 10, aircraft, domain.UnitsAviation)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	data := draw()
	frame, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if frame.Bounds() != image.Rect(0, 0, mapWidth, mapHeight) {
		t.Fatal("unexpected canvas size")
	}
	check := func(p image.Point, want color.RGBA) {
		t.Helper()
		if got := color.RGBAModel.Convert(frame.At(p.X, p.Y)); got != want {
			t.Fatalf("pixel %v = %v, want %v", p, got, want)
		}
	}
	check(points[0].Add(image.Pt(15, 0)), radarTeal)
	check(points[1].Add(image.Pt(6, 6)), radarGround)
	check(points[2].Add(image.Pt(0, -15)), radarAlert)
	check(points[3], radarInk)
	check(points[3].Add(image.Pt(6, 0)), radarTeal)
	// No underlying absolute coordinate or invalid point can affect the image.
	aircraft[0].Latitude, aircraft[0].Longitude, aircraft[0].HasPosition = 1.234, 5.678, true
	aircraft[3].HasTrack, aircraft[3].TrackDegrees = true, math.NaN()
	aircraft = append(aircraft, domain.Aircraft{HasDistance: true, DistanceNM: 10.01}, domain.Aircraft{HasDistance: true, DistanceNM: 1, BearingDegrees: math.Inf(1)})
	if !bytes.Equal(draw(), data) {
		t.Fatal("raw position, invalid track or off-scope aircraft changed the plot")
	}
}

func TestRadarRingLabels(t *testing.T) {
	for _, tc := range []struct {
		radius float64
		units  domain.UnitSystem
		want   string
	}{
		{25, domain.UnitsAviation, "6.25 NM"}, {1, domain.UnitsAviation, "0.25 NM"},
		{100, domain.UnitsMetric, "46.3 KM"}, {10, domain.UnitsImperial, "2.88 MI"},
	} {
		if got := ringStep(tc.radius, tc.units); got != tc.want {
			t.Fatalf("ring step %s, want %s", got, tc.want)
		}
	}
}

func TestLiveBoardFreshnessAndAirport(t *testing.T) {
	now := time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)
	airport := domain.Airport{ICAO: "KOKC", Municipality: "Oklahoma City"}
	weather := WeatherView{RequestedICAO: "KOKC", ReportingICAO: "KTST", METARStatus: "available", FlightCategory: "VFR", Attribution: "Weather provider", ObservedAt: now.Add(-time.Minute)}
	activity := domain.AirportActivity{AirportCode: "KOKC", Configured: true, Movements: []domain.AirportMovement{{Phase: domain.MovementApproach, ICAO: "ABC001", Callsign: "SKY1", ObservedAt: now}}}
	s := &domain.Snapshot{FetchedAt: now, ActiveProvider: domain.ProviderReadsb, Aircraft: []domain.Aircraft{
		{ICAO: "ABC001", Callsign: "SKY1", Squawk: "7700", HasAltitude: true, AltitudeFeet: 5000, HasGroundSpeed: true, GroundSpeedKts: 180},
		{ICAO: "ABC002", OnGround: true},
	}}
	s.Health.Aircraft.Status = domain.HealthHealthy
	board := LiveBoard(s, airport, weather, activity, domain.UnitsAviation, now)
	if board.Color != EmergencyColor || !strings.Contains(board.Description, "1 airborne") || !strings.Contains(board.Description, "1 on ground") || !strings.Contains(fieldMap(board)["Emergency signals"], "SKY1") || !strings.Contains(fieldMap(board)["Airport weather"], "KTST") || !strings.Contains(fieldMap(board)["Likely movements"], "SKY1") {
		t.Fatalf("missing board facts: %+v", board)
	}
	compact := CompactLiveBoard(board)
	if compact.Description != board.Description || compact.Color != EmergencyColor ||
		fieldMap(compact)["Emergency signals"] != fieldMap(board)["Emergency signals"] ||
		fieldMap(compact)["Airport weather"] != fieldMap(board)["Airport weather"] ||
		fieldMap(compact)["Likely movements"] != "" || fieldMap(board)["Likely movements"] == "" {
		t.Fatal("compact layout lost important fields or changed the standard board")
	}
	leaders := FlightLeaders(s, report.SelectLiveLeaders(s, now), domain.UnitsAviation, now)
	if len(leaders.Fields) != 1 || leaders.Fields[0].Name != "In the air" {
		t.Fatal("a single aircraft was duplicated in the rankings")
	}
	activity.AirportCode = "KDEN"
	if other := LiveBoard(s, airport, weather, activity, domain.UnitsAviation, now); fieldMap(other)["Likely movements"] != "" {
		t.Fatal("other airport's movements leaked into the board")
	}
	activity.AirportCode = airport.ICAO
	for _, status := range []domain.HealthStatus{domain.HealthHealthy, domain.HealthStale, domain.HealthOffline} {
		s.Health.Aircraft.Status = status
		renderedAt := now
		if status == domain.HealthHealthy {
			renderedAt = now.Add(time.Minute)
		}
		board := LiveBoard(s, airport, weather, activity, domain.UnitsAviation, renderedAt)
		if strings.Contains(board.Description, "**Live**") || !strings.Contains(board.Description, "Last snapshot") || strings.Contains(embedFieldValues(board), "SKY1") {
			t.Fatalf("old data presented as live: %v", status)
		}
	}
	waiting := LiveBoard(nil, airport, weather, activity, domain.UnitsAviation, now)
	if !strings.Contains(waiting.Description, "Waiting") || !strings.Contains(fieldMap(waiting)["Airport weather"], "VFR") {
		t.Fatal("airport weather unavailable before first aircraft update")
	}
}
