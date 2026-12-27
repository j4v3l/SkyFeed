package discord

import (
	"fmt"
	"strings"
	"unicode/utf8"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/airports"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/enrichment"
	"github.com/j4v3l/SkyFeed/internal/privacy"
)

// A single airport reference anchors aggregate displays. Never average
// receiver positions or show a different feeder's weather override.
func (router *Router) referenceAirport(id domain.FeederID) domain.Airport {
	if id == "" || id == domain.FeederAll {
		id = domain.FeederLocal
	}
	if d, ok := router.feederDescriptor(id); ok {
		if !d.Enabled {
			return domain.Airport{}
		}
		if d.AirportICAO != "" {
			a := catalogAirport(d.AirportICAO)
			if d.HasCenter {
				a.Latitude, a.Longitude, a.HasPosition = d.Latitude, d.Longitude, true
			}
			return a
		}
	}
	if id == domain.FeederLocal && !router.privacy.AutomaticAirport {
		return catalogAirport(router.privacy.PublicAirportCode)
	}
	return domain.Airport{}
}

func catalogAirport(code string) domain.Airport {
	if a, ok := airports.Lookup(code); ok {
		return a
	}
	return domain.Airport{ICAO: strings.ToUpper(strings.TrimSpace(code))}
}

func (router *Router) publicDisclosure() privacy.Disclosure {
	d := router.privacy.Clone()
	if d.AutomaticAirport {
		d.PublicAirportCode = router.referenceAirport(domain.FeederLocal).ICAO
	}
	return d
}

func (router *Router) domesticCountry() string {
	if router.domesticCountryISO != "" {
		return router.domesticCountryISO
	}
	return router.referenceAirport(domain.FeederLocal).CountryCode
}

func (router *Router) chooseAirport(raw string, id domain.FeederID) (domain.Airport, string) {
	code := strings.ToUpper(strings.TrimSpace(raw))
	ref := router.referenceAirport(id)
	if code == "" {
		if ref.ICAO == "" {
			return domain.Airport{}, "No local airport is available yet. Choose an airport by code or search for a city."
		}
		return ref, ""
	}
	if a, ok := airports.Lookup(code); ok {
		if a.ICAO == ref.ICAO {
			return ref, ""
		}
		return a, ""
	}
	if code, ok := enrichment.NormalizeAirportCode(code); ok {
		if code == ref.ICAO {
			return ref, ""
		}
		if router.routes != nil {
			if cached, found, err := router.routes.CachedAirport(code); err == nil && found && cached.ICAO == code && cached.HasPosition {
				return cached, ""
			}
		}
		return domain.Airport{ICAO: code}, ""
	}
	return domain.Airport{}, "Choose a suggestion, a four-letter ICAO code or a three-letter IATA code."
}

func (router *Router) weatherStation(id domain.FeederID, code string) string {
	if id == "" || id == domain.FeederAll {
		id = domain.FeederLocal
	}
	if d, ok := router.feederDescriptor(id); ok && d.Enabled && strings.EqualFold(d.AirportICAO, code) {
		return d.WeatherStationICAO
	}
	return ""
}

