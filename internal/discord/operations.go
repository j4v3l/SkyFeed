package discord

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/enrichment"
	"github.com/j4v3l/SkyFeed/internal/privacy"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/weather/aviationweather"
)

var squawkPattern = regexp.MustCompile(`^[0-7]{4}$`)

type RouteProvider interface {
	CachedRoute(callsign string) (domain.Route, bool, error)
	CachedAirport(code string) (domain.Airport, bool, error)
	LookupRoute(ctx context.Context, request enrichment.RouteRequest) (domain.Route, error)
	LookupAirport(ctx context.Context, code string) (domain.Airport, error)
	EnqueueRoute(request enrichment.RouteRequest) enrichment.AdmissionResult
	EnqueueAirport(code string) enrichment.AdmissionResult
}

type WeatherProvider interface {
	Lookup(ctx context.Context, icao string) (aviationweather.Observation, error)
}

type WeatherStationProvider interface {
	WeatherProvider
	LookupAt(ctx context.Context, requestedICAO, reportingStationICAO string) (aviationweather.Observation, error)
}

type DirectoryProvider interface {
	LookupAirline(ctx context.Context, code string) (domain.Airline, error)
	LookupCallsign(ctx context.Context, callsign string) (domain.Enrichment, error)
	LookupModeS(ctx context.Context, hex string) (string, error)
	LookupNNumber(ctx context.Context, registration string) (string, error)
}

func (router *Router) SetRoutes(provider RouteProvider) { router.routes = provider }
func (router *Router) SetWeather(provider WeatherProvider) {
	router.weather = provider
}
func (router *Router) SetDirectory(provider DirectoryProvider) { router.directory = provider }
func (router *Router) SetPrivacyDisclosure(disclosure privacy.Disclosure) {
	router.privacy = disclosure.Clone()
}

func (router *Router) handleRoute(request CommandRequest, responder InteractionResponder, snapshot *domain.Snapshot) error {
	if router.routes == nil {
		return responder.CreateMessage(errorMessage("Route enrichment is not configured."))
	}
	flight := strings.ToUpper(strings.TrimSpace(request.Strings["flight"]))
	aircraft, ok := findAircraft(snapshot, flight)
	if !ok {
		return responder.CreateMessage(errorMessage("That aircraft is not currently visible. Choose a live aircraft from autocomplete."))
	}
	callsign := strings.ToUpper(strings.TrimSpace(aircraft.Callsign))
	if callsign == "" {
		return responder.CreateMessage(errorMessage("This aircraft has no callsign, so a route cannot be resolved."))
	}
	if !aircraft.HasPosition {
		return responder.CreateMessage(errorMessage("This aircraft has no public position, so a route cannot be resolved."))
	}
	routeRequest := enrichment.RouteRequest{Callsign: callsign, Latitude: aircraft.Latitude, Longitude: aircraft.Longitude}
	route, found, err := router.routes.CachedRoute(callsign)
	if err != nil {
		return responder.CreateMessage(errorMessage("Route data is temporarily unavailable. Try again shortly."))
	}
	if found {
		return responder.CreateMessage(router.routeMessage(request, route, aircraft))
	}
	_ = responder.CreateMessage(render.SafeMessage(render.LookingUp("Route", callsign, router.now()), false))
	router.routes.EnqueueRoute(routeRequest)
	lookupContext, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	route, err = router.routes.LookupRoute(lookupContext, routeRequest)
	if errors.Is(err, enrichment.ErrNotFound) {
		return responder.UpdateMessage(messageUpdate(errorMessage("No route is available for this callsign right now.")))
	}
	if err != nil {
		return responder.UpdateMessage(messageUpdate(errorMessage("Route lookup is temporarily unavailable. Try again shortly.")))
	}
	return responder.UpdateMessage(messageUpdate(router.routeMessage(request, route, aircraft)))
}

