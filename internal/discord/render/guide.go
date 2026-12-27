package render

import (
	"time"

	"github.com/disgoorg/disgo/discord"
)

type GuideTopic struct {
	ID, Label, Icon, Summary string
}

func GuideTopics(manager bool) []GuideTopic {
	topics := []GuideTopic{
		{"home", "Start here", "🧭", "Quick ways to explore the sky"},
		{"flights", "Find a flight", "✈️", "Callsigns, routes and aircraft details"},
		{"airports", "Airports & radar", "📍", "Local airport, traffic, weather and map controls"},
		{"watches", "Flight alerts", "🔔", "Preview a match and manage your watches"},
		{"personal", "My dashboard", "🎛️", "Saved filters, units and quiet hours"},
		{"coverage", "Coverage & data", "📡", "Receiver health, rankings and privacy"},
	}
	if manager {
		topics = append(topics, GuideTopic{"admin", "Administration", "🛠️", "Settings, reports and access controls"})
	}
	return topics
}

func Help(now time.Time, manager bool) discord.Embed {
	return Guide("", now, manager)
}

func Guide(id string, now time.Time, manager bool) discord.Embed {
	var embed discord.Embed
	switch {
	case id == "flights":
		embed = base("Find a flight", Scope, now).WithDescription("Choose **Flights** and pick a callsign to see its speed, altitude, heading and last signal.")
		embed.Fields = []discord.EmbedField{
			section("Know the flight?", "Use `/aircraft` with a callsign, registration or six-digit ICAO address. You can also use **Apps → Lookup aircraft** on a message."),
			section("Where is it going?", "Open **Route & weather** or use `/route`. Routes are estimates and may be missing for private flights."),
			section("Narrow the list", "Use `/airline` for an operator, `/squawk` for a transponder code or `/emergency` for flagged signals."),
		}
	case id == "airports":
		embed = base("Airports & radar", Radar, now).WithDescription("Leave the airport blank to use the feeder’s public airport. Choose **Find airport** to search privately by city, name or code such as `LHR` or `EGLL`.")
		embed.Fields = []discord.EmbedField{
			section("Map the traffic", "Open `/radar` for a private, north-up snapshot. Zoom for a closer look or refresh for new positions."),
			section("Distance from the airport", "Use `/traffic` to sort by distance from the airport. `/nearby` uses the feeder’s range instead."),
			section("Check conditions", "Open `/airport` for a weather summary. **Weather report** includes the original METAR and TAF. Local arrivals and departures are inferred from ADS-B."),
		}
	case id == "watches":
		embed = base("Flight alerts", Caution, now).WithDescription("Follow a flight by opening its card and choosing **Watch aircraft**.")
		embed.Fields = []discord.EmbedField{
			section("Try a rule first", "Run `/watch preview` to see what matches right now. You can review the results before you save."),
			section("Manage your watches", "Review `/watch list`, pause with `/watch disable` or resume with `/watch enable`. Use `/watch remove` to delete a rule."),
			section("Take a break", "Use `/preferences quiet-hours` to pause your personal alerts at the same time each day."),
		}
	case id == "personal":
		embed = base("My dashboard", Scope, now).WithDescription("Use **My view** for a private flight list. Your choices apply only to your account.")
		embed.Fields = []discord.EmbedField{
			section("Build a view", "Use `/dashboard save` to remember a feeder, range, altitude limits, squawk, ordering and page size."),
			section("Make it yours", "Choose imperial, metric or aviation units with `/preferences units`. Use `/preferences quiet-hours` to set your time zone and notification window."),
			section("Start over", "Use `/dashboard reset` to restore the default filters. Your watches and units stay the same."),
		}
	case id == "coverage":
		embed = base("Coverage & data", Radar, now).WithDescription("Coverage depends on the receiver, terrain and which aircraft transmit a position.")
		embed.Fields = []discord.EmbedField{
			section("Check the signal", "Open `/status` for service health or `/feeder` for range and signal statistics. Use `/feeders list` to see the available stations."),
			section("Compare flights", "Use `/top live` for current leaders or `/top traffic` for recorded route rankings."),
			section("What gets shared?", "Open `/privacy` for data sources and disclosure settings. A missing flight may be outside coverage or have a stale signal."),
		}
	case id == "admin" && manager:
		embed = base("Administration", Caution, now).WithDescription("Available actions depend on your server roles and Discord permissions.")
		embed.Fields = []discord.EmbedField{
			section("Server setup", "Use `/settings` to bind destinations and set defaults. Check `/audit` and `/feeders reliability` before troubleshooting a gap."),
			section("Reports & alerts", "Use `/reports compare` for changes over time, `/reports` for schedules and `/alerts` for delivery settings."),
			section("Moderation", "Authorized moderators can use `/moderation` to review cases. Deleting a message requires SkyFeed admin access and Manage Messages."),
		}
	default:
		embed = base("Explore the sky", Radar, now).WithDescription("Open a private view below or pick a topic for more help.")
		embed.Fields = []discord.EmbedField{
			section("✈️  Follow a flight", "**Flights** shows nearby aircraft. Pick one to see its details, route and watch options."),
			section("📍  Around the airport", "**Radar** plots recent flights. **Airport** shows local conditions. **Find airport** searches by city or code."),
			section("🎛️  Make it yours", "**My view** opens your saved dashboard. Set filters with `/dashboard save`."),
		}
		if manager {
			embed.Fields = append(embed.Fields, section("🛠️  Administration", "Choose **Administration** for server settings, reports and health checks."))
		}
	}
	embed.Footer = &discord.EmbedFooter{Text: "SkyFeed guide  ·  Only visible to you"}
	return BoundEmbed(embed)
}

func AirportSearch(searched bool, count int, more bool, now time.Time) discord.Embed {
	card := base("Find an airport", Scope, now)
	switch {
	case !searched:
		card.Description = "No local airport is available yet. Find a public airport by city, name or code to explore weather, radar and traffic."
	case count == 0:
		card.Description = "No matches in the scheduled airport directory. Try a nearby city or a code such as `LHR` or `EGLL`."
	case more:
		card.Description = "Showing the first six matches. Choose one or try a more specific name."
	default:
		card.Description = "Choose an airport to see its weather, radar and traffic."
	}
	card.Footer = &discord.EmbedFooter{Text: "OurAirports  ·  Your selection leaves the live board unchanged"}
	return BoundEmbed(card)
}
