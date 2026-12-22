package render

import (
	"fmt"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
)

// Only pass approved names and timing data to the private view.
type DeliveryItem struct {
	Name     string
	Enabled  bool
	Delivery domain.FeederDelivery
}

func ReliabilityPage(items []DeliveryItem, page, size int, now time.Time) discord.Embed {
	start, end, page, last := PageBounds(len(items), page, size)
	card := CardModel{
		View: "Feeder reliability", Timestamp: now,
		Status:  PageDescription("feeders", len(items), start, end, page, last),
		Purpose: "Delivery uptime starts with the first fresh frame. Gaps start after two minutes of silence.",
		Footer:  "Private • Resets on restart, disable or key rotation",
	}
	for _, item := range items[start:end] {
		group := FactGroup{Title: PlainText(item.Name)}
		d := item.Delivery
		switch {
		case !item.Enabled:
			group.Lines = []string{"⚪ Disabled"}
		case d.First.IsZero():
			group.Lines = []string{"Waiting for the first fresh frame"}
		default:
			uptime := "Measuring"
			if span := now.Sub(d.First); span > 0 {
				uptime = fmt.Sprintf("%.2f%%", 100*float64(max(0, span-d.Unavailable))/float64(span))
			}
			group.Lines = []string{
				Facts(Labeled("Uptime", uptime), fmt.Sprintf("**Gaps** %d", d.Gaps)),
				Facts("**Since** "+RelativeTime(d.First, ""), "**Last delivery** "+RelativeTime(d.Last, "")),
			}
			if d.CurrentGap > 0 {
				group.Lines = append(group.Lines, "🔴 **Current gap** "+deliveryDuration(d.CurrentGap))
			}
			if !d.LastRecovery.IsZero() {
				group.Lines = append(group.Lines, "**Recovered** "+RelativeTime(d.LastRecovery, "")+" after "+deliveryDuration(d.LastGap))
			}
		}
		card.Sections = append(card.Sections, group)
	}
	return Card(card)
}

func deliveryDuration(d time.Duration) string {
	if d < time.Second {
		return "<1s"
	}
	return d.Round(time.Second).String()
}
