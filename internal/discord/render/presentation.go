package render

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/privacy"
	"github.com/j4v3l/SkyFeed/internal/storage"
	trackdata "github.com/j4v3l/SkyFeed/internal/track"
)

const (
	Radar          = 0x20C9A4
	Scope          = 0x4CA7FF
	Caution        = 0xFFB457
	EmergencyColor = 0xFF637A
	Muted          = 0x6B7280

	footer = "SkyFeed  •  Flight tracker"
)

func SafeMessage(embed discord.Embed, ephemeral bool) discord.MessageCreate {
	mentions := discord.AllowedMentions{}
	return discord.NewMessageCreate().WithEmbeds(BoundEmbed(embed)).WithEphemeral(ephemeral).WithAllowedMentions(&mentions)
}

func InterestingAlertMessage(alert domain.Alert, ephemeral bool) discord.MessageCreate {
	return InterestingAlertMessageWithUnits(alert, domain.DefaultUnitSystem, ephemeral)
}

func InterestingAlertMessageWithUnits(alert domain.Alert, units domain.UnitSystem, ephemeral bool) discord.MessageCreate {
	message := SafeMessage(InterestingAlertWithUnits(alert, units), ephemeral)
	if link, ok := SafeHTTPSURL(alert.InterestingLink); ok {
		message = message.AddActionRow(discord.NewLinkButton(referenceLinkLabel(link), link))
	}
	return message
}

func Status(snapshot *domain.Snapshot, uptime time.Duration, now time.Time, enrichmentEnabled bool) discord.Embed {
	return StatusWithUnits(snapshot, uptime, now, enrichmentEnabled, domain.DefaultUnitSystem)
}

func StatusWithUnits(snapshot *domain.Snapshot, uptime time.Duration, now time.Time, enrichmentEnabled bool, units domain.UnitSystem) discord.Embed {
	if snapshot == nil {
		return base("Status", Muted, now).WithDescription("⚪ **UNKNOWN** — waiting for the first receiver payload.")
	}
	status, color := overallHealth(snapshot.Health)
	description := fmt.Sprintf("%s **%s**\nWaiting for the first aircraft update.", badge(status), strings.ToUpper(string(status)))
	if !snapshot.FetchedAt.IsZero() {
		description = fmt.Sprintf("%s **%s**\nLive state updated %s.", badge(status), strings.ToUpper(string(status)), RelativeTime(snapshot.FetchedAt, "recently"))
	}
	enrichmentStatus := "off"
	if enrichmentEnabled {
		enrichmentStatus = "on"
	}
	traffic := []string{}
	if !snapshot.FetchedAt.IsZero() || !snapshot.Health.Aircraft.LastSuccess.IsZero() {
		traffic = append(traffic, fmt.Sprintf("%d aircraft", len(snapshot.Aircraft)))
	}
	if !snapshot.Health.Stats.LastSuccess.IsZero() {
		traffic = append(traffic, fmt.Sprintf("%.1f msg/s", snapshot.Statistics.MessageRate), "Max range "+distance(snapshot.Statistics.MaxRangeNM, units))
	}
	activeProvider := "Unknown"
	if snapshot.FeederID == domain.FeederAll && len(snapshot.Feeders) > 0 {
		if len(snapshot.Feeders) == 1 {
			activeProvider = "Local view · 1 feeder"
		} else {
			activeProvider = fmt.Sprintf("Community aggregate · %d feeders", len(snapshot.Feeders))
		}
	} else if snapshot.ActiveProvider.Known() {
		activeProvider = string(snapshot.ActiveProvider)
	}
	providerAge := ""
	if snapshot.FeederID == domain.FeederAll && len(snapshot.Feeders) > 0 {
		providerAge = liveSource(snapshot)
	} else if !snapshot.ProviderChangedAt.IsZero() {
		age := now.Sub(snapshot.ProviderChangedAt)
		if age < 0 {
			age = 0
		}
		providerAge = "Active for " + conciseDuration(age)
	}
	// Full-width section fields stay labeled on mobile; avoid many tiny inline columns.
	embed := base("Status", color, snapshot.PublishedAt).WithDescription(description)
	embed.Fields = []discord.EmbedField{
		section("📡 Live traffic", Facts(traffic...)),
		section("Data source", Facts(PlainText(activeProvider), providerAge)),
		section("Signal health", healthLines(snapshot.Health)),
		section("Service", Facts("Online for "+conciseDuration(uptime), "Metadata lookup "+enrichmentStatus)),
	}
	if overview := feederOverview(snapshot.Feeders); overview != "" {
		embed.Fields = append(embed.Fields, section("Community coverage", overview))
	}
	embed.Footer = &discord.EmbedFooter{Text: providerFooter(snapshot, nil, nil, now)}
	return BoundEmbed(embed)
}

func feederOverview(feeders []domain.FeederSummary) string {
	if len(feeders) == 0 {
		return ""
	}
	healthy, attention, offline, disabled := 0, 0, 0, 0
	areas := make(map[string]int)
	for _, feeder := range feeders {
		if !feeder.Enabled {
			disabled++
			continue
		}
		switch feeder.Health {
		case domain.HealthHealthy:
			healthy++
		case domain.HealthOffline:
			offline++
		default:
			attention++
		}
		if area := strings.TrimSpace(feeder.PublicArea); area != "" {
			areas[PlainText(area)]++
		}
	}
	areaNames := make([]string, 0, len(areas))
	for area, count := range areas {
		if count > 1 {
			area += fmt.Sprintf(" ×%d", count)
		}
		areaNames = append(areaNames, area)
	}
	sort.Strings(areaNames)
	coverage := "No public areas configured"
	if len(areaNames) > 0 {
		coverage = strings.Join(areaNames, " · ")
	}
	counts := []string{fmt.Sprintf("🟢 %d healthy", healthy)}
	if attention == 1 {
		counts = append(counts, "🟡 1 needs attention")
	} else if attention > 1 {
		counts = append(counts, fmt.Sprintf("🟡 %d need attention", attention))
	}
	if offline > 0 {
		counts = append(counts, fmt.Sprintf("🔴 %d offline", offline))
	}
	if disabled > 0 {
		counts = append(counts, fmt.Sprintf("⚪ %d paused", disabled))
	}
	return Truncate(Facts(counts...)+"\n**Areas** "+coverage, 1000)
}

func Feeder(snapshot *domain.Snapshot, now time.Time) discord.Embed {
	return FeederWithUnits(snapshot, now, domain.DefaultUnitSystem)
}

func FeederWithUnits(snapshot *domain.Snapshot, now time.Time, units domain.UnitSystem) discord.Embed {
	if snapshot == nil {
		return base("Feeder", Muted, now).WithDescription("⚪ **UNKNOWN** — waiting for receiver diagnostics.")
	}
	status, color := overallHealth(snapshot.Health)
	activeProvider := "unknown"
	if snapshot.ActiveProvider.Known() {
		activeProvider = string(snapshot.ActiveProvider)
	}
	embed := base("Feeder", color, snapshot.PublishedAt).
		WithDescription(fmt.Sprintf("%s **%s** — active aircraft provider `%s`.", badge(status), strings.ToUpper(string(status)), PlainText(activeProvider)))
	positionState := "Unavailable"
	receiverAvailable := !snapshot.Health.Receiver.LastSuccess.IsZero()
	statsAvailable := !snapshot.Health.Stats.LastSuccess.IsZero()
	if receiverAvailable && snapshot.Receiver.HasPosition {
		positionState = "Configured"
	}
	refresh := "Unavailable"
	if receiverAvailable && snapshot.Receiver.Refresh > 0 {
		refresh = conciseDuration(snapshot.Receiver.Refresh)
	}
	window := "Unavailable"
	if statsAvailable && !snapshot.Statistics.WindowStart.IsZero() && !snapshot.Statistics.WindowEnd.IsZero() {
		window = fmt.Sprintf("<t:%d:T>–<t:%d:T>", snapshot.Statistics.WindowStart.Unix(), snapshot.Statistics.WindowEnd.Unix())
	}
	receiverVersion, messages, tracks, maximumRange := "Version unavailable", "Unavailable", "Unavailable", "Unavailable"
	if receiverAvailable {
		receiverVersion = valueOr(snapshot.Receiver.Version, "Version unavailable")
	}
	if statsAvailable {
		messages = fmt.Sprintf("%d", snapshot.Statistics.Messages)
		tracks = fmt.Sprintf("%d", snapshot.Statistics.TrackedAircraft)
		maximumRange = distance(snapshot.Statistics.MaxRangeNM, units)
	}
	providerField := "Unknown"
	if snapshot.ActiveProvider.Known() {
		providerField = string(snapshot.ActiveProvider)
	}
	embed.Fields = []discord.EmbedField{
		section("📻 Receiver", Facts(PlainText(receiverVersion), "Refresh "+refresh, "Position "+positionState)),
		section("📊 Statistics", Facts(window, messages+" messages", tracks+" tracks", "Max range "+maximumRange)),
		section("🛰️ Provider", "`"+PlainText(providerField)+"`"),
		section("🩺 JSON sources", fmt.Sprintf("**Aircraft** %s\n**Receiver** %s\n**Statistics** %s", sourceLabel(snapshot.Health.Aircraft), sourceLabel(snapshot.Health.Receiver), sourceLabel(snapshot.Health.Stats))),
	}
	embed.Footer = &discord.EmbedFooter{Text: providerFooter(snapshot, nil, nil, now)}
	return BoundEmbed(embed)
}