func (router *Router) handleAirport(request CommandRequest, responder InteractionResponder) error {
	reference, problem := router.chooseAirport(request.Strings["code"], requestFeederID(request))
	if problem != "" {
		if strings.TrimSpace(request.Strings["code"]) == "" {
			return router.missingAirport(request, responder)
		}
		return responder.CreateMessage(errorMessage(problem))
	}
	code := reference.ICAO
	if router.routes == nil || reference.HasPosition {
		message, err := router.newAirportMessage(request, reference)
		if err != nil {
			return responder.CreateMessage(errorMessage(err.Error()))
		}
		return responder.CreateMessage(message)
	}
	airport, found, err := router.routes.CachedAirport(code)
	if err != nil {
		return responder.CreateMessage(errorMessage("Airport data is temporarily unavailable. Try again shortly."))
	}
	if !found {
		_ = responder.CreateMessage(render.SafeMessage(render.LookingUp("Airport", code, router.now()), false))
		router.routes.EnqueueAirport(code)
		lookupContext, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		airport, err = router.routes.LookupAirport(lookupContext, code)
		if errors.Is(err, enrichment.ErrNotFound) {
			message, messageErr := router.newAirportMessage(request, domain.Airport{ICAO: code})
			if messageErr != nil {
				return responder.UpdateMessage(messageUpdate(errorMessage(messageErr.Error())))
			}
			return responder.UpdateMessage(messageUpdate(message))
		}
		if err != nil {
			return responder.UpdateMessage(messageUpdate(errorMessage("Airport lookup is temporarily unavailable. Try again shortly.")))
		}
		message, messageErr := router.newAirportMessage(request, airport)
		if messageErr != nil {
			return responder.UpdateMessage(messageUpdate(errorMessage(messageErr.Error())))
		}
		return responder.UpdateMessage(messageUpdate(message))
	}
	message, err := router.newAirportMessage(request, airport)
	if err != nil {
		return responder.CreateMessage(errorMessage(err.Error()))
	}
	return responder.CreateMessage(message)
}

func (router *Router) newAirportMessage(request CommandRequest, airport domain.Airport) (disgocord.MessageCreate, error) {
	code := strings.ToUpper(strings.TrimSpace(firstNonEmpty(airport.ICAO, request.Strings["code"])))
	session, err := router.sessions.Create(request.UserID, request.GuildID, request.ChannelID, "airport", "", code, "")
	if err != nil {
		return disgocord.MessageCreate{}, errors.New("too many active views; close an older SkyFeed view and try again")
	}
	session.Center = airport
	session.Units = router.effectiveUnits(request.GuildID, request.UserID)
	session.FeederID = requestFeederID(request)
	if err := router.sessions.Update(session); err != nil {
		return disgocord.MessageCreate{}, err
	}
	return router.airportMessage(session, airport), nil
}

func (router *Router) airportMessage(session Session, airport domain.Airport) disgocord.MessageCreate {
	overviewID, _ := CustomID(session.ID, "overview")
	refreshID, _ := CustomID(session.ID, "refresh")
	closeID, _ := CustomID(session.ID, "close")
	weatherStation := router.weatherStation(session.FeederID, session.Query)
	weather := router.lookupWeatherViewAt(session.Query, weatherStation)
	activity := domain.AirportActivity{}
	if router.activity != nil {
		candidate := router.activity.Activity()
		if scoped, ok := router.activity.(FeederAirportActivityProvider); ok {
			scope := session.FeederID
			if scope == domain.FeederAll && session.Query == router.referenceAirport(domain.FeederLocal).ICAO {
				scope = domain.FeederLocal
			}
			candidate = scoped.ActivityFor(scope)
		}
		if strings.EqualFold(candidate.AirportCode, session.Query) {
			activity = candidate
		}
	}
	message := render.SafeMessage(render.AirportDashboard(airport, weather, activity, session.Action, router.now(), session.Units), false)
	primary := []disgocord.InteractiveComponent{}
	if session.Action != "" {
		primary = append(primary, disgocord.NewPrimaryButton("Overview", overviewID))
	} else if airport.HasPosition {
		primary = append(primary, shortcut(session.ID, "open-radar", "Radar", "📡").WithStyle(disgocord.ButtonStylePrimary), shortcut(session.ID, "open-traffic", "Traffic", ""))
	}
	primary = append(primary, disgocord.NewSecondaryButton("Refresh", refreshID), disgocord.NewSecondaryButton("Close", closeID))
	message = message.AddActionRow(primary...)
	options := []disgocord.StringSelectMenuOption{
		disgocord.NewStringSelectMenuOption("Weather report", "weather-details").WithEmoji(disgocord.NewComponentEmoji("🌤️")).WithDescription("Plain-language conditions plus raw METAR and TAF"),
	}
	placeholder := "Weather report…"
	if activity.Configured {
		placeholder = "Weather & activity…"
		options = append(options, disgocord.NewStringSelectMenuOption("Arrivals & departures", "activity").WithEmoji(disgocord.NewComponentEmoji("🛬")).WithDescription("Likely movements inferred from local ADS-B"))
	}
	actionsID, _ := CustomID(session.ID, "airport-actions")
	message = message.AddActionRow(disgocord.NewStringSelectMenu(actionsID, placeholder, options...))
	return router.withAirports(message, session, "Switch airports…", router.airportOptions(session))
}

