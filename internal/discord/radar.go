package discord

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
)

func (router *Router) handleRadar(request CommandRequest, responder InteractionResponder, snapshot *domain.Snapshot) error {
	center, problem := router.chooseAirport(request.Strings["airport"], requestFeederID(request))
	if problem != "" {
		if strings.TrimSpace(request.Strings["airport"]) == "" {
			return router.missingAirport(request, responder)
		}
		return responder.CreateMessage(errorMessage(problem))
	}
	if !center.HasPosition {
		return responder.CreateMessage(errorMessage(airportUnavailable(center.ICAO)))
	}
	radius, ok := request.Floats["radius-nm"]
	if !ok {
		radius = 25
	}
	if math.IsNaN(radius) || radius < 1 || radius > 250 {
		return responder.CreateMessage(errorMessage("Choose a radius between 1 and 250 nautical miles."))
	}
	session, err := router.sessions.Create(request.UserID, request.GuildID, request.ChannelID, "radar", "distance", center.ICAO, "")
	if err != nil {
		return responder.CreateMessage(errorMessage("Close an older SkyFeed view and try again."))
	}
	session.Center = center
	session.RadiusNM = radius
	session.TrafficFilter = request.Strings["filter"]
	session.FeederID = requestFeederID(request)
	session.Units = router.effectiveUnits(request.GuildID, request.UserID)
	session.PageSize = 25
	message, err := router.radarMessage(session, snapshot)
	if err == nil {
		err = responder.CreateMessage(message)
	}
	if err != nil {
		router.sessions.Delete(session.ID)
	}
	return err
}

func zoomRadius(radius float64, action string) float64 {
	stops := []float64{1, 2, 5, 10, 15, 25, 50, 100, 150, 250}
	if action == "zoom-in" {
		for _, r := range slices.Backward(stops) {
			if r < radius {
				return r
			}
		}
		return 1
	}
	for _, r := range stops {
		if r > radius {
			return r
		}
	}
	return 250
}

func radarAircraft(snapshot *domain.Snapshot, center domain.Airport, radius float64, now time.Time) ([]domain.Aircraft, bool) {
	horizon, live := snapshot.LiveObservationWindow(now)
	if !live {
		return nil, false
	}
	aircraft := slices.DeleteFunc(trafficAircraft(snapshot, center, radius), func(a domain.Aircraft) bool {
		return max(a.SeenPosition, a.Seen) > horizon
	})
	sortAircraft(aircraft, "distance")
	return aircraft, true
}

func (router *Router) radarMessage(session Session, snapshot *domain.Snapshot) (disgocord.MessageCreate, error) {
	now := router.now()
	aircraft, available := radarAircraft(snapshot, session.Center, session.RadiusNM, now)
	aircraft, filter := trafficFilter(session, aircraft)
	card := render.RadarCard(snapshot, session.Center, session.RadiusNM, aircraft, available, session.Units, now)
	if available && len(aircraft) == 0 && filter != nil {
		caption, _, _ := strings.Cut(card.Description, "\n")
		card.Description = caption + "\nNo flights match this filter. Choose **All aircraft** or zoom out."
	}
	message := render.SafeMessage(card, true)
	if len(aircraft) > 0 {
		pngData, err := render.RadarMap(session.Center.ICAO, session.RadiusNM, aircraft, session.Units)
		if err != nil {
			return disgocord.MessageCreate{}, err
		}
		message = message.WithFiles(disgocord.NewFile("radar.png", fmt.Sprintf("North-up view around %s with %d aircraft. Planes follow their track. Dots have no reported track. Squares mark ground traffic.", session.Center.ICAO, min(len(aircraft), render.RadarLimit)), bytes.NewReader(pngData)))
		message.Embeds[0].Image = &disgocord.EmbedResource{URL: "attachment://radar.png"}
	}
	message = message.AddActionRow(
		shortcut(session.ID, "zoom-in", "Zoom in", "").WithDisabled(session.RadiusNM <= 1),
		shortcut(session.ID, "zoom-out", "Zoom out", "").WithDisabled(session.RadiusNM >= 250),
		shortcut(session.ID, "refresh", "Refresh", "").WithStyle(disgocord.ButtonStylePrimary),
	)
	if filter != nil {
		message = message.AddActionRow(*filter)
	}
	message, err := router.withFlightChoices(message, session, aircraft)
	if err != nil {
		return disgocord.MessageCreate{}, err
	}
	return message.AddActionRow(shortcut(session.ID, "open-traffic", "Traffic list", "✈️"), shortcut(session.ID, "open-airport", "Airport", "📍"), shortcut(session.ID, "close", "Close", "")), nil
}

var trafficModes = []struct {
	id, label string
	include   func(*domain.Aircraft) bool
}{
	{"all", "All aircraft", func(*domain.Aircraft) bool { return true }},
	{"airborne", "In the air", func(a *domain.Aircraft) bool { return !a.OnGround }},
	{"ground", "On the ground", func(a *domain.Aircraft) bool { return a.OnGround }},
	{"climbing", "Climbing", func(a *domain.Aircraft) bool { return !a.OnGround && a.HasVerticalRate && a.VerticalRateFPM > 64 }},
	{"descending", "Descending", func(a *domain.Aircraft) bool { return !a.OnGround && a.HasVerticalRate && a.VerticalRateFPM < -64 }},
}

func validTrafficFilter(value string) bool {
	for _, f := range trafficModes {
		if f.id == value {
			return true
		}
	}
	return false
}

// The input is an airport-relative copy, never a shared receiver snapshot.
// Always count the whole radius so the user can return from an empty filter.
func trafficFilter(session Session, aircraft []domain.Aircraft) ([]domain.Aircraft, *disgocord.StringSelectMenuComponent) {
	active := session.TrafficFilter
	if active == "" {
		active = "all"
	}
	if len(aircraft) == 0 && active == "all" {
		return aircraft, nil
	}
	opts := make([]disgocord.StringSelectMenuOption, 0, len(trafficModes))
	selected := trafficModes[0]
	for _, mode := range trafficModes {
		count := 0
		for i := range aircraft {
			if mode.include(&aircraft[i]) {
				count++
			}
		}
		if mode.id == active {
			selected = mode
		}
		option := disgocord.NewStringSelectMenuOption(fmt.Sprintf("%s  ·  %d", mode.label, count), mode.id).WithDefault(mode.id == active)
		opts = append(opts, option)
	}
	if selected.id != "all" {
		n := 0
		for i := range aircraft {
			if selected.include(&aircraft[i]) {
				aircraft[n] = aircraft[i]
				n++
			}
		}
		aircraft = aircraft[:n]
	}
	id, _ := CustomID(session.ID, "traffic-filter")
	menu := disgocord.NewStringSelectMenu(id, "Filter by flight phase…", opts...)
	return aircraft, &menu
}
