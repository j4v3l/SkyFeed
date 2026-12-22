package render

import (
	"strings"
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
)

func TestReliabilityPageSeparatesUptimeFromCurrentAndClosedGaps(t *testing.T) {
	now := time.Unix(1700000000, 0)
	report := domain.FeederDelivery{First: now.Add(-10 * time.Minute), Last: now.Add(-3 * time.Minute), LastRecovery: now.Add(-5 * time.Minute), Gaps: 2, CurrentGap: time.Minute, LastGap: time.Minute, Unavailable: 2 * time.Minute}
	embed := ReliabilityPage([]DeliveryItem{
		{Name: "Station *A*", Enabled: true, Delivery: report},
		{Name: "Off", Delivery: report}, {Name: "New", Enabled: true},
	}, 0, DefaultPageSize, now)
	if len(embed.Fields) != 3 || embed.Fields[0].Name != "Station \\*A\\*" {
		t.Fatalf("fields: %+v", embed.Fields)
	}
	for _, want := range []string{"80.00%", "Gaps** 2", "Current gap", "Recovered", "1m0s"} {
		if !strings.Contains(embed.Fields[0].Value, want) {
			t.Fatalf("missing %s: %s", want, embed.Fields[0].Value)
		}
	}
	if strings.Contains(embed.Fields[1].Value, "Uptime") || strings.Contains(embed.Fields[2].Value, "Uptime") {
		t.Fatal("reported uptime for disabled or unobserved feeder")
	}
}