func WithAirportUpdate(embed discord.Embed, airportCode string, weather WeatherView, activity domain.AirportActivity, units domain.UnitSystem, now time.Time) discord.Embed {
	code := PlainText(valueOr(airportCode, "Local airport"))
	embed.Fields = append(embed.Fields,
		section("🌤️ "+code+" weather", weatherSummary(weather, now, units)),
		section("✈️ "+code+" movements", activitySummary(activity, units, now)),
	)
	return BoundEmbed(embed)
}

func WithAirportWeather(embed discord.Embed, airportCode string, weather WeatherView, units domain.UnitSystem, now time.Time) discord.Embed {
	code := PlainText(valueOr(airportCode, "Local airport"))
	embed.Fields = append(embed.Fields, section("🌤️ "+code+" weather", weatherSummary(weather, now, units)))
	return BoundEmbed(embed)
}

func WithCommunityActivity(embed discord.Embed, views []CommunityActivityView, now time.Time) discord.Embed {
	lines := make([]string, 0, min(len(views), 8))
	for _, view := range views {
		if !view.Activity.Configured {
			continue
		}
		landings, departures, approaches := 0, 0, 0
		for _, movement := range view.Activity.Movements {
			switch movement.Phase {
			case domain.MovementLanded:
				landings++
			case domain.MovementDeparture:
				departures++
			case domain.MovementApproach:
				approaches++
			}
		}
		label := PlainText(firstNonEmpty(view.Area, view.Airport, "Approved area"))
		if airport := strings.ToUpper(strings.TrimSpace(view.Airport)); airport != "" && !strings.EqualFold(label, airport) {
			label += " (`" + PlainText(airport) + "`)"
		}
		trend := "quiet right now"
		if landings+departures+approaches > 0 {
			trend = fmt.Sprintf("%d likely landing · %d likely departure · %d approach trend", landings, departures, approaches)
		}
		lines = append(lines, "**"+label+"** — "+trend)
		if len(lines) == 8 {
			break
		}
	}
	if len(lines) == 0 {
		return embed
	}
	embed.Fields = append(embed.Fields, section("✈️ Activity by area", strings.Join(lines, "\n")))
	return BoundEmbed(embed)
}

func ModerationCase(value storage.ModerationCase) discord.Embed {
	color := Radar
	if value.Status == "failed" {
		color = EmergencyColor
	} else if value.Status == "pending" {
		color = Caution
	}
	embed := base(fmt.Sprintf("Moderation case %d", value.ID), color, value.CreatedAt).
		WithDescription(fmt.Sprintf("%s **%s**\n%s", moderationStatusIcon(value.Status), strings.ToUpper(value.Status), PlainText(strings.ToUpper(value.Action))))
	embed.Fields = []discord.EmbedField{
		section("👤 People", Facts(fmt.Sprintf("**Target** `%d`", value.TargetUserID), fmt.Sprintf("**Moderator** `%d`", value.ModeratorID))),
		section("🕒 Timing", Facts(labeledMarkup("Created", RelativeTime(value.CreatedAt, "Unknown")), labeledMarkup("Completed", RelativeTime(value.CompletedAt, "Pending")))),
		section("📝 Reason", Truncate(PlainText(value.Reason), 400)),
		section("📨 Delivery", Labeled("Direct message", value.DMStatus)),
	}
	if value.TargetChannelID != 0 && value.TargetMessageID != 0 {
		embed.Fields = append(embed.Fields, section("🧹 Deleted message", Facts(
			fmt.Sprintf("**Channel** <#%d>", value.TargetChannelID),
			fmt.Sprintf("**Message ID** `%d`", value.TargetMessageID),
			labeledMarkup("Originally sent", RelativeTime(value.TargetMessageCreatedAt, "Unknown")),
		)))
	}
	if value.Duration > 0 {
		embed.Fields = append(embed.Fields, section("⏱️ Duration", conciseDuration(value.Duration)))
	}
	if value.DeleteMessageDuration > 0 {
		embed.Fields = append(embed.Fields, section("🧹 Message deletion", conciseDuration(value.DeleteMessageDuration)))
	}
	if value.ErrorCode != "" {
		embed.Fields = append(embed.Fields, section("⚠️ Failure class", PlainText(value.ErrorCode)))
	}
	if !value.CompletedAt.IsZero() {
		embed.Timestamp = &value.CompletedAt
	}
	return BoundEmbed(embed)
}

func Aircraft(aircraft domain.Aircraft, snapshot *domain.Snapshot, now time.Time) discord.Embed {
	return AircraftWithEnrichment(aircraft, snapshot, nil, nil, now)
}

func AircraftSummary(aircraft domain.Aircraft, snapshot *domain.Snapshot, units domain.UnitSystem, now time.Time) discord.Embed {
	color := Scope
	identity := firstNonEmpty(aircraft.Callsign, aircraft.Registration, aircraft.ICAO)
	info := []string{InlineCode(aircraft.ICAO)}
	if aircraft.Registration != "" && aircraft.Registration != identity {
		info = append(info, PlainText(aircraft.Registration))
	}
	if aircraft.AircraftType != "" {
		info = append(info, PlainText(aircraft.AircraftType))
	}
	if domain.EmergencyActive(aircraft) {
		color = EmergencyColor
	}
	embed := base("Aircraft  ·  "+PlainText(identity), color, now).WithDescription(strings.Join(info, "  ·  "))
	observation := now
	if snapshot != nil && !snapshot.FetchedAt.IsZero() {
		observation = snapshot.FetchedAt
	}
	observation = observation.Add(-max(aircraft.Seen, 0))
	if color == EmergencyColor {
		detail := emergencyLabel(aircraft)
		embed.Fields = append(embed.Fields, section("Emergency signal", PlainText(detail)))
	}
	facts := flightFacts(aircraft, units)
	if facts != "" {
		embed.Fields = append(embed.Fields, section("Flight data", facts))
	}
	navigation := []string{}
	if aircraft.HasDistance {
		navigation = append(navigation, positionWithUnits(aircraft, units))
	}
	if aircraft.HasTrack {
		navigation = append(navigation, "Track "+trackWithCompass(aircraft))
	}
	if len(navigation) > 0 {
		label := "Track"
		if aircraft.HasDistance {
			label = "Range from feeder"
			if aircraft.HasTrack {
				label += " & track"
			}
		}
		embed.Fields = append(embed.Fields, section(label, Facts(navigation...)))
	}
	reception := []string{"Last seen " + RelativeTime(observation, "recently")}
	if now.Sub(observation) > 15*time.Second {
		reception = append(reception, "Stale signal")
	}
	if aircraft.Squawk != "" {
		reception = append(reception, "Squawk "+InlineCode(aircraft.Squawk))
	}
	if len(aircraft.SeenBy) > 1 {
		reception = append(reception, fmt.Sprintf("%d feeders", len(aircraft.SeenBy)))
	}
	embed.Fields = append(embed.Fields, section("Signal", Facts(reception...)))
	embed.Footer = &discord.EmbedFooter{Text: aircraftProviderFooter(aircraft, snapshot, nil, nil, now)}
	return BoundEmbed(embed)
}

func Route(route domain.Route, aircraft domain.Aircraft, originMETAR, destinationMETAR string, now time.Time) discord.Embed {
	identity := firstNonEmpty(aircraft.Callsign, aircraft.Registration, aircraft.ICAO)
	embed := base("Route • "+PlainText(identity), Scope, now)
	embed.Description = "**" + routeText(route) + "**"
	fields := []discord.EmbedField{
		section("Flight", fmt.Sprintf("`%s` · %s", PlainText(valueOr(route.Callsign, aircraft.Callsign)), PlainText(valueOr(aircraft.ICAO, "icao unknown")))),
	}
	if route.Midpoint != nil {
		fields = append(fields, section("Midpoint", airportSummary(*route.Midpoint)))
	}
	if route.PlausibilityKnown {
		plausibility := "Questionable"
		if route.Plausible {
			plausibility = "Plausible"
		}
		fields = append(fields, section("Plausibility", plausibility))
	}
	if route.AirlineName != "" || route.AirlineICAO != "" {
		fields = append(fields, section("Airline", PlainText(strings.TrimSpace(route.AirlineName+" "+route.AirlineICAO))))
	}
	if originMETAR != "" {
		fields = append(fields, section("Origin METAR", Truncate(PlainText(originMETAR), 900)))
	}
	if destinationMETAR != "" {
		fields = append(fields, section("Destination METAR", Truncate(PlainText(destinationMETAR), 900)))
	}
	embed.Fields = fields
	footerParts := []string{aircraftProviderFooter(aircraft, nil, nil, &route, now)}
	if originMETAR != "" || destinationMETAR != "" {
		footerParts = append(footerParts, "weather aviationweather.gov")
	}
	embed.Footer = &discord.EmbedFooter{Text: Truncate(strings.Join(uniqueStrings(footerParts), " • "), 2048)}
	return BoundEmbed(embed)
}