func (router *Router) lookupWeatherView(code string) render.WeatherView {
	return router.lookupWeatherViewAt(code, "")
}

func (router *Router) lookupWeatherViewAt(code, reportingStation string) render.WeatherView {
	if router.weather == nil {
		return render.WeatherView{METARStatus: "unavailable", TAFStatus: "unavailable", UpstreamFailed: true}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var observation aviationweather.Observation
	var err error
	if provider, ok := router.weather.(WeatherStationProvider); ok && strings.TrimSpace(reportingStation) != "" {
		observation, err = provider.LookupAt(ctx, code, reportingStation)
	} else {
		observation, err = router.weather.Lookup(ctx, code)
	}
	if err != nil {
		return render.WeatherView{METARStatus: "unavailable", TAFStatus: "unavailable", UpstreamFailed: true}
	}
	clouds := make([]render.WeatherCloudView, 0, len(observation.Clouds))
	for _, cloud := range observation.Clouds {
		clouds = append(clouds, render.WeatherCloudView{Cover: cloud.Cover, BaseFeet: cloud.BaseFeet, HasBase: cloud.HasBase})
	}
	return render.WeatherView{
		RequestedICAO: observation.RequestedICAO, ReportingICAO: observation.ReportingICAO,
		StationStatus: observation.StationStatus, StationDistanceNM: observation.StationDistanceNM, HasStationDistance: observation.HasStationDistance,
		METAR: observation.METAR, TAF: observation.TAF, FlightCategory: observation.FlightCategory,
		METARStatus: observation.METARStatus, TAFStatus: observation.TAFStatus, ObservedAt: observation.ObservedAt, FetchedAt: observation.FetchedAt,
		Stale: observation.Stale, Attribution: observation.Attribution,
		WindDirectionDegrees: observation.WindDirectionDegrees, WindVariable: observation.WindVariable,
		WindSpeedKts: observation.WindSpeedKts, WindGustKts: observation.WindGustKts, HasWind: observation.HasWind,
		VisibilitySM: observation.VisibilitySM, VisibilityAtLeast: observation.VisibilityAtLeast, VisibilityLessThan: observation.VisibilityLessThan, HasVisibility: observation.HasVisibility,
		TemperatureC: observation.TemperatureC, DewpointC: observation.DewpointC,
		HasTemperature: observation.HasTemperature, HasDewpoint: observation.HasDewpoint,
		AltimeterInHg: observation.AltimeterInHg, HasAltimeter: observation.HasAltimeter,
		Clouds: clouds, Conditions: append([]string(nil), observation.Conditions...),
	}
}

func (router *Router) routeMessage(request CommandRequest, route domain.Route, aircraft domain.Aircraft) disgocord.MessageCreate {
	id := requestFeederID(request)
	weather := func(a *domain.Airport) render.WeatherView {
		code := strings.TrimSpace(a.ICAO)
		if code == "" {
			code = a.IATA
		}
		if local := catalogAirport(code); local.HasPosition {
			if a.Municipality == "" {
				a.Municipality = local.Municipality
			}
			if a.Name == "" {
				a.Name = local.Name
			}
			a.ICAO = local.ICAO
		}
		if _, ok := enrichment.NormalizeAirportCode(a.ICAO); !ok || router.weather == nil {
			return render.WeatherView{}
		}
		return router.lookupWeatherViewAt(a.ICAO, router.weatherStation(id, a.ICAO))
	}
	origin, dest := weather(&route.Origin), weather(&route.Destination)
	message := render.SafeMessage(render.FlightRoute(route, aircraft, origin, dest, router.effectiveUnits(request.GuildID, request.UserID), router.now()), false)
	options := airportSelectOptions(route)
	if len(options) == 0 {
		return message
	}
	session, err := router.sessions.Create(request.UserID, request.GuildID, request.ChannelID, "route", "", aircraft.ICAO, "")
	if err != nil {
		return message
	}
	session.FeederID = id
	return router.withAirports(message, session, "Open airport weather…", options).AddActionRow(shortcut(session.ID, "close", "Close", ""))
}

func (router *Router) handleAirline(request CommandRequest, responder InteractionResponder, snapshot *domain.Snapshot) error {
	code := strings.ToUpper(strings.TrimSpace(request.Strings["code"]))
	if len(code) < 2 || len(code) > 3 {
		return responder.CreateMessage(errorMessage("Enter a 2-character IATA or 3-character ICAO airline code."))
	}
	airline := domain.Airline{ICAO: code, IATA: code}
	if router.directory != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if value, err := router.directory.LookupAirline(ctx, code); err == nil {
			airline = value
		}
		cancel()
	}
	visible := visibleAirlineFlights(snapshot, airline, code)
	return responder.CreateMessage(render.SafeMessage(render.AirlineWithUnits(airline, visible, router.now(), router.effectiveUnits(request.GuildID, request.UserID)), false))
}

