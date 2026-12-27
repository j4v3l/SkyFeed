package discord

import (
	"context"
	"slices"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
)

// A button on a persistent board opens a separate private response. It never
// edits the shared message and doesn't allocate per-refresh user sessions.
type privateResponder struct{ InteractionResponder }

func (p privateResponder) CreateMessage(message disgocord.MessageCreate) error {
	return p.InteractionResponder.CreateMessage(message.WithEphemeral(true))
}

func opensPrivateView(action string) bool {
	switch action {
	case "open-radar", "open-guide", "open-flights", "open-airport", "open-dashboard", "open-traffic", "pick-flight":
		return true
	}
	return false
}

func shortcut(id, action, label, icon string) disgocord.ButtonComponent {
	key, _ := CustomID(id, action)
	button := disgocord.NewSecondaryButton(label, key)
	if icon != "" {
		button = button.WithEmoji(disgocord.NewComponentEmoji(icon))
	}
	return button
}

func boardControls(message disgocord.MessageCreate, purpose string) disgocord.MessageCreate {
	return message.AddActionRow(
		shortcut(purpose, "open-radar", "Radar", "📡").WithStyle(disgocord.ButtonStylePrimary),
		shortcut(purpose, "open-flights", "Flights", ""),
		shortcut(purpose, "open-airport", "Airport", ""),
		shortcut(purpose, "open-guide", "Help", ""),
	)
}