func Airport(airport domain.Airport, now time.Time) discord.Embed {
	return AirportWithWeather(airport, "", "", now)
}

func AirportWithWeather(airport domain.Airport, metar, taf string, now time.Time) discord.Embed {
	view := WeatherView{METAR: metar, TAF: taf, METARStatus: "not-found", TAFStatus: "not-found"}
	if metar != "" {
		view.METARStatus = "available"
	}
	if taf != "" {
		view.TAFStatus = "available"
	}
	return AirportWithWeatherView(airport, view, true, now)
}

type WeatherView struct {
	RequestedICAO        string
	ReportingICAO        string
	StationStatus        string
	StationDistanceNM    float64
	HasStationDistance   bool
	METAR                string
	TAF                  string
	FlightCategory       string
	METARStatus          string
	TAFStatus            string
	ObservedAt           time.Time
	FetchedAt            time.Time
	Stale                bool
	UpstreamFailed       bool
	Attribution          string
	WindDirectionDegrees int
	WindVariable         bool
	WindSpeedKts         int
	WindGustKts          int
	HasWind              bool
	VisibilitySM         float64
	VisibilityAtLeast    bool
	VisibilityLessThan   bool
	HasVisibility        bool
	TemperatureC         int
	DewpointC            int
	HasTemperature       bool
	HasDewpoint          bool
	AltimeterInHg        float64
	HasAltimeter         bool
	Clouds               []WeatherCloudView
	Conditions           []string
}

type WeatherCloudView struct {
	Cover    string
	BaseFeet int
	HasBase  bool
}

type CommunityActivityView struct {
	Area     string
	Airport  string
	Activity domain.AirportActivity
}

func AirportWithWeatherView(airport domain.Airport, weather WeatherView, rawDetails bool, now time.Time) discord.Embed {
	return AirportWithWeatherViewAndUnits(airport, weather, rawDetails, now, domain.DefaultUnitSystem)
}

func AirportWithWeatherViewAndUnits(airport domain.Airport, weather WeatherView, rawDetails bool, now time.Time, units domain.UnitSystem) discord.Embed {
	mode := ""
	if rawDetails {
		mode = "weather-details"
	}
	return AirportDashboard(airport, weather, domain.AirportActivity{}, mode, now, units)
}

func AirportDashboard(airport domain.Airport, weather WeatherView, activity domain.AirportActivity, mode string, now time.Time, units domain.UnitSystem) discord.Embed {
	title := PlainText(firstNonEmpty(airport.ICAO, airport.IATA, "Airport"))
	if airport.IATA != "" && airport.ICAO != "" {
		title += " / " + PlainText(airport.IATA)
	}
	embed := base("Airport  ·  "+title, weatherColor(weather), now)
	location := PlainText(strings.Trim(strings.Join([]string{airport.Municipality, airport.CountryCode}, ", "), ", "))
	identity := []string{}
	if airport.Name != "" {
		identity = append(identity, "**"+PlainText(airport.Name)+"**")
	}
	elevation := ""
	if airport.HasElevation {
		elevation = "Elevation " + unitsFor(units).elevationFeet(airport.ElevationFeet)
	}
	if location != "" || elevation != "" {
		identity = append(identity, Facts(location, elevation))
	}
	embed.Description = strings.Join(identity, "\n")
	switch mode {
	case "activity":
		embed.Description += "\nLikely movements inferred from local ADS-B observations."
		embed.Fields = append(embed.Fields, activityFields(activity, units, now)...)
	case "weather-details":
		embed.Fields = []discord.EmbedField{
			section("Current conditions", weatherSummary(weather, now, units)),
		}
		if weather.METAR != "" {
			embed.Fields = append(embed.Fields, section("Raw METAR", Truncate(PlainText(weather.METAR), 900)))
		}
		if weather.TAF != "" {
			embed.Fields = append(embed.Fields, section("Raw TAF", Truncate(PlainText(weather.TAF), 900)))
		}
	default:
		embed.Fields = []discord.EmbedField{
			section("🌤️ Flying weather", weatherSummary(weather, now, units)),
		}
		if activity.Configured {
			embed.Fields = append(embed.Fields, section("✈️ Arrivals & departures", activitySummary(activity, units, now)))
		}
	}
	attribution := uniqueStrings([]string{airport.Attribution, weather.Attribution})
	if len(attribution) > 0 {
		embed.Footer = &discord.EmbedFooter{Text: PlainText(strings.Join(attribution, " • "))}
	}
	return BoundEmbed(embed)
}

func weatherSummary(weather WeatherView, now time.Time, units domain.UnitSystem) string {
	if weather.UpstreamFailed {
		return "⚪ Weather is temporarily unavailable. SkyFeed will try again on refresh."
	}
	status := "⚪ Conditions unavailable"
	if weather.METARStatus == "available" {
		category := strings.ToUpper(strings.TrimSpace(weather.FlightCategory))
		switch category {
		case "VFR":
			status = "🟢 **VFR** — generally good visual flying conditions"
		case "MVFR":
			status = "🟡 **MVFR** — visibility or clouds may need extra attention"
		case "IFR":
			status = "🟠 **IFR** — instrument conditions are being reported"
		case "LIFR":
			status = "🔴 **LIFR** — very low visibility or cloud ceiling"
		default:
			status = "🔵 Current airport weather is available"
		}
	} else if weather.METARStatus == "not-found" {
		status = "⚪ No current METAR is being reported"
	}
	lines := []string{status}
	if weather.ReportingICAO != "" && weather.RequestedICAO != "" && !strings.EqualFold(weather.ReportingICAO, weather.RequestedICAO) {
		station := fmt.Sprintf("📡 Observed at **%s** for %s", PlainText(weather.ReportingICAO), PlainText(weather.RequestedICAO))
		stationFacts := make([]string, 0, 2)
		if weather.HasStationDistance {
			stationFacts = append(stationFacts, unitsFor(units).distanceNM(weather.StationDistanceNM)+" away")
		}
		if weather.StationStatus == "nearby" {
			stationFacts = append(stationFacts, "nearest reporting station")
		} else {
			stationFacts = append(stationFacts, "renamed/replacement station")
		}
		lines = append(lines, station)
		if len(stationFacts) > 0 {
			lines = append(lines, "↳ "+Facts(stationFacts...))
		}
	}
	if weather.HasWind {
		wind := "variable"
		if !weather.WindVariable {
			wind = fmt.Sprintf("from the %s (%03d°)", strings.ToLower(compassLong(float64(weather.WindDirectionDegrees))), weather.WindDirectionDegrees)
		}
		if weather.WindSpeedKts == 0 && weather.WindGustKts == 0 {
			wind = "calm"
		} else {
			wind += " at " + unitsFor(units).speedKts(float64(weather.WindSpeedKts))
			if weather.WindGustKts > 0 {
				wind += ", gusting to " + unitsFor(units).speedKts(float64(weather.WindGustKts))
			}
		}
		lines = append(lines, "**Wind** "+wind)
	}
	if weather.HasVisibility {
		prefix := ""
		if weather.VisibilityAtLeast {
			prefix = "at least "
		} else if weather.VisibilityLessThan {
			prefix = "less than "
		}
		visibility := unitsFor(units).visibilitySM(weather.VisibilitySM, prefix)
		lines = append(lines, "**Visibility** "+visibility)
	}
	if clouds := cloudSummary(weather.Clouds, units); clouds != "" && weather.METARStatus == "available" {
		lines = append(lines, "**Sky** "+clouds)
	}
	if len(weather.Conditions) > 0 {
		lines = append(lines, "🌧️ "+PlainText(strings.Join(weather.Conditions, ", ")))
	}
	measurements := make([]string, 0, 3)
	formatter := unitsFor(units)
	if weather.HasTemperature {
		measurements = append(measurements, "**Temperature** "+formatter.temperatureC(weather.TemperatureC))
	}
	if weather.HasDewpoint {
		measurements = append(measurements, "**Dew point** "+formatter.temperatureC(weather.DewpointC))
	}
	if weather.HasAltimeter {
		measurements = append(measurements, "**Pressure** "+formatter.pressureInHg(weather.AltimeterInHg))
	}
	if len(measurements) > 0 {
		lines = append(lines, Facts(measurements...))
	}
	taf := "Forecast available"
	switch weather.TAFStatus {
	case "not-found":
		taf = "No forecast reported"
	case "unavailable":
		taf = "Forecast temporarily unavailable"
	case "":
		taf = ""
	}
	timing := ""
	if !weather.ObservedAt.IsZero() {
		timing = "observed " + conciseDuration(max(0, now.Sub(weather.ObservedAt))) + " ago"
	} else if !weather.FetchedAt.IsZero() {
		timing = "checked " + conciseDuration(max(0, now.Sub(weather.FetchedAt))) + " ago"
	}
	if taf != "" || timing != "" {
		lines = append(lines, Facts(taf, timing))
	}
	if weather.Stale {
		lines = append(lines, "🟡 Showing the last cached report")
	}
	return strings.Join(lines, "\n")
}

