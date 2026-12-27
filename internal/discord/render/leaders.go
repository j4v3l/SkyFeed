package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/report"
)

func FlightLeaders(snapshot *domain.Snapshot, leaders report.LiveLeaders, units domain.UnitSystem, now time.Time) discord.Embed {
	if snapshot == nil {
		return BoundEmbed(base("Live flight leaders", Muted, now).WithDescription("⚪ **WAITING**\nNo aircraft snapshot is available yet."))
	}
	status := snapshot.Health.Aircraft.Status
	if (status == domain.HealthHealthy || status == domain.HealthDegraded) && !snapshot.FetchedAt.IsZero() && now.Sub(snapshot.FetchedAt) > domain.LiveObservationMaxAge {
		status = domain.HealthStale
	}
	color := Radar
	if status == domain.HealthOffline {
		color = EmergencyColor
	} else if status == domain.HealthStale || status == domain.HealthDegraded {
		color = Caution
	} else if status == domain.HealthUnknown || status == domain.HealthDisabled {
		color = Muted
	}
	description := fmt.Sprintf("%s **%s**  ·  %d airborne aircraft", badge(status), strings.ToUpper(string(status)), leaders.Eligible)
	if leaders.Eligible == 0 {
		description += "\nNo aircraft currently meet the 15-second freshness window."
	} else {
		description += "\nBased on signals received in the last 15 seconds."
	}
	embed := base("Live flight leaders", color, snapshot.PublishedAt).WithDescription(description)
	type record struct {
		leader report.AircraftLeader
		titles []string
	}
	records := []record{}
	for _, metric := range []struct {
		title  string
		leader report.AircraftLeader
	}{
		{"Fastest", leaders.Fastest}, {"Highest", leaders.Highest}, {"Slowest", leaders.Slowest}, {"Lowest", leaders.Lowest},
	} {
		if !metric.leader.Found {
			continue
		}
		index := -1
		for i, r := range records {
			if r.leader.Aircraft.ICAO == metric.leader.Aircraft.ICAO {
				index = i
				break
			}
		}
		if index == -1 {
			index = len(records)
			records = append(records, record{leader: metric.leader})
		}
		records[index].titles = append(records[index].titles, metric.title)
	}
	for _, r := range records {
		name := strings.Join(r.titles, "  ·  ")
		if leaders.Eligible == 1 {
			name = "In the air"
		}
		embed.Fields = append(embed.Fields, leaderSection(name, r.leader, units))
	}
	embed.Footer = &discord.EmbedFooter{Text: flightLeaderFooter(snapshot, leaders)}
	return BoundEmbed(embed)
}

func flightLeaderFooter(snapshot *domain.Snapshot, leaders report.LiveLeaders) string {
	providers := make([]string, 0, 4)
	maximumAge := time.Duration(0)
	for _, leader := range []report.AircraftLeader{leaders.Fastest, leaders.Slowest, leaders.Highest, leaders.Lowest} {
		if !leader.Found {
			continue
		}
		if leader.Aircraft.Provider.Known() {
			providers = append(providers, string(leader.Aircraft.Provider))
		}
		if leader.Age > maximumAge {
			maximumAge = leader.Age
		}
	}
	providers = uniqueStrings(providers)
	providerText := "live provider unknown"
	if len(providers) > 0 {
		providerText = "live " + strings.Join(providers, ", ")
	} else if snapshot != nil && snapshot.ActiveProvider.Known() {
		providerText = "live " + string(snapshot.ActiveProvider)
	}
	parts := []string{providerText}
	if snapshot != nil && snapshot.FeederID == domain.FeederAll {
		parts = append(parts, "community aggregate")
	}
	if leaders.Eligible > 0 {
		parts = append(parts, "observations up to "+conciseDuration(maximumAge)+" old")
	}
	return strings.Join(parts, " • ")
}

func leaderSection(title string, leader report.AircraftLeader, units domain.UnitSystem) discord.EmbedField {
	a := leader.Aircraft
	id := firstNonEmpty(a.Callsign, a.Registration, a.ICAO)
	text := "**" + PlainText(id) + "**"
	if id != a.ICAO {
		text += "  ·  " + InlineCode(a.ICAO)
	}
	if len(a.SeenBy) > 1 {
		text += fmt.Sprintf("  ·  %d feeders", len(a.SeenBy))
	}
	return section(title, text+"\n"+flightFacts(a, units))
}