func visibleAirlineFlights(snapshot *domain.Snapshot, airline domain.Airline, code string) []domain.Aircraft {
	if snapshot == nil {
		return nil
	}
	prefixes := make([]string, 0, 2)
	for _, prefix := range []string{strings.ToUpper(strings.TrimSpace(airline.ICAO)), strings.ToUpper(strings.TrimSpace(airline.IATA)), strings.ToUpper(strings.TrimSpace(code))} {
		if prefix == "" {
			continue
		}
		exists := false
		for _, seen := range prefixes {
			if seen == prefix {
				exists = true
				break
			}
		}
		if !exists {
			prefixes = append(prefixes, prefix)
		}
	}
	matches := make([]domain.Aircraft, 0)
	for _, aircraft := range snapshot.Aircraft {
		callsign := strings.ToUpper(strings.TrimSpace(aircraft.Callsign))
		if callsign == "" {
			continue
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(callsign, prefix) {
				matches = append(matches, aircraft)
				break
			}
		}
	}
	return matches
}

func (router *Router) handleSquawk(request CommandRequest, responder InteractionResponder, snapshot *domain.Snapshot) error {
	code := strings.TrimSpace(request.Strings["code"])
	if !squawkPattern.MatchString(code) {
		return responder.CreateMessage(errorMessage("Squawk codes must be exactly four octal digits (0–7)."))
	}
	session, err := router.sessions.Create(request.UserID, request.GuildID, request.ChannelID, "squawk", "", code, "")
	if err != nil {
		return responder.CreateMessage(errorMessage("Too many active views. Close an older SkyFeed view and try again."))
	}
	session.PageSize = render.DefaultPageSize
	session.Units = router.effectiveUnits(request.GuildID, request.UserID)
	session.FeederID = requestFeederID(request)
	if err := router.sessions.Update(session); err != nil {
		return err
	}
	message, err := router.squawkMessage(session, snapshot)
	if err != nil {
		return err
	}
	return responder.CreateMessage(message)
}

func (router *Router) handleEmergency(request CommandRequest, responder InteractionResponder, snapshot *domain.Snapshot) error {
	session, err := router.sessions.Create(request.UserID, request.GuildID, request.ChannelID, "emergency", "distance", "", "")
	if err != nil {
		return responder.CreateMessage(errorMessage("Too many active views. Close an older SkyFeed view and try again."))
	}
	session.PageSize = boundedInt(request.Ints["limit"], 1, 25, render.DefaultPageSize)
	session.Units = router.effectiveUnits(request.GuildID, request.UserID)
	session.FeederID = requestFeederID(request)
	if err := router.sessions.Update(session); err != nil {
		return err
	}
	message, err := router.emergencyMessage(session, snapshot)
	if err != nil {
		return err
	}
	return responder.CreateMessage(message)
}