func weatherColor(weather WeatherView) int {
	switch strings.ToUpper(strings.TrimSpace(weather.FlightCategory)) {
	case "VFR":
		return Radar
	case "MVFR":
		return Caution
	case "IFR", "LIFR":
		return EmergencyColor
	default:
		return Scope
	}
}

func cloudSummary(clouds []WeatherCloudView, units domain.UnitSystem) string {
	if len(clouds) == 0 {
		return ""
	}
	parts := make([]string, 0, min(3, len(clouds)))
	for _, cloud := range clouds {
		if len(parts) >= 3 {
			break
		}
		cover := map[string]string{"FEW": "few clouds", "SCT": "scattered clouds", "BKN": "broken ceiling", "OVC": "overcast ceiling", "VV": "vertical visibility"}[cloud.Cover]
		if cover == "" {
			cover = PlainText(strings.ToLower(cloud.Cover))
		}
		if cloud.HasBase {
			cover += " at " + unitsFor(units).cloudBaseFeet(cloud.BaseFeet)
		}
		parts = append(parts, cover)
	}
	return Facts(parts...)
}

func activitySummary(activity domain.AirportActivity, units domain.UnitSystem, now time.Time) string {
	if !activity.Configured {
		return "⚪ Airport activity needs a configured public airport center."
	}
	if len(activity.Movements) == 0 {
		return "No likely arrivals or departures in the latest observations."
	}
	const summaryLimit = 2
	lines := make([]string, 0, min(summaryLimit, len(activity.Movements))+2)
	for _, movement := range activity.Movements[:min(summaryLimit, len(activity.Movements))] {
		lines = append(lines, movementOneLine(movement, units))
	}
	if len(activity.Movements) > summaryLimit {
		lines = append(lines, fmt.Sprintf("…and %d more. Open **Arrivals & departures** for the full view.", len(activity.Movements)-summaryLimit))
	}
	if !activity.UpdatedAt.IsZero() {
		age := now.Sub(activity.UpdatedAt)
		if age < 0 {
			age = 0
		}
		lines = append(lines, "Updated "+conciseDuration(age)+" ago")
	}
	return strings.Join(lines, "\n")
}

func activityFields(activity domain.AirportActivity, units domain.UnitSystem, now time.Time) []discord.EmbedField {
	if !activity.Configured || len(activity.Movements) == 0 {
		return []discord.EmbedField{section("No likely movements right now", activitySummary(activity, units, now))}
	}
	limit := min(10, len(activity.Movements))
	fields := make([]discord.EmbedField, 0, limit+1)
	for _, movement := range activity.Movements[:limit] {
		identity := PlainText(firstNonEmpty(movement.Callsign, movement.ICAO))
		facts := movementFacts(movement, units)
		value := facts
		if movement.Evidence != "" {
			value += "\n" + PlainText(movement.Evidence)
		}
		if movement.Confidence > 0 {
			value += fmt.Sprintf(" · %d%% confidence", movement.Confidence)
		}
		if !movement.ObservedAt.IsZero() {
			value += fmt.Sprintf("\nLast seen <t:%d:R>", movement.ObservedAt.Unix())
		}
		fields = append(fields, section(movementIcon(movement.Phase)+" "+movementLabel(movement.Phase)+" • "+identity, value))
	}
	fields = append(fields, section("How SkyFeed decides", "SkyFeed compares distance, heading, altitude, speed and ground status across three consecutive samples. These are likely movements. Confirm flight status with the airport or airline."))
	return fields
}

func movementOneLine(movement domain.AirportMovement, units domain.UnitSystem) string {
	identity := PlainText(firstNonEmpty(movement.Callsign, movement.ICAO))
	line := movementIcon(movement.Phase) + " **" + identity + "**  ·  " + movementLabel(movement.Phase)
	details := []string{}
	if movement.HasDistance {
		details = append(details, distance(movement.DistanceNM, units)+" "+compass(movement.BearingDegrees))
	}
	if movement.HasAltitude {
		details = append(details, unitsFor(units).altitudeFeet(movement.AltitudeFeet))
	}
	if len(details) > 0 {
		line += "\n" + Facts(details...)
	}
	return line
}

func movementFacts(movement domain.AirportMovement, units domain.UnitSystem) string {
	parts := make([]string, 0, 4)
	if movement.HasDistance {
		parts = append(parts, distance(movement.DistanceNM, units)+" "+strings.ToLower(compassLong(movement.BearingDegrees))+" of the airport")
	}
	if movement.HasAltitude {
		aircraft := domain.Aircraft{HasAltitude: true, AltitudeFeet: movement.AltitudeFeet}
		parts = append(parts, altitudeWithUnits(aircraft, units))
	}
	if movement.HasVerticalRate {
		aircraft := domain.Aircraft{HasVerticalRate: true, VerticalRateFPM: movement.VerticalRateFPM}
		parts = append(parts, verticalRateWithUnits(aircraft, units))
	}
	if movement.HasGroundSpeed {
		aircraft := domain.Aircraft{HasGroundSpeed: true, GroundSpeedKts: movement.GroundSpeedKts}
		parts = append(parts, groundSpeedWithUnits(aircraft, units))
	}
	if len(parts) == 0 {
		return "live position details unavailable"
	}
	return Facts(parts...)
}

func movementIcon(phase domain.MovementPhase) string {
	switch phase {
	case domain.MovementApproach:
		return "🛬"
	case domain.MovementDeparture:
		return "🛫"
	default:
		return "✅"
	}
}

func movementLabel(phase domain.MovementPhase) string {
	switch phase {
	case domain.MovementApproach:
		return "likely approaching"
	case domain.MovementDeparture:
		return "likely departing"
	default:
		return "likely landed"
	}
}

func compassLong(degrees float64) string {
	directions := [...]string{"North", "Northeast", "East", "Southeast", "South", "Southwest", "West", "Northwest"}
	index := int((degrees+22.5)/45) % len(directions)
	if index < 0 {
		index += len(directions)
	}
	return directions[index]
}

func commaInt(value int) string {
	text := strconv.Itoa(value)
	for index := len(text) - 3; index > 0; index -= 3 {
		text = text[:index] + "," + text[index:]
	}
	return text
}

func Airline(airline domain.Airline, flights []domain.Aircraft, now time.Time) discord.Embed {
	return AirlineWithUnits(airline, flights, now, domain.DefaultUnitSystem)
}

func AirlineWithUnits(airline domain.Airline, flights []domain.Aircraft, now time.Time, units domain.UnitSystem) discord.Embed {
	code := firstNonEmpty(airline.ICAO, airline.IATA, "Airline")
	embed := base("Airline • "+PlainText(code), Scope, now)
	identity := strings.Join(nonEmpty(PlainText(airline.Name), PlainText(airline.ICAO), PlainText(airline.IATA)), " • ")
	if identity == "" {
		identity = "Live callsign prefix match • airline directory unavailable"
	}
	meta := []string{identity, fmt.Sprintf("%d visible flights", len(flights))}
	if airline.Country != "" || airline.CountryISO != "" {
		meta = append(meta, "Country "+PlainText(firstNonEmpty(airline.Country, airline.CountryISO)))
	}
	if airline.RadioCallsign != "" {
		meta = append(meta, "Radio "+PlainText(airline.RadioCallsign))
	}
	embed.Description = "✈️ **AIRLINE ACTIVITY**\n" + strings.Join(meta, "\n")
	visible := flights
	if len(visible) > 20 {
		visible = visible[:20]
	}
	embed.Fields = aircraftRowFieldsWithUnits(visible, 0, units)
	footerParts := uniqueStrings([]string{aircraftListFooter(flights), airline.Attribution})
	if len(footerParts) > 0 {
		embed.Footer = &discord.EmbedFooter{Text: Truncate(PlainText(strings.Join(footerParts, " • ")), 2048)}
	}
	return BoundEmbed(embed)
}