func (router *Router) autocompleteAirports(request AutocompleteRequest, responder InteractionResponder, query string) error {
	choices := make([]disgocord.AutocompleteChoice, 0, 25)
	seen := make(map[string]bool)
	add := func(a domain.Airport, home bool) {
		if len(choices) >= 25 {
			return
		}
		code, ok := enrichment.NormalizeAirportCode(a.ICAO)
		if !ok || seen[code] {
			return
		}
		title := code
		if a.IATA != "" {
			title += " / " + a.IATA
		}
		if text := firstNonEmpty(a.Municipality, a.Name); text != "" {
			title += " · " + text
		}
		if home {
			label := "Local"
			if id := domain.FeederID(request.Feeder); id != "" && id != domain.FeederLocal && id != domain.FeederAll {
				label = "Feeder"
			}
			title = label + " · " + title
		}
		seen[code] = true
		choices = append(choices, disgocord.AutocompleteChoiceString{Name: render.Truncate(title, 100), Value: code})
	}
	id := domain.FeederID(request.Feeder)
	home := router.referenceAirport(id)
	matches := func(a domain.Airport) bool {
		return query == "" || strings.Contains(strings.ToUpper(strings.Join([]string{a.ICAO, a.IATA, a.Municipality, a.Name, a.CountryCode}, " ")), query)
	}
	if matches(home) {
		add(home, true)
	}
	if query == "" {
		for _, a := range airports.Alternatives(home.ICAO, 5) {
			add(a, false)
		}
	}
	if query != "" {
		for _, a := range airports.Search(query, 25) {
			add(a, a.ICAO == home.ICAO)
		}
	}
	if router.routes != nil && len(choices) < 25 {
		if snapshot := router.snapshotForSession(Session{FeederID: id}); snapshot != nil {
			for _, aircraft := range snapshot.Aircraft[:min(len(snapshot.Aircraft), 500)] {
				if len(choices) >= 25 {
					break
				}
				if aircraft.Callsign == "" || !aircraft.HasPosition {
					continue
				}
				route, found, _ := router.routes.CachedRoute(strings.ToUpper(strings.TrimSpace(aircraft.Callsign)))
				if !found {
					continue
				}
				if matches(route.Origin) {
					add(route.Origin, false)
				}
				if matches(route.Destination) {
					add(route.Destination, false)
				}
				if route.Midpoint != nil && matches(*route.Midpoint) {
					add(*route.Midpoint, false)
				}
			}
		}
	}
	if len(query) == 4 {
		add(domain.Airport{ICAO: query}, false)
	}
	return responder.Autocomplete(choices)
}

func airportUnavailable(code string) string {
	return fmt.Sprintf("No public reference point is available for %s. Choose a scheduled-service airport.", code)
}

func (router *Router) airportOptions(session Session) []disgocord.StringSelectMenuOption {
	options := []disgocord.StringSelectMenuOption{}
	home := router.referenceAirport(session.FeederID)
	add := func(a domain.Airport, local bool) {
		if a.ICAO == "" || a.ICAO == session.Query {
			return
		}
		title := a.ICAO
		if a.Municipality != "" {
			title += "  ·  " + a.Municipality
		}
		description := a.Name
		if local {
			description = "Return to the local airport"
		}
		option := disgocord.NewStringSelectMenuOption(render.Truncate(title, 96), a.ICAO)
		if description != "" {
			option = option.WithDescription(render.Truncate(description, 96))
		}
		if local {
			option = option.WithEmoji(disgocord.NewComponentEmoji("📍"))
		}
		options = append(options, option)
	}
	add(home, true)
	for _, a := range airports.Alternatives(session.Query, 5) {
		if a.ICAO != home.ICAO {
			add(a, false)
		}
	}
	return options
}

// Restrict subsequent selections to the exact codes offered in this view,
// even if the local airport or cached route changes in the meantime.
func (router *Router) withAirports(message disgocord.MessageCreate, session Session, placeholder string, options []disgocord.StringSelectMenuOption) disgocord.MessageCreate {
	allowSearch := session.View == "airport"
	if len(options) == 0 && session.AirportChoices[0] == "" && !allowSearch {
		return message
	}
	session.AirportChoices = [6]string{}
	options = options[:min(len(options), len(session.AirportChoices))]
	for i, o := range options {
		session.AirportChoices[i] = o.Value
	}
	if err := router.sessions.Update(session); err != nil {
		return message
	}
	if allowSearch {
		if len(options) == 0 {
			return message.AddActionRow(shortcut(session.ID, "find-airport", "Find airport", "🔎"))
		}
		options = append(options, disgocord.NewStringSelectMenuOption("Find another airport", "search").
			WithDescription("Search by city, name, ICAO or IATA code").WithEmoji(disgocord.NewComponentEmoji("🔎")))
	} else if len(options) == 0 {
		return message
	}
	id, _ := CustomID(session.ID, "airport")
	return message.AddActionRow(disgocord.NewStringSelectMenu(id, placeholder, options...))
}

