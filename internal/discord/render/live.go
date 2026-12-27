package render

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
)

// LiveBoard is the persistent public message. The detailed service diagnostics
// stay in /status, leaving room for traffic, weather and station activity here.
func LiveBoard(s *domain.Snapshot, airport domain.Airport, weather WeatherView, activity domain.AirportActivity, units domain.UnitSystem, now time.Time) discord.Embed {
	title := "Live radar"
	if airport.ICAO != "" {
		title += "  ·  " + PlainText(airport.ICAO)
	}
	if s == nil || s.FetchedAt.IsZero() {
		waiting := base(title, Muted, now).WithDescription("Waiting for the first aircraft update.")
		if airport.ICAO != "" {
			waiting.Fields = []discord.EmbedField{section("Airport weather", briefWeather(weather, units))}
			waiting.Footer = &discord.EmbedFooter{Text: strings.Join(uniqueStrings([]string{"Waiting for traffic", weather.Attribution, airport.Attribution}), "  ·  ")}
		}
		return BoundEmbed(waiting)
	}
	status := s.Health.Aircraft.Status
	window, live := s.LiveObservationWindow(now)
	if (status == domain.HealthHealthy || status == domain.HealthDegraded) && !live {
		status = domain.HealthStale
	}
	color := Radar
	state := "Live"
	switch status {
	case domain.HealthHealthy:
	case domain.HealthDegraded:
		state, color = "Limited coverage", Caution
	case domain.HealthStale:
		state, color = "Last known traffic", Caution
	case domain.HealthOffline:
		state, color = "Receiver offline", EmergencyColor
	default:
		state, color = "Waiting for data", Muted
	}
	grounded, flagged := 0, 0
	var calls []string
	for _, a := range s.Aircraft {
		if a.OnGround {
			grounded++
		}
		if live && a.Seen <= window && domain.EmergencyActive(a) {
			flagged++
			if len(calls) < 3 {
				calls = append(calls, InlineCode(firstNonEmpty(a.Callsign, a.Registration, a.ICAO)))
			}
		}
	}
	if flagged > 0 {
		color = EmergencyColor
	}
	header := fmt.Sprintf("%s **%s**  ·  %s", badge(status), state, RelativeTime(s.FetchedAt, "Awaiting update"))
	if airport.Municipality != "" {
		header = PlainText(airport.Municipality) + "  ·  " + header
	}
	count := len(s.Aircraft)
	summary := fmt.Sprintf("**%d aircraft**  ·  %d airborne  ·  %d on ground", count, count-grounded, grounded)
	if count == 0 {
		summary = "No aircraft in this snapshot."
	} else if !live {
		summary = fmt.Sprintf("Last snapshot included **%d aircraft**.", count)
	}
	card := base(title, color, s.FetchedAt).WithDescription(header + "\n" + summary)
	if flagged > 0 {
		if flagged > len(calls) {
			calls = append(calls, fmt.Sprintf("+%d more", flagged-len(calls)))
		}
		card.Fields = append(card.Fields, section("Emergency signals", strings.Join(calls, " · ")+"\nOpen `/emergency` for reported codes."))
	}
	if airport.ICAO != "" {
		card.Fields = append(card.Fields, section("Airport weather", briefWeather(weather, units)))
		if live && activity.Configured && strings.EqualFold(activity.AirportCode, airport.ICAO) {
			lines := []string{}
			for _, m := range activity.Movements[:min(2, len(activity.Movements))] {
				lines = append(lines, movementOneLine(m, units))
			}
			if len(lines) > 0 {
				card.Fields = append(card.Fields, section("Likely movements", strings.Join(lines, "\n")))
			}
		}
	}
	coverage := []string{}
	if len(s.Feeders) > 1 {
		active := 0
		for _, f := range s.Feeders {
			if f.Enabled && f.Health == domain.HealthHealthy {
				active++
			}
		}
		coverage = append(coverage, fmt.Sprintf("%d of %d feeders healthy", active, len(s.Feeders)))
	}
	if live && !s.Health.Stats.LastSuccess.IsZero() && (s.Health.Stats.Status == domain.HealthHealthy || s.Health.Stats.Status == domain.HealthDegraded) {
		coverage = append(coverage, fmt.Sprintf("%.1f messages/s", s.Statistics.MessageRate))
		if s.Statistics.MaxRangeNM > 0 {
			coverage = append(coverage, "Max range "+distance(s.Statistics.MaxRangeNM, units))
		}
	}
	if len(coverage) > 0 {
		card.Fields = append(card.Fields, section("Coverage", Facts(coverage...)))
	}
	sources := []string{liveSource(s)}
	if weather.Attribution != "" {
		sources = append(sources, weather.Attribution)
	}
	if airport.Attribution != "" {
		sources = append(sources, airport.Attribution)
	}
	card.Footer = &discord.EmbedFooter{Text: strings.Join(uniqueStrings(sources), "  ·  ")}
	return BoundEmbed(card)
}