func LookingUp(kind, identity string, now time.Time) discord.Embed {
	return BoundEmbed(base(kind, Muted, now).WithDescription(fmt.Sprintf("Looking up **%s**…", PlainText(identity))))
}

func TrackSummary(summary trackdata.Summary, units domain.UnitSystem, now time.Time) discord.Embed {
	embed := base("Track • "+PlainText(summary.ICAO), Scope, now).
		WithDescription("🛰️ **RECENT TRACK**\nMemory-only samples from the last 15 minutes.")
	window := fmt.Sprintf("%d points", summary.Points)
	if !summary.From.IsZero() && !summary.To.IsZero() {
		window = fmt.Sprintf("%d points · <t:%d:T>–<t:%d:T>", summary.Points, summary.From.Unix(), summary.To.Unix())
	}
	closest := "Unavailable"
	if summary.HasClosestApproach {
		closest = distance(summary.ClosestApproachNM, units)
	}
	altitudeChange := "Unavailable"
	if summary.HasAltitudeChange {
		altitudeChange = unitsFor(units).signedAltitudeFeet(summary.AltitudeChangeFeet)
	}
	embed.Fields = []discord.EmbedField{
		section("📈 Track summary", Facts(window, "Closest "+closest, "Altitude "+altitudeChange)),
		section("🧭 Direction", PlainText(summary.Direction)),
	}
	embed.Footer = &discord.EmbedFooter{Text: "Memory only • retained up to 15 minutes • not authoritative navigation data"}
	return BoundEmbed(embed)
}

func Emergency(aircraft []domain.Aircraft, page, pageSize int, now time.Time) discord.Embed {
	return EmergencyWithUnits(aircraft, page, pageSize, now, domain.DefaultUnitSystem)
}

func EmergencyWithUnits(aircraft []domain.Aircraft, page, pageSize int, now time.Time, units domain.UnitSystem) discord.Embed {
	if pageSize < 1 {
		pageSize = DefaultPageSize
	}
	copyAircraft := append([]domain.Aircraft(nil), aircraft...)
	start, end, page, maxPage := PageBounds(len(copyAircraft), page, pageSize)
	embed := base("Emergency", EmergencyColor, now)
	if len(copyAircraft) == 0 {
		embed.Description = "No emergency squawks or emergency flags are currently visible."
		embed.Color = Radar
		return BoundEmbed(embed)
	}
	embed.Description = "🔴 **ACTIVE EMERGENCIES**\n7500, 7600, 7700, or an emergency flag\n" + PageDescription("aircraft", len(copyAircraft), start, end, page, maxPage)
	embed.Fields = emergencyRowFieldsWithUnits(copyAircraft[start:end], start, units)
	embed.Footer = &discord.EmbedFooter{Text: aircraftListFooter(copyAircraft)}
	return BoundEmbed(embed)
}

func Traffic(aircraft []domain.Aircraft, airportCode string, radiusNM float64, page, pageSize int, now time.Time) discord.Embed {
	return TrafficWithUnits(aircraft, airportCode, radiusNM, page, pageSize, now, domain.DefaultUnitSystem)
}

func TrafficWithUnits(aircraft []domain.Aircraft, airportCode string, radiusNM float64, page, pageSize int, now time.Time, units domain.UnitSystem) discord.Embed {
	if pageSize < 1 {
		pageSize = DefaultPageSize
	}
	copyAircraft := append([]domain.Aircraft(nil), aircraft...)
	start, end, page, maxPage := PageBounds(len(copyAircraft), page, pageSize)
	label := PlainText(valueOr(airportCode, "public airport"))
	embed := base("Traffic • "+label, Scope, now)
	if len(copyAircraft) == 0 {
		embed.Description = fmt.Sprintf("No visible aircraft are currently within %s of %s.", distance(radiusNM, units), label)
		return BoundEmbed(embed)
	}
	embed.Description = fmt.Sprintf("Within **%s** of the airport\n%s", distance(radiusNM, units), PageDescription("aircraft", len(copyAircraft), start, end, page, maxPage))
	embed.Fields = aircraftRowFieldsWithUnits(copyAircraft[start:end], start, units)
	embed.Footer = &discord.EmbedFooter{Text: aircraftListFooter(copyAircraft)}
	return BoundEmbed(embed)
}

func Squawk(aircraft []domain.Aircraft, code string, page, pageSize int, now time.Time) discord.Embed {
	return SquawkWithUnits(aircraft, code, page, pageSize, now, domain.DefaultUnitSystem)
}

func SquawkWithUnits(aircraft []domain.Aircraft, code string, page, pageSize int, now time.Time, units domain.UnitSystem) discord.Embed {
	if pageSize < 1 {
		pageSize = DefaultPageSize
	}
	copyAircraft := append([]domain.Aircraft(nil), aircraft...)
	start, end, page, maxPage := PageBounds(len(copyAircraft), page, pageSize)
	embed := base("Squawk • "+PlainText(code), Scope, now)
	if len(copyAircraft) == 0 {
		embed.Description = squawkMeaning(code) + "\nNo current aircraft match this squawk."
		return BoundEmbed(embed)
	}
	embed.Description = "📡 **TRANSPONDER MATCH**\n" + squawkMeaning(code) + "\n" + PageDescription("aircraft", len(copyAircraft), start, end, page, maxPage)
	embed.Fields = aircraftRowFieldsWithUnits(copyAircraft[start:end], start, units)
	embed.Footer = &discord.EmbedFooter{Text: aircraftListFooter(copyAircraft)}
	return BoundEmbed(embed)
}

func Top(aircraft []domain.Aircraft, metric string, limit int, now time.Time) discord.Embed {
	return TopWithUnits(aircraft, metric, limit, now, domain.DefaultUnitSystem)
}

func TopWithUnits(aircraft []domain.Aircraft, metric string, limit int, now time.Time, units domain.UnitSystem) discord.Embed {
	embed := base("Top aircraft • "+metricLabel(metric), Scope, now)
	if len(aircraft) == 0 {
		embed.Description = "No current aircraft are available for this ranking."
		return BoundEmbed(embed)
	}
	embed.Description = fmt.Sprintf("Top %d by %s", min(limit, len(aircraft)), metricLabel(metric))
	fields := make([]discord.EmbedField, 0, len(aircraft))
	for index, item := range aircraft {
		name := fmt.Sprintf("%d. %s", index+1, PlainText(firstNonEmpty(item.Callsign, item.Registration, item.ICAO)))
		value := Facts(
			"`"+PlainText(item.ICAO)+"`",
			Labeled(metricLabel(metric), metricValueWithUnits(item, metric, units)),
			Labeled("Altitude", altitudeWithUnits(item, units)),
			Labeled("Speed", groundSpeedWithUnits(item, units)),
		)
		fields = append(fields, section(name, value))
	}
	embed.Fields = fields
	embed.Footer = &discord.EmbedFooter{Text: aircraftListFooter(aircraft)}
	return BoundEmbed(embed)
}

func TopRouteRankings(metric, period string, rows []storage.RouteRankingRow, limit int, now time.Time) discord.Embed {
	title := "Top " + routeRankingTitle(metric)
	embed := base(title, Scope, now)
	embed.Description = fmt.Sprintf("%s · %s", routeRankingTitle(metric), routeRankingPeriodLabel(period))
	if len(rows) == 0 {
		embed.Description = embed.Description + "\nNo ranked route traffic is recorded for this window yet."
		embed.Footer = &discord.EmbedFooter{Text: "Durable rankings use attributed adsb.lol route sightings"}
		return BoundEmbed(embed)
	}
	fields := make([]discord.EmbedField, 0, min(limit, len(rows)))
	for index, row := range rows {
		if index >= limit {
			break
		}
		name := fmt.Sprintf("%d. %s", index+1, PlainText(row.Label))
		value := fmt.Sprintf("%d route sightings", row.Count)
		if detail := strings.TrimSpace(row.Detail); detail != "" {
			value = PlainText(detail) + "\n" + value
		}
		fields = append(fields, section(name, value))
	}
	embed.Fields = fields
	embed.Footer = &discord.EmbedFooter{Text: "Durable rankings use attributed adsb.lol route sightings"}
	return BoundEmbed(embed)
}

func routeRankingTitle(metric string) string {
	switch metric {
	case "routes":
		return "routes"
	case "origin-countries":
		return "origin countries"
	case "destination-countries":
		return "destination countries"
	case "airlines":
		return "airlines"
	case "domestic-airports":
		return "domestic airports"
	case "international-airports":
		return "international airports"
	default:
		return metric
	}
}

func routeRankingPeriodLabel(period string) string {
	switch period {
	case "7d":
		return "last 7 days"
	case "30d":
		return "last 30 days"
	case "all":
		return "all time"
	default:
		return "last 24 hours"
	}
}

func Privacy(disclosure privacy.Disclosure) discord.Embed {
	return PrivacyWithUnits(disclosure, domain.DefaultUnitSystem)
}