func (router *Router) handleTraffic(request CommandRequest, responder InteractionResponder, snapshot *domain.Snapshot) error {
	reference, problem := router.chooseAirport(request.Strings["airport"], requestFeederID(request))
	if problem != "" {
		if strings.TrimSpace(request.Strings["airport"]) == "" {
			return router.missingAirport(request, responder)
		}
		return responder.CreateMessage(errorMessage(problem))
	}
	airport := reference.ICAO
	if !reference.HasPosition {
		return responder.CreateMessage(errorMessage(airportUnavailable(airport)))
	}
	radius, provided := request.Floats["radius-nm"]
	if provided && (math.IsNaN(radius) || radius < 1 || radius > 250) {
		return responder.CreateMessage(errorMessage("Choose a radius between 1 and 250 nautical miles."))
	}
	if !provided {
		if router.privacy.RadiusNM > 0 {
			radius = float64(router.privacy.RadiusNM)
		} else {
			radius = 50
		}
	}
	session, err := router.sessions.Create(request.UserID, request.GuildID, request.ChannelID, "traffic", "distance", airport, "")
	if err != nil {
		return responder.CreateMessage(errorMessage("Too many active views. Close an older SkyFeed view and try again."))
	}
	session.PageSize = boundedInt(request.Ints["limit"], 1, 25, render.DefaultPageSize)
	session.RadiusNM = radius
	session.TrafficFilter = request.Strings["filter"]
	session.Center = reference
	session.Units = router.effectiveUnits(request.GuildID, request.UserID)
	session.FeederID = requestFeederID(request)
	if err := router.sessions.Update(session); err != nil {
		return err
	}
	message, err := router.trafficMessage(session, snapshot)
	if err != nil {
		return err
	}
	return responder.CreateMessage(message)
}

func (router *Router) handleTop(request CommandRequest, responder InteractionResponder, snapshot *domain.Snapshot) error {
	metric := normalizedTopMetric(request.Strings["metric"])
	limit := boundedInt(request.Ints["limit"], 1, 25, render.DefaultPageSize)
	if request.Subcommand == "traffic" {
		if !isRouteRankingMetric(metric) {
			return router.respondError(responder, "Choose a historical traffic metric for `/top traffic`.")
		}
		return router.handleRouteTop(request, responder, metric, limit)
	}
	if request.Subcommand != "live" || isRouteRankingMetric(metric) {
		return router.respondError(responder, "Choose a live metric for `/top live`.")
	}
	aircraft := topAircraft(snapshot, metric, limit)
	return responder.CreateMessage(render.SafeMessage(render.TopWithUnits(aircraft, metric, limit, router.now(), router.effectiveUnits(request.GuildID, request.UserID)), false))
}

func (router *Router) handleRouteTop(request CommandRequest, responder InteractionResponder, metric string, limit int) error {
	if router.repository == nil {
		return router.respondError(responder, "Route rankings require SQLite persistence to be enabled.")
	}
	if router.routes == nil {
		return router.respondError(responder, "Route rankings require adsb.lol route enrichment to be enabled.")
	}
	period := normalizedRouteRankingPeriod(request.Strings["period"])
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rows, err := router.repository.TopRouteRankingsForScope(ctx, request.GuildID, requestFeederID(request), metric, period, limit, router.domesticCountry())
	if err != nil {
		return router.respondError(responder, err.Error())
	}
	return responder.CreateMessage(render.SafeMessage(render.TopRouteRankings(metric, period, rows, limit, router.now()), false))
}

func (router *Router) respondError(responder InteractionResponder, description string) error {
	return responder.CreateMessage(render.SafeMessage(render.Error(description, router.now()), false))
}

func (router *Router) handlePrivacy(request CommandRequest, responder InteractionResponder) error {
	return responder.CreateMessage(render.SafeMessage(render.PrivacyWithUnits(router.publicDisclosure(), router.effectiveUnits(request.GuildID, request.UserID)), true))
}

func (router *Router) squawkMessage(session Session, snapshot *domain.Snapshot) (disgocord.MessageCreate, error) {
	aircraft := squawkAircraft(snapshot, session.Query)
	sortAircraft(aircraft, "distance")
	return router.pagedAircraftMessage(session, render.SquawkWithUnits(aircraft, session.Query, session.Page, session.PageSize, router.now(), session.Units), aircraft)
}

func (router *Router) emergencyMessage(session Session, snapshot *domain.Snapshot) (disgocord.MessageCreate, error) {
	now := router.now()
	window, live := snapshot.LiveObservationWindow(now)
	var aircraft []domain.Aircraft
	if live {
		aircraft = slices.DeleteFunc(emergencyAircraft(snapshot), func(a domain.Aircraft) bool { return a.Seen > window })
		sortAircraft(aircraft, session.Sort)
	}
	card := render.EmergencyWithUnits(aircraft, session.Page, session.PageSize, now, session.Units)
	if !live {
		card.Color = render.Muted
		card.Description = "No fresh receiver data. Emergency status is unavailable."
	}
	return router.pagedAircraftMessage(session, card, aircraft)
}