const searchView = "airport-search"

func canSearchAirport(view string) bool {
	return view == "guide" || view == "airport" || view == searchView
}

func airportSearchForm(responder InteractionResponder, session Session) error {
	if !canSearchAirport(session.View) {
		return responder.CreateMessage(errorMessage("Open the airport card or help menu to search."))
	}
	id, _ := CustomID(session.ID, searchView)
	input := disgocord.NewShortTextInput("airport").WithRequired(true).WithMinLength(2).WithMaxLength(64).
		WithPlaceholder("Oklahoma City, Heathrow, OKC or EGLL")
	return responder.ShowModal(disgocord.NewModalCreate(id, "Find an airport").AddLabel("City, airport name or code", input))
}

// The free-text query is matched only against the embedded catalog. Never
// forward a search term, which could be a place name, to a weather provider.
func (router *Router) searchAirport(request ModalRequest, responder InteractionResponder, sessionID string) error {
	session, err := router.sessions.Get(sessionID, request.UserID, request.GuildID, request.ChannelID)
	if err != nil || !canSearchAirport(session.View) {
		return responder.CreateMessage(errorMessage("This search has expired. Open the airport or help menu again."))
	}
	query := strings.Join(strings.Fields(request.Values["airport"]), " ")
	if size := utf8.RuneCountInString(query); size < 2 || size > 64 {
		return responder.CreateMessage(errorMessage("Enter a city, airport name or code between 2 and 64 characters."))
	}
	if airport, ok := airports.Lookup(query); ok {
		return router.handleAirport(CommandRequest{GuildID: request.GuildID, UserID: request.UserID, ChannelID: request.ChannelID,
			Strings: map[string]string{"code": airport.ICAO, "feeder": string(session.FeederID)}}, privateResponder{responder})
	}
	matches := airports.Search(query, len(session.AirportChoices)+1)
	return router.airportResults(responder, session, matches, true)
}

func (router *Router) missingAirport(request CommandRequest, responder InteractionResponder) error {
	return router.airportResults(responder, Session{GuildID: request.GuildID, UserID: request.UserID, ChannelID: request.ChannelID, FeederID: requestFeederID(request)}, nil, false)
}

func (router *Router) airportResults(responder InteractionResponder, parent Session, matches []domain.Airport, searched bool) error {
	session, err := router.sessions.Create(parent.UserID, parent.GuildID, parent.ChannelID, searchView, "", "", "")
	if err != nil {
		return responder.CreateMessage(errorMessage("Close an older SkyFeed view and try again."))
	}
	session.FeederID = parent.FeederID
	if err := router.sessions.Update(session); err != nil {
		router.sessions.Delete(session.ID)
		return err
	}
	limit := min(len(matches), len(session.AirportChoices))
	card := render.AirportSearch(searched, limit, len(matches) > limit, router.now())
	message := render.SafeMessage(card, true)
	if limit > 0 {
		options := make([]disgocord.StringSelectMenuOption, 0, limit)
		for _, a := range matches[:limit] {
			title := a.ICAO
			if a.IATA != "" {
				title += " / " + a.IATA
			}
			title += "  ·  " + strings.Trim(a.Municipality+", "+a.CountryCode, ", ")
			o := disgocord.NewStringSelectMenuOption(render.Truncate(title, 96), a.ICAO)
			if a.Name != "" {
				o = o.WithDescription(render.Truncate(a.Name, 96))
			}
			options = append(options, o)
		}
		message = router.withAirports(message, session, "Choose an airport…", options)
	}
	label := "Find airport"
	if searched {
		label = "Search again"
	}
	message = message.AddActionRow(shortcut(session.ID, "find-airport", label, "🔎").WithStyle(disgocord.ButtonStylePrimary), shortcut(session.ID, "close", "Close", ""))
	if err := responder.CreateMessage(message); err != nil {
		router.sessions.Delete(session.ID)
		return err
	}
	return nil
}