func PrivacyWithUnits(disclosure privacy.Disclosure, units domain.UnitSystem) discord.Embed {
	embed := base("Privacy", Scope, time.Now())
	providers := "readsb only"
	if len(disclosure.Providers) > 0 {
		providers = strings.Join(disclosure.Providers, ", ")
	}
	center := "No external point-query source is configured."
	if disclosure.PublicAirportCode != "" {
		externalFallback := false
		for _, provider := range disclosure.Providers {
			if strings.EqualFold(provider, "airplanes.live") {
				externalFallback = true
				break
			}
		}
		if externalFallback {
			center = fmt.Sprintf("Airport activity and external fallback use public airport %s within %s (airplanes.live: 1 req/s, max %s).", PlainText(disclosure.PublicAirportCode), distance(float64(disclosure.RadiusNM), units), distance(250, units))
		} else {
			center = fmt.Sprintf("Airport activity uses published airport %s as its reference point. No external aircraft fallback is configured.", PlainText(disclosure.PublicAirportCode))
		}
	}
	if disclosure.AutomaticAirport {
		center = "Automatic selection uses the receiver position locally. Only a public airport reference is shared."
		if disclosure.PublicAirportCode != "" {
			center += " Selected airport " + InlineCode(disclosure.PublicAirportCode) + "."
		} else {
			center += " No airport is currently selected."
		}
	}
	embed.Description = "Receiver coordinates stay private. Airport weather lookups use public station codes."
	embed.Fields = []discord.EmbedField{
		{Name: "Providers", Value: PlainText(providers), Inline: ptr(false)},
		{Name: "Public center", Value: center, Inline: ptr(false)},
	}
	retention := make([]string, 0, len(disclosure.Retention))
	for _, item := range disclosure.Retention {
		retention = append(retention, fmt.Sprintf("%s: %s", PlainText(item.Category), PlainText(item.Period)))
	}
	if len(retention) > 0 {
		embed.Fields = append(embed.Fields, discord.EmbedField{Name: "Retention", Value: strings.Join(retention, "\n"), Inline: ptr(false)})
	}
	attribution := make([]string, 0, len(disclosure.Attribution))
	for _, item := range disclosure.Attribution {
		attribution = append(attribution, PlainText(item.Notice))
	}
	if len(attribution) > 0 {
		embed.Fields = append(embed.Fields, discord.EmbedField{Name: "Attribution", Value: strings.Join(attribution, "\n"), Inline: ptr(false)})
	}
	return BoundEmbed(embed)
}

func AircraftWithEnrichment(aircraft domain.Aircraft, snapshot *domain.Snapshot, enrichment *domain.Enrichment, route *domain.Route, now time.Time) discord.Embed {
	return AircraftWithEnrichmentAndUnits(aircraft, snapshot, enrichment, route, now, domain.DefaultUnitSystem)
}

func AircraftWithEnrichmentAndUnits(aircraft domain.Aircraft, snapshot *domain.Snapshot, enrichment *domain.Enrichment, route *domain.Route, now time.Time, units domain.UnitSystem) discord.Embed {
	color := Scope
	alert := ""
	if domain.EmergencyActive(aircraft) {
		color = EmergencyColor
		alert = "🔴 " + PlainText(emergencyLabel(aircraft))
	}
	identity := firstNonEmpty(aircraft.Callsign, aircraft.Registration, aircraft.ICAO)
	embed := base("Aircraft details  ·  "+PlainText(identity), color, now)
	embed.Description = strings.Join(uniqueStrings([]string{InlineCode(aircraft.ICAO), PlainText(aircraft.Registration), PlainText(aircraft.AircraftType)}), "  ·  ")
	position := []string{}
	if aircraft.HasDistance {
		position = append(position, positionWithUnits(aircraft, units))
	}
	if aircraft.HasAltitude || aircraft.OnGround {
		position = append(position, altitudeWithUnits(aircraft, units))
	}
	if aircraft.HasGroundSpeed {
		position = append(position, groundSpeedWithUnits(aircraft, units))
	}
	if len(position) > 0 {
		label := "📍 Live position"
		if snapshot != nil && (snapshot.Health.Aircraft.Status == domain.HealthOffline || snapshot.Health.Aircraft.Status == domain.HealthStale || (!snapshot.FetchedAt.IsZero() && now.Sub(snapshot.FetchedAt)+aircraft.Seen > 15*time.Second)) {
			label = "📍 Last known position"
		}
		if aircraft.HasDistance {
			label += "  ·  From feeder"
		}
		embed.Fields = append(embed.Fields, section(label, Facts(position...)))
	}
	movement := []string{}
	if aircraft.HasTrack {
		movement = append(movement, "Track "+trackWithCompass(aircraft))
	}
	if aircraft.HasVerticalRate && !aircraft.OnGround {
		movement = append(movement, verticalRateWithUnits(aircraft, units))
	}
	if len(movement) > 0 {
		embed.Fields = append(embed.Fields, section("🧭 Movement", Facts(movement...)))
	}
	radio := []string{}
	if aircraft.Squawk != "" {
		radio = append(radio, "Squawk "+InlineCode(aircraft.Squawk))
	}
	if alert != "" {
		radio = append(radio, alert)
	}
	if aircraft.HasRSSI {
		radio = append(radio, fmt.Sprintf("%.1f dBFS", aircraft.RSSI))
	}
	if aircraft.Messages != 0 {
		radio = append(radio, fmt.Sprintf("%d messages", aircraft.Messages))
	}
	if len(radio) > 0 {
		embed.Fields = append(embed.Fields, section("📡 Transponder", Facts(radio...)))
	}
	if route != nil {
		embed.Fields = append(embed.Fields, section("🗺️ Route", routeText(*route)))
	}
	if enrichment != nil && enrichment.Found {
		if metadata := enrichment.Aircraft; metadata != nil {
			if meta := strings.Join(nonEmpty(PlainText(metadata.Manufacturer), PlainText(metadata.AircraftType), PlainText(metadata.Registration)), " · "); meta != "Unavailable" {
				embed.Fields = append(embed.Fields, section("🛩️ Aircraft", meta))
			}
			if owner := strings.Join(nonEmpty(PlainText(metadata.Owner), PlainText(metadata.OwnerCountry)), " · "); owner != "Unavailable" {
				embed.Fields = append(embed.Fields, section("🏷️ Operator", owner))
			}
			if thumbnail, ok := SafeHTTPSURL(metadata.ThumbnailURL); ok {
				embed.Thumbnail = &discord.EmbedResource{URL: thumbnail}
			} else if photo, ok := SafeHTTPSURL(metadata.PhotoURL); ok {
				embed.Thumbnail = &discord.EmbedResource{URL: photo}
			}
		}
		if route == nil && enrichment.Route != nil {
			embed.Fields = append(embed.Fields, section("🗺️ Route", routeText(*enrichment.Route)))
		}
	}
	embed.Footer = &discord.EmbedFooter{Text: aircraftProviderFooter(aircraft, snapshot, enrichment, route, now)}
	return BoundEmbed(embed)
}

func Nearby(aircraft []domain.Aircraft, page, pageSize int, now time.Time) discord.Embed {
	return NearbyWithUnits(aircraft, page, pageSize, now, domain.DefaultUnitSystem)
}

func NearbyWithUnits(aircraft []domain.Aircraft, page, pageSize int, now time.Time, units domain.UnitSystem) discord.Embed {
	if pageSize < 1 {
		pageSize = DefaultPageSize
	}
	start, end, page, maxPage := PageBounds(len(aircraft), page, pageSize)
	embed := base("Nearby", Scope, now)
	if len(aircraft) == 0 {
		embed.Description = "No current aircraft match this view."
		return BoundEmbed(embed)
	}
	embed.Description = PageDescription("aircraft", len(aircraft), start, end, page, maxPage)
	embed.Fields = aircraftRowFieldsWithUnits(aircraft[start:end], start, units)
	embed.Footer = &discord.EmbedFooter{Text: aircraftListFooter(aircraft)}
	return BoundEmbed(embed)
}

func Alert(alert domain.Alert) discord.Embed {
	return AlertWithUnits(alert, domain.DefaultUnitSystem)
}