func (router *Router) handleBoard(request ComponentRequest, responder InteractionResponder, purpose, action string) error {
	invalid := func() error {
		return responder.CreateMessage(errorMessage("This post is no longer active. Open the latest board or use `/help`."))
	}
	if router.repository == nil || request.MessageID == 0 || request.UserID == 0 || request.ChannelID == 0 {
		return invalid()
	}
	switch action {
	case "open-radar", "open-flights", "open-airport", "open-guide":
	default:
		return invalid()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	binding, found, err := router.repository.MessageBinding(ctx, request.GuildID, purpose)
	if err != nil || !found || binding.ChannelID != request.ChannelID || binding.MessageID != request.MessageID {
		return invalid()
	}
	dest := "live"
	if purpose == "flight-leaders" {
		dest = "reports"
	}
	channels, err := router.repository.ChannelBindings(ctx, request.GuildID)
	if err == nil {
		for _, channel := range channels {
			if channel.Purpose == dest && channel.ChannelID == request.ChannelID {
				return router.openView(request, responder, Session{FeederID: domain.FeederAll}, action)
			}
		}
	}
	return invalid()
}

func (router *Router) openView(request ComponentRequest, responder InteractionResponder, session Session, action string) error {
	args := CommandRequest{GuildID: request.GuildID, ChannelID: request.ChannelID, UserID: request.UserID,
		Administrator: request.Administrator, Permissions: request.Permissions, RoleIDs: request.RoleIDs,
		ManageGuild: request.Administrator || request.Permissions.Has(disgocord.PermissionManageGuild),
		Strings:     map[string]string{"feeder": string(session.FeederID)}}
	if session.Center.ICAO != "" {
		args.Strings["airport"] = session.Center.ICAO
		args.Strings["code"] = session.Center.ICAO
	}
	if session.View == "radar" || session.View == "traffic" {
		args.Floats = map[string]float64{"radius-nm": session.RadiusNM}
		args.Strings["filter"] = session.TrafficFilter
	}
	switch action {
	case "open-radar":
		args.Name = "radar"
	case "open-traffic":
		args.Name = "traffic"
	case "open-airport":
		args.Name = "airport"
	case "open-flights":
		args.Name = "nearby"
	case "open-dashboard":
		args.Name = "dashboard"
		args.Subcommand = "show"
	case "open-guide":
		args.Name = "help"
	default:
		return responder.CreateMessage(errorMessage("Choose an available shortcut."))
	}
	return router.HandleCommand(args, privateResponder{responder})
}

func (router *Router) handleGuide(request CommandRequest, responder InteractionResponder) error {
	session, err := router.sessions.Create(request.UserID, request.GuildID, request.ChannelID, "guide", "", "", "")
	if err != nil {
		return responder.CreateMessage(errorMessage("Close an older SkyFeed view and try again."))
	}
	session.FeederID = requestFeederID(request)
	session.Action = "home"
	if err = router.sessions.Update(session); err != nil {
		return err
	}
	manager := request.ManageGuild || request.Administrator || request.Permissions.Has(disgocord.PermissionManageGuild)
	if err = responder.CreateMessage(router.guideMessage(session, manager)); err != nil {
		router.sessions.Delete(session.ID)
	}
	return err
}

func (router *Router) guideMessage(session Session, manager bool) disgocord.MessageCreate {
	options := []disgocord.StringSelectMenuOption{}
	for _, topic := range render.GuideTopics(manager) {
		options = append(options, disgocord.NewStringSelectMenuOption(topic.Label, topic.ID).
			WithDescription(topic.Summary).WithEmoji(disgocord.NewComponentEmoji(topic.Icon)).WithDefault(session.Action == topic.ID))
	}
	id, _ := CustomID(session.ID, "guide-topic")
	message := render.SafeMessage(render.Guide(session.Action, router.now(), manager), true).
		AddActionRow(disgocord.NewStringSelectMenu(id, "Explore a topic", options...)).
		AddActionRow(
			shortcut(session.ID, "open-radar", "Radar", "📡").WithStyle(disgocord.ButtonStylePrimary),
			shortcut(session.ID, "open-flights", "Flights", "✈️"),
			shortcut(session.ID, "open-airport", "Airport", "📍"),
		).AddActionRow(
		shortcut(session.ID, "open-dashboard", "My view", ""),
		shortcut(session.ID, "find-airport", "Find airport", ""),
		shortcut(session.ID, "close", "Close", ""),
	)
	if session.Action == "personal" && router.repository != nil {
		items := []disgocord.StringSelectMenuOption{}
		current := router.effectiveUnits(session.GuildID, session.UserID)
		for _, choice := range unitChoices() {
			item := disgocord.NewStringSelectMenuOption(choice.Name, choice.Value)
			if choice.Value == string(current) {
				item = item.WithDescription("Current units")
			}
			items = append(items, item)
		}
		key, _ := CustomID(session.ID, "set-units")
		message = message.AddActionRow(disgocord.NewStringSelectMenu(key, "Save my preferred units…", items...))
	}
	return message
}

func (router *Router) selectGuide(request ComponentRequest, responder InteractionResponder, session Session) error {
	manager := request.Administrator || request.Permissions.Has(disgocord.PermissionManageGuild)
	for _, topic := range render.GuideTopics(manager) {
		if session.View == "guide" && len(request.Values) == 1 && request.Values[0] == topic.ID {
			session.Action = topic.ID
			if err := router.sessions.Update(session); err != nil {
				return responder.CreateMessage(errorMessage("Open `/help` again for a fresh guide."))
			}
			return responder.UpdateMessage(messageUpdate(router.guideMessage(session, manager)))
		}
	}
	return responder.CreateMessage(errorMessage("Choose an available topic in the guide."))
}

func (router *Router) withFlightChoices(message disgocord.MessageCreate, session Session, aircraft []domain.Aircraft) (disgocord.MessageCreate, error) {
	start, end, page, _ := render.PageBounds(len(aircraft), session.Page, session.PageSize)
	session.Page = page
	session.FlightChoices = [25]string{}
	choices := make([]disgocord.StringSelectMenuOption, 0, min(25, end-start))
	for _, a := range aircraft[start:end] {
		if a.ICAO == "" || len(choices) == len(session.FlightChoices) || slices.Contains(session.FlightChoices[:len(choices)], a.ICAO) {
			continue
		}
		name, facts := render.FlightChoice(a, session.Units)
		option := disgocord.NewStringSelectMenuOption(name, a.ICAO).WithDescription(facts)
		if domain.EmergencyActive(a) {
			option = option.WithEmoji(disgocord.NewComponentEmoji("🚨"))
		}
		session.FlightChoices[len(choices)] = a.ICAO
		choices = append(choices, option)
	}
	if err := router.sessions.Update(session); err != nil {
		return disgocord.MessageCreate{}, err
	}
	if len(choices) > 0 {
		id, _ := CustomID(session.ID, "pick-flight")
		message = message.AddActionRow(disgocord.NewStringSelectMenu(id, "Open a flight privately…", choices...))
	}
	return message, nil
}

func (router *Router) pickFlight(request ComponentRequest, responder InteractionResponder, session Session) error {
	if len(request.Values) != 1 || request.Values[0] == "" || !slices.Contains(session.FlightChoices[:], request.Values[0]) {
		return responder.CreateMessage(errorMessage("Choose a flight from the current page."))
	}
	snapshot := router.snapshotForSession(session)
	a, ok := snapshot.LookupICAO(request.Values[0])
	if !ok || a.ICAO != request.Values[0] {
		return responder.CreateMessage(errorMessage("That flight has left coverage. Refresh the list to see current flights."))
	}
	args := CommandRequest{UserID: request.UserID, GuildID: request.GuildID, ChannelID: request.ChannelID,
		Strings: map[string]string{"query": a.ICAO, "feeder": string(session.FeederID)}}
	return router.handleAircraft(args, privateResponder{responder}, snapshot)
}

func sessionShortcut(view, action string) bool {
	switch view {
	case "guide":
		return action == "open-airport" || action == "open-radar" || action == "open-flights" || action == "open-dashboard"
	case "airport":
		return action == "open-radar" || action == "open-traffic"
	case "traffic":
		return action == "pick-flight" || action == "open-radar" || action == "open-airport"
	case "nearby", viewDashboard:
		return action == "pick-flight" || action == "open-radar" || action == "open-airport"
	case "radar":
		return action == "pick-flight" || action == "open-traffic" || action == "open-airport"
	case "emergency", "squawk":
		return action == "pick-flight"
	}
	return false
}
