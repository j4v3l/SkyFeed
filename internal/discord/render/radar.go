package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
)

const RadarLimit = 150

func RadarCard(snapshot *domain.Snapshot, airport domain.Airport, radius float64, aircraft []domain.Aircraft, available bool, units domain.UnitSystem, now time.Time) discord.Embed {
	card := base("Radar  ·  "+PlainText(airport.ICAO), Radar, now)
	caption := PlainText(firstNonEmpty(airport.Municipality, airport.Name, airport.ICAO)) + "  ·  " + distance(radius, units) + " radius"
	switch {
	case !available:
		card.Color = Muted
		card.Description = caption + "\nWaiting for fresh positions. Try **Refresh** in a moment."
	case len(aircraft) == 0:
		card.Description = caption + "\nNo recent positions in range. Zoom out or try another airport."
	default:
		count := fmt.Sprintf("**%d aircraft**", len(aircraft))
		if len(aircraft) > RadarLimit {
			count = fmt.Sprintf("**Closest %d of %d aircraft**", RadarLimit, len(aircraft))
		}
		card.Description = caption + "\n" + count + "  ·  North up  ·  " + RelativeTime(snapshot.FetchedAt, "recently")
		nearest := aircraft[0]
		card.Fields = append(card.Fields, section("Closest to the airport", strings.Join(nonEmpty(InlineCode(firstNonEmpty(nearest.Callsign, nearest.Registration, nearest.ICAO)), positionWithUnits(nearest, units), flightFacts(nearest, units)), "  ·  ")))
		if len(aircraft) > 25 {
			card.Description += "\nPick from the nearest 25 or browse **Traffic list**."
		}
	}
	sources := uniqueStrings([]string{liveSource(snapshot), airport.Attribution, "For spotting only"})
	card.Footer = &discord.EmbedFooter{Text: strings.Join(sources, "  ·  ")}
	return BoundEmbed(card)
}