func AlertWithUnits(alert domain.Alert, units domain.UnitSystem) discord.Embed {
	color := Caution
	view := "Alert"
	priority := "NORMAL"
	if alert.Priority == domain.AlertEmergency {
		color = EmergencyColor
		view = "Emergency"
		priority = "EMERGENCY"
	}
	if alert.Title != "" {
		view = PlainText(alert.Title)
	}
	if alert.Type == domain.RuleTakeoff {
		view = "🛫 Likely departure"
		color = Radar
	} else if alert.Type == domain.RuleLanding {
		view = "✅ Likely landing"
		color = Scope
	} else if alert.Type == domain.RuleApproach {
		view = "🛬 Likely approach"
		color = Caution
	}
	description := PlainText(alert.Description)
	movement := alert.Type == domain.RuleTakeoff || alert.Type == domain.RuleLanding || alert.Type == domain.RuleApproach
	if movement {
		description = strings.SplitN(description, "\n", 2)[0]
	}
	if alert.RouteSummary != "" {
		description = description + "\n**Route** " + PlainText(alert.RouteSummary)
	}
	embed := base(view, color, alert.ObservedAt).WithDescription(description)
	embed.Fields = []discord.EmbedField{section("Aircraft", fmt.Sprintf("`%s` · %s", PlainText(valueOr(alert.AircraftICAO, "Unknown")), PlainText(valueOr(alert.Callsign, "Unknown"))))}
	if observation := alertObservationFacts(alert.Observation, units); observation != "" {
		embed.Fields = append(embed.Fields, section("Live observation", observation))
	}
	if movement {
		embed.Fields = append(embed.Fields,
			section("Why SkyFeed flagged this", "Three compatible ADS-B updates. This is an inferred trend, not confirmed airport or air traffic control status."),
		)
	} else {
		embed.Fields = append(embed.Fields, section("Rule", fmt.Sprintf("%s · %s", string(alert.Type), priority)))
	}
	return BoundEmbed(embed)
}

func InterestingAlert(alert domain.Alert) discord.Embed {
	return InterestingAlertWithUnits(alert, domain.DefaultUnitSystem)
}

func InterestingAlertWithUnits(alert domain.Alert, units domain.UnitSystem) discord.Embed {
	color := Scope
	view := "Interesting aircraft"
	description := "Community aircraft metadata match."
	if alert.InterestingPriority {
		color = EmergencyColor
		view = "High-interest aircraft"
		description = "🔴 **HIGH-INTEREST MATCH**\nCommunity metadata match—verify independently."
	}
	if alert.RouteSummary != "" {
		description = description + "\n**Route** " + PlainText(alert.RouteSummary)
	}
	embed := base(view, color, alert.ObservedAt).WithDescription(description)
	if alert.Title != "" {
		embed.Description = "**" + PlainText(alert.Title) + "**\n" + embed.Description
	}
	embed.Fields = []discord.EmbedField{
		section("✈️ Aircraft", Rows(FactRow{Primary: "`" + PlainText(valueOr(alert.AircraftICAO, "Unknown")) + "`", Secondary: PlainText(alert.Callsign)})),
	}
	if observation := alertObservationFacts(alert.Observation, units); observation != "" {
		embed.Fields = append(embed.Fields, section("📍 Live observation", observation))
	}
	if alert.InterestingOperator != "" && alert.InterestingOperator != alert.Title {
		embed.Fields[0].Value += "\n" + PlainText(alert.InterestingOperator)
	}
	group := alert.InterestingGroup
	switch group {
	case "Mil":
		group = "Military"
	case "Gov":
		group = "Government"
	case "Civ":
		group = "Civil"
	}
	if group != "" || alert.InterestingTags != "" {
		embed.Fields = append(embed.Fields, section("Why it matched", Rows(FactRow{Primary: PlainText(group)}, FactRow{Primary: Truncate(PlainText(alert.InterestingTags), 300)})))
	}
	if alert.InterestingLink != "" && !strings.Contains(alert.InterestingLink, "://") {
		embed.Fields[0].Value += "\n" + Truncate(PlainText(alert.InterestingLink), 160)
	}
	if alert.InterestingImage != "" {
		if imageURL, ok := SafePlaneAlertImageURL(alert.InterestingImage); ok {
			embed.Thumbnail = &discord.EmbedResource{URL: imageURL}
		}
	}
	return BoundEmbed(embed)
}

func alertObservationFacts(observation domain.AlertObservation, units domain.UnitSystem) string {
	position, motion := FactRow{}, FactRow{}
	if observation.HasDistance {
		label := "Receiver distance "
		if observation.DistanceFromAirport {
			label = "Airport distance "
		}
		position.Primary = label + distance(observation.DistanceNM, units)
	}
	if observation.HasAltitude {
		position.Secondary = "Altitude " + unitsFor(units).altitudeFeet(observation.AltitudeFeet)
	}
	if observation.HasGroundSpeed {
		motion.Primary = "Speed " + unitsFor(units).speedKts(observation.GroundSpeedKts)
	}
	if observation.HasVerticalRate {
		motion.Secondary = verticalRateWithUnits(domain.Aircraft{HasVerticalRate: true, VerticalRateFPM: observation.VerticalRateFPM}, units)
	}
	return Rows(position, motion)
}

func Report(summary storage.ReportSummary) discord.Embed {
	return ReportWithUnits(summary, domain.DefaultUnitSystem)
}

func ReportWithUnits(summary storage.ReportSummary, units domain.UnitSystem) discord.Embed {
	embed := base("Report", Scope, summary.To).
		WithDescription(fmt.Sprintf("📊 **TRAFFIC SUMMARY**\n<t:%d:f> to <t:%d:f>", summary.From.Unix(), summary.To.Unix()))
	embed.Fields = []discord.EmbedField{
		section("✈️ Traffic", Facts(fmt.Sprintf("%d observations", summary.AircraftObservations), fmt.Sprintf("%d peak tracked", summary.PeakTracked), fmt.Sprintf("%d messages", summary.Messages))),
		section("📡 Range & alerts", Facts("Max "+distance(summary.MaximumRangeNM, units), fmt.Sprintf("%d emergency events", summary.EmergencyEvents))),
	}
	if !summary.PeakHour.IsZero() {
		embed.Fields = append(embed.Fields, section("🕒 Busiest hour", Facts(fmt.Sprintf("<t:%d:f>", summary.PeakHour.Unix()), fmt.Sprintf("%d peak tracked", summary.PeakAircraft))))
	}
	return BoundEmbed(embed)
}

func DestinationTest(purpose string) discord.Embed {
	return BoundEmbed(base("Destination test", Radar, time.Now()).
		WithDescription(fmt.Sprintf("🟢 **LIVE** — `%s` delivery is configured and allowed mentions are disabled.", purpose)))
}

func base(view string, color int, timestamp time.Time) discord.Embed {
	if timestamp.IsZero() {
		timestamp = time.Now()
	}
	return discord.NewEmbed().WithTitle("SkyFeed • "+view).WithColor(color).WithTimestamp(timestamp).WithFooter(footer, "")
}

func overallHealth(health domain.Health) (domain.HealthStatus, int) {
	statuses := []domain.HealthStatus{health.Aircraft.Status, health.Receiver.Status, health.Stats.Status}
	for _, status := range statuses {
		if status == domain.HealthOffline {
			return status, EmergencyColor
		}
	}
	for _, status := range statuses {
		if status == domain.HealthDegraded || status == domain.HealthStale {
			return status, Caution
		}
	}
	for _, status := range statuses {
		if status == domain.HealthUnknown {
			return status, Muted
		}
	}
	return domain.HealthHealthy, Radar
}

func badge(status domain.HealthStatus) string {
	switch status {
	case domain.HealthHealthy:
		return "🟢"
	case domain.HealthStale, domain.HealthDegraded:
		return "🟡"
	case domain.HealthOffline:
		return "🔴"
	default:
		return "⚪"
	}
}

func healthLines(health domain.Health) string {
	lines := []string{"**Aircraft** " + sourceLabel(health.Aircraft)}
	if health.Receiver.Status != domain.HealthDisabled {
		lines = append(lines, "**Receiver** "+sourceLabel(health.Receiver))
	}
	if health.Stats.Status != domain.HealthDisabled {
		lines = append(lines, "**Statistics** "+sourceLabel(health.Stats))
	}
	return strings.Join(lines, "\n")
}

func sourceLabel(health domain.SourceHealth) string {
	label := badge(health.Status) + " " + valueOr(string(health.Status), "waiting")
	if health.ErrorClass != "" {
		label += " (`" + Truncate(health.ErrorClass, 48) + "`)"
	}
	return label
}

func positionWithUnits(aircraft domain.Aircraft, units domain.UnitSystem) string {
	if !aircraft.HasDistance {
		return "Position unavailable"
	}
	return fmt.Sprintf("%s %s • %03.0f°", compass(aircraft.BearingDegrees), distance(aircraft.DistanceNM, units), aircraft.BearingDegrees)
}

func altitudeWithUnits(aircraft domain.Aircraft, units domain.UnitSystem) string {
	if aircraft.OnGround {
		return "Ground"
	}
	if !aircraft.HasAltitude {
		return "Unknown"
	}
	return unitsFor(units).altitudeFeet(aircraft.AltitudeFeet)
}

func groundSpeedWithUnits(aircraft domain.Aircraft, units domain.UnitSystem) string {
	if !aircraft.HasGroundSpeed {
		return "Unknown"
	}
	return unitsFor(units).speedKts(aircraft.GroundSpeedKts)
}