func liveSource(s *domain.Snapshot) string {
	if s == nil {
		return "Awaiting receiver"
	}
	if s.ActiveProvider.Known() {
		return string(s.ActiveProvider)
	}
	providers := []string{}
	for _, a := range s.Aircraft {
		if a.Provider.Known() && !slices.Contains(providers, string(a.Provider)) {
			providers = append(providers, string(a.Provider))
		}
	}
	if len(providers) > 0 {
		return strings.Join(providers, " + ")
	}
	if s.FeederID == domain.FeederAll {
		return "Feeder network"
	}
	return "Source unavailable"
}

func briefWeather(w WeatherView, units domain.UnitSystem) string {
	if w.UpstreamFailed {
		return "Weather unavailable. Open Airport to retry."
	}
	if w.METARStatus != "available" {
		return "No current weather report for this airport."
	}
	u := unitsFor(units)
	conditions := []string{}
	if cat := strings.ToUpper(w.FlightCategory); cat != "" {
		label := map[string]string{"VFR": "Visual conditions", "MVFR": "Marginal visual conditions", "IFR": "Instrument conditions", "LIFR": "Low instrument conditions"}[cat]
		if label != "" {
			conditions = append(conditions, "**"+cat+"** · "+label)
		}
	}
	if w.HasTemperature {
		conditions = append(conditions, u.temperatureC(w.TemperatureC))
	}
	if len(conditions) == 0 {
		conditions = append(conditions, "Current observations")
	}
	lines := []string{strings.Join(conditions, "  ·  ")}
	if w.HasWind {
		wind := "Wind " + compass(float64(w.WindDirectionDegrees)) + " " + u.speedKts(float64(w.WindSpeedKts))
		if w.WindVariable {
			wind = "Variable wind " + u.speedKts(float64(w.WindSpeedKts))
		}
		if w.WindSpeedKts == 0 && w.WindGustKts == 0 {
			wind = "Calm wind"
		}
		if w.WindGustKts > 0 {
			wind += " · Gusts " + u.speedKts(float64(w.WindGustKts))
		}
		lines = append(lines, wind)
	}
	if w.HasVisibility {
		qualifier := ""
		if w.VisibilityAtLeast {
			qualifier = "at least "
		} else if w.VisibilityLessThan {
			qualifier = "less than "
		}
		lines = append(lines, "Visibility "+u.visibilitySM(w.VisibilitySM, qualifier))
	}
	if len(w.Conditions) > 0 {
		lines = append(lines, PlainText(strings.Join(w.Conditions, ", ")))
	}
	reported := []string{}
	if w.ReportingICAO != "" && !strings.EqualFold(w.ReportingICAO, w.RequestedICAO) {
		reported = append(reported, "From "+InlineCode(w.ReportingICAO))
	}
	if w.Stale {
		reported = append(reported, "Cached report")
	}
	if !w.ObservedAt.IsZero() {
		reported = append(reported, "Observed "+RelativeTime(w.ObservedAt, ""))
	}
	if len(reported) > 0 {
		lines = append(lines, strings.Join(reported, " · "))
	}
	return strings.Join(lines, "\n")
}

func flightFacts(a domain.Aircraft, units domain.UnitSystem) string {
	values := []string{}
	if a.HasAltitude || a.OnGround {
		values = append(values, altitudeWithUnits(a, units))
	}
	if a.HasGroundSpeed {
		values = append(values, groundSpeedWithUnits(a, units))
	}
	if a.HasVerticalRate && !a.OnGround {
		values = append(values, verticalRateWithUnits(a, units))
	}
	return strings.Join(values, "  ·  ")
}

// FlightChoice returns plain strings for Discord select menus, which do not
// render Markdown. Values are still checked against the original page.
func FlightChoice(a domain.Aircraft, units domain.UnitSystem) (string, string) {
	name := firstNonEmpty(a.Callsign, a.Registration, a.ICAO)
	if name != a.ICAO {
		name += "  ·  " + a.ICAO
	}
	facts := flightFacts(a, units)
	if facts == "" {
		facts = "Open flight details"
	}
	return Truncate(strings.Join(strings.Fields(name), " "), 96), Truncate(facts, 96)
}