func (router *Router) trafficMessage(session Session, snapshot *domain.Snapshot) (disgocord.MessageCreate, error) {
	now := router.now()
	aircraft, available := radarAircraft(snapshot, session.Center, session.RadiusNM, now)
	aircraft, filter := trafficFilter(session, aircraft)
	card := render.TrafficWithUnits(aircraft, session.Query, session.RadiusNM, session.Page, session.PageSize, now, session.Units)
	if !available {
		card.Color = render.Muted
		card.Description = "Waiting for fresh aircraft positions. Try **Refresh** shortly."
	} else if len(aircraft) == 0 && session.TrafficFilter != "" && session.TrafficFilter != "all" {
		card.Description = "No flights match this filter. Choose **All aircraft** to see the full list."
	}
	message, err := router.pagedAircraftMessage(session, card, aircraft)
	if err == nil && filter != nil {
		message = message.AddActionRow(*filter)
	}
	return message, err
}

func (router *Router) pagedAircraftMessage(session Session, embed disgocord.Embed, aircraft []domain.Aircraft) (disgocord.MessageCreate, error) {
	_, _, page, maxPage := render.PageBounds(len(aircraft), session.Page, session.PageSize)
	session.Page = page
	message := router.pagedControls(render.SafeMessage(embed, false), session, maxPage)
	return router.withFlightChoices(message, session, aircraft)
}

func squawkAircraft(snapshot *domain.Snapshot, code string) []domain.Aircraft {
	if snapshot == nil || code == "" {
		return []domain.Aircraft{}
	}
	result := make([]domain.Aircraft, 0)
	for _, aircraft := range snapshot.Aircraft {
		if aircraft.Squawk == code {
			result = append(result, aircraft)
		}
	}
	return result
}

func emergencyAircraft(snapshot *domain.Snapshot) []domain.Aircraft {
	if snapshot == nil {
		return []domain.Aircraft{}
	}
	result := make([]domain.Aircraft, 0)
	for _, aircraft := range snapshot.Aircraft {
		if domain.EmergencyActive(aircraft) {
			result = append(result, aircraft)
		}
	}
	return result
}

func trafficAircraft(snapshot *domain.Snapshot, center domain.Airport, radiusNM float64) []domain.Aircraft {
	if snapshot == nil {
		return []domain.Aircraft{}
	}
	if radiusNM <= 0 {
		radiusNM = 50
	}
	result := make([]domain.Aircraft, 0)
	for _, aircraft := range snapshot.Aircraft {
		if !center.HasPosition || !aircraft.HasPosition {
			continue
		}
		aircraft.DistanceNM, aircraft.BearingDegrees = state.DistanceBearing(center.Latitude, center.Longitude, aircraft.Latitude, aircraft.Longitude)
		aircraft.HasDistance = true
		if aircraft.DistanceNM <= radiusNM {
			result = append(result, aircraft)
		}
	}
	return result
}

func topAircraft(snapshot *domain.Snapshot, metric string, limit int) []domain.Aircraft {
	if snapshot == nil || limit < 1 {
		return []domain.Aircraft{}
	}
	aircraft := append([]domain.Aircraft(nil), snapshot.Aircraft...)
	sortAircraft(aircraft, metric)
	if len(aircraft) > limit {
		aircraft = aircraft[:limit]
	}
	return aircraft
}

func normalizedTopMetric(value string) string {
	switch value {
	case "altitude", "speed", "messages", "signal", "routes", "origin-countries", "destination-countries", "airlines", "domestic-airports", "international-airports":
		return value
	default:
		return "distance"
	}
}

func isRouteRankingMetric(metric string) bool {
	switch metric {
	case "routes", "origin-countries", "destination-countries", "airlines", "domestic-airports", "international-airports":
		return true
	default:
		return false
	}
}

func normalizedRouteRankingPeriod(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "7d", "week":
		return "7d"
	case "30d", "month":
		return "30d"
	case "all", "all-time":
		return "all"
	default:
		return "24h"
	}
}

func routeSummary(route domain.Route) string {
	origin := firstNonEmpty(route.Origin.IATA, route.Origin.ICAO)
	destination := firstNonEmpty(route.Destination.IATA, route.Destination.ICAO)
	if origin == "" && destination == "" {
		return ""
	}
	if origin == "" {
		origin = "?"
	}
	if destination == "" {
		destination = "?"
	}
	return fmt.Sprintf("%s→%s", origin, destination)
}