func trackWithCompass(aircraft domain.Aircraft) string {
	if !aircraft.HasTrack {
		return "Unknown"
	}
	return fmt.Sprintf("%s %03.0f°", compass(aircraft.TrackDegrees), aircraft.TrackDegrees)
}

func verticalRateWithUnits(aircraft domain.Aircraft, units domain.UnitSystem) string {
	if !aircraft.HasVerticalRate {
		return "Unknown"
	}
	if aircraft.VerticalRateFPM >= -64 && aircraft.VerticalRateFPM <= 64 {
		return "Level"
	}
	arrow := "↑"
	if aircraft.VerticalRateFPM < 0 {
		arrow = "↓"
	}
	return arrow + " " + strings.TrimLeft(unitsFor(units).verticalRateFPM(aircraft.VerticalRateFPM), "+-")
}

func distance(valueNM float64, units domain.UnitSystem) string {
	return unitsFor(units).distanceNM(valueNM)
}

func compass(degrees float64) string {
	directions := [...]string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}
	index := int((degrees+22.5)/45) % len(directions)
	if index < 0 {
		index += len(directions)
	}
	return directions[index]
}

func conciseDuration(value time.Duration) string {
	if value < time.Second {
		return "<1s"
	}
	value = value.Round(time.Second)
	if value >= time.Hour {
		hours := int(value / time.Hour)
		minutes := int(value % time.Hour / time.Minute)
		if minutes == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	if value >= time.Minute {
		if value%time.Minute == 0 {
			return fmt.Sprintf("%dm", int(value/time.Minute))
		}
		return fmt.Sprintf("%dm %ds", int(value/time.Minute), int(value%time.Minute/time.Second))
	}
	return value.String()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return "Unknown"
}

func valueOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return strings.TrimSpace(value)
}

func nonEmpty(values ...string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			result = append(result, strings.TrimSpace(value))
		}
	}
	if len(result) == 0 {
		return []string{"Unavailable"}
	}
	return result
}

func airportLabel(airport domain.Airport) string {
	return PlainText(firstNonEmpty(airport.ICAO, airport.IATA, airport.Name, "Unknown"))
}

func airportSummary(airport domain.Airport) string {
	parts := nonEmpty(airportLabel(airport), PlainText(airport.Municipality), PlainText(airport.CountryCode))
	return strings.Join(parts, " • ")
}

func routeText(route domain.Route) string {
	text := airportLabel(route.Origin) + " → " + airportLabel(route.Destination)
	if route.Midpoint != nil {
		text = airportLabel(route.Origin) + " → " + airportLabel(*route.Midpoint) + " → " + airportLabel(route.Destination)
	}
	return text
}

func squawkMeaning(code string) string {
	return PlainText(code) + " — " + domain.SquawkMeaning(code)
}

func metricLabel(metric string) string {
	switch metric {
	case "altitude":
		return "altitude"
	case "speed":
		return "ground speed"
	case "messages":
		return "messages"
	case "signal":
		return "signal"
	default:
		return "distance"
	}
}

func metricValueWithUnits(aircraft domain.Aircraft, metric string, units domain.UnitSystem) string {
	switch metric {
	case "altitude":
		return altitudeWithUnits(aircraft, units)
	case "speed":
		return groundSpeedWithUnits(aircraft, units)
	case "messages":
		return fmt.Sprintf("%d msgs", aircraft.Messages)
	case "signal":
		if !aircraft.HasRSSI {
			return "Signal unavailable"
		}
		return fmt.Sprintf("%.1f dBFS", aircraft.RSSI)
	default:
		return positionWithUnits(aircraft, units)
	}
}

func section(name, value string) discord.EmbedField {
	return discord.EmbedField{Name: name, Value: value, Inline: ptr(false)}
}

func aircraftRowFieldsWithUnits(aircraft []domain.Aircraft, startIndex int, units domain.UnitSystem) []discord.EmbedField {
	fields := make([]discord.EmbedField, 0, len(aircraft))
	for index, item := range aircraft {
		identity := firstNonEmpty(item.Callsign, item.Registration, item.ICAO)
		name := fmt.Sprintf("%02d   %s", startIndex+index+1, Truncate(PlainText(identity), 40))
		if item.HasDistance {
			name += "   ·   " + distance(item.DistanceNM, units) + " " + compass(item.BearingDegrees)
		}
		if domain.EmergencyActive(item) {
			name = "🔴 " + name + " · Emergency"
		}
		data := []string{}
		if identity != item.ICAO {
			data = append(data, InlineCode(item.ICAO))
		}
		if facts := flightFacts(item, units); facts != "" {
			data = append(data, facts)
		}
		if item.Seen > 15*time.Second {
			data = append(data, "Stale · "+conciseDuration(item.Seen)+" old")
		}
		value := strings.Join(data, "  ·  ")
		if value == "" {
			value = "Waiting for flight details"
		}
		fields = append(fields, section(name, value))
	}
	return fields
}

func moderationStatusIcon(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "succeeded", "complete", "completed":
		return "🟢"
	case "failed":
		return "🔴"
	case "pending":
		return "🟡"
	default:
		return "⚪"
	}
}

func emergencyRowFieldsWithUnits(aircraft []domain.Aircraft, startIndex int, units domain.UnitSystem) []discord.EmbedField {
	fields := make([]discord.EmbedField, 0, len(aircraft))
	for index, item := range aircraft {
		name := fmt.Sprintf("%d. %s", startIndex+index+1, PlainText(firstNonEmpty(item.Callsign, item.Registration, item.ICAO)))
		detail := squawkMeaning(item.Squawk)
		if item.Emergency != "" && item.Emergency != "none" {
			detail = strings.ToUpper(item.Emergency)
		}
		value := fmt.Sprintf("`%s` · squawk `%s` · %s\n%s · %s · age %s", PlainText(item.ICAO), PlainText(valueOr(item.Squawk, "????")), detail, positionWithUnits(item, units), altitudeWithUnits(item, units), conciseDuration(item.Seen))
		fields = append(fields, section(name, value))
	}
	return fields
}

func providerFooter(snapshot *domain.Snapshot, enrichment *domain.Enrichment, route *domain.Route, now time.Time) string {
	parts := make([]string, 0, 5)
	if snapshot != nil && (snapshot.ActiveProvider.Known() || snapshot.FeederID == domain.FeederAll) {
		parts = append(parts, liveSource(snapshot))
	} else {
		parts = append(parts, "Source unavailable")
	}
	if snapshot != nil && !snapshot.FetchedAt.IsZero() {
		age := now.Sub(snapshot.FetchedAt)
		if age < 0 {
			age = 0
		}
		parts = append(parts, "Snapshot "+conciseDuration(age)+" old")
	}
	if enrichment != nil && enrichment.Found {
		label := "ADSBDB enrichment"
		if enrichment.Stale {
			label += " stale"
		}
		if !enrichment.FetchedAt.IsZero() {
			age := now.Sub(enrichment.FetchedAt)
			if age < 0 {
				age = 0
			}
			label += " age " + conciseDuration(age)
		}
		parts = append(parts, label)
	}
	selectedRoute := route
	if selectedRoute == nil && enrichment != nil {
		selectedRoute = enrichment.Route
	}
	if selectedRoute != nil {
		if selectedRoute.Source.Known() {
			parts = append(parts, "route "+string(selectedRoute.Source))
		}
		if selectedRoute.Attribution != "" {
			parts = append(parts, PlainText(selectedRoute.Attribution))
		}
	}
	return Truncate(strings.Join(uniqueStrings(parts), " • "), 2048)
}

func aircraftProviderFooter(aircraft domain.Aircraft, snapshot *domain.Snapshot, enrichment *domain.Enrichment, route *domain.Route, now time.Time) string {
	if snapshot != nil && snapshot.ActiveProvider.Known() {
		return providerFooter(snapshot, enrichment, route, now)
	}
	fallback := domain.Snapshot{}
	if snapshot != nil {
		fallback = *snapshot
	}
	if aircraft.Provider.Known() {
		fallback.ActiveProvider = aircraft.Provider
	}
	return providerFooter(&fallback, enrichment, route, now)
}

func aircraftListFooter(aircraft []domain.Aircraft) string {
	providers := make([]string, 0, 2)
	maxAge := time.Duration(0)
	for _, item := range aircraft {
		if item.Provider.Known() {
			providers = append(providers, string(item.Provider))
		}
		if item.Seen > maxAge {
			maxAge = item.Seen
		}
	}
	providers = uniqueStrings(providers)
	providerText := "live provider unknown"
	if len(providers) > 0 {
		providerText = "live " + strings.Join(providers, ", ")
	}
	return providerText + " • observations up to " + conciseDuration(maxAge) + " old"
}

func uniqueStrings(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func ptr[T any](value T) *T { return &value }