// FlightRoute keeps raw aviation reports behind the airport picker.
func FlightRoute(route domain.Route, aircraft domain.Aircraft, origin, destination WeatherView, units domain.UnitSystem, now time.Time) discord.Embed {
	card := base("Route  ·  "+PlainText(firstNonEmpty(aircraft.Callsign, aircraft.Registration, aircraft.ICAO)), Scope, now)
	card.Description = "**" + routeText(route) + "**"
	if route.AirlineName != "" {
		card.Description += "  ·  " + PlainText(route.AirlineName)
	}
	if route.PlausibilityKnown && !route.Plausible {
		card.Color = Caution
		card.Description += "\nThis route may not match the flight’s position."
	} else {
		card.Description += "\nEstimated from the reported callsign."
	}
	sources := []string{}
	if aircraft.Provider.Known() {
		sources = append(sources, string(aircraft.Provider))
	}
	if route.Attribution != "" {
		sources = append(sources, PlainText(route.Attribution))
	} else if route.Source.Known() {
		sources = append(sources, string(route.Source))
	}
	add := func(label string, a domain.Airport, w WeatherView) {
		title := label + "  ·  " + airportLabel(a)
		if a.Municipality != "" {
			title += " · " + PlainText(a.Municipality)
		}
		detail := PlainText(a.Name)
		if w.METARStatus != "" {
			if detail != "" {
				detail += "\n"
			}
			detail += briefWeather(w, units)
			sources = append(sources, w.Attribution)
		}
		if detail == "" {
			detail = airportSummary(a)
		}
		card.Fields = append(card.Fields, section(title, detail))
	}
	add("Departure", route.Origin, origin)
	if route.Midpoint != nil {
		add("Via", *route.Midpoint, WeatherView{})
	}
	add("Arrival", route.Destination, destination)
	if attribution := strings.Join(uniqueStrings(sources), "  ·  "); attribution != "" {
		card.Footer = &discord.EmbedFooter{Text: attribution}
	}
	return BoundEmbed(card)
}

func emergencyLabel(a domain.Aircraft) string {
	if domain.EmergencySquawk(a.Squawk) {
		return a.Squawk + " · " + domain.SquawkMeaning(a.Squawk)
	}
	if value := strings.TrimSpace(a.Emergency); value != "" && !strings.EqualFold(value, "none") {
		return strings.ReplaceAll(value, "_", " ")
	}
	return "Emergency reported"
}

// WithFlightRoute adds a compact estimate only when both ends are known.
func WithFlightRoute(card discord.Embed, a domain.Aircraft, snapshot *domain.Snapshot, route domain.Route, now time.Time) discord.Embed {
	if route.Origin.ICAO == "" && route.Origin.IATA == "" || route.Destination.ICAO == "" && route.Destination.IATA == "" {
		return card
	}
	label := "Estimated route"
	if route.Stale {
		label = "Cached route"
	}
	if route.PlausibilityKnown && !route.Plausible {
		label = "Uncertain route"
	}
	card.Fields = append(card.Fields, section(label, routeText(route)))
	card.Footer = &discord.EmbedFooter{Text: aircraftProviderFooter(a, snapshot, nil, &route, now)}
	return BoundEmbed(card)
}

// WithAirportReference identifies the station's public reference without
// exposing the underlying receiver or a latitude/longitude pair.
func WithAirportReference(card discord.Embed, airport domain.Airport, automatic bool) discord.Embed {
	if airport.ICAO == "" && !automatic {
		return card
	}
	details := "Automatic selection is waiting for a usable location and a nearby airport."
	if airport.ICAO != "" {
		mode := "Fixed"
		if automatic {
			mode = "Automatic"
		}
		details = Facts(InlineCode(airport.ICAO), PlainText(airport.Municipality), mode+" selection")
	}
	card.Fields = append(card.Fields, section("Public airport", details))
	return BoundEmbed(card)
}

// CompactLiveBoard removes only optional detail. Keep signal warnings,
// freshness, weather, attribution and any future safety-critical sections.
func CompactLiveBoard(board discord.Embed) discord.Embed {
	board.Fields = slices.DeleteFunc(slices.Clone(board.Fields), func(f discord.EmbedField) bool {
		return f.Name == "Likely movements" || f.Name == "Coverage"
	})
	return board
}
