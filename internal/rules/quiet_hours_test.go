package rules

import (
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
)

func TestQuietHoursNeverSuppressOtherWatchesOrEmergencies(t *testing.T) {
	now := time.Date(2026, 8, 12, 6, 59, 0, 0, time.UTC)
	quiet, err := domain.NewQuietHours(22*60, 7*60, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	personal := domain.WatchRule{ID: 1, UserID: 7, Type: domain.RuleICAO, Value: "ABC123", MinimumObservations: 1, Enabled: true, QuietHours: quiet, Cooldown: time.Hour}
	server := personal
	server.ID, server.ServerScope = 2, true
	other := personal
	other.ID, other.UserID, other.QuietHours = 3, 8, domain.QuietHours{}
	rules := []domain.WatchRule{personal, server, other}
	e := NewEngine(rules, nil)
	a := domain.Aircraft{ICAO: personal.Value, Squawk: "7700"}
	alerts, updates := e.Evaluate(ruleSnapshot(now, a))
	ids := map[int64]bool{}
	emergency := false
	for _, alert := range alerts {
		ids[alert.RuleID] = true
		if alert.Priority == domain.AlertEmergency && alert.Type == domain.RuleEmergency {
			emergency = true
		}
	}
	if len(alerts) != 3 || !ids[server.ID] || !ids[other.ID] || !emergency {
		t.Fatalf("unexpected deliveries: %+v", alerts)
	}
	var suppressed bool
	for _, state := range updates {
		if state.RuleID == personal.ID {
			suppressed = state.Active && state.LastFiredAt.IsZero()
		}
	}
	if !suppressed {
		t.Fatalf("suppression started cooldown: %+v", updates)
	}
	e = NewEngine(rules, updates)
	if alerts, _ := e.Evaluate(ruleSnapshot(now.Add(time.Minute), a)); len(alerts) != 0 {
		t.Fatalf("replayed quiet match: %v", alerts)
	}
	e.Evaluate(&domain.Snapshot{PublishedAt: now.Add(2 * time.Minute)})
	a.Squawk = "1200"
	alerts, _ = e.Evaluate(ruleSnapshot(now.Add(3*time.Minute), a))
	if len(alerts) != 1 || alerts[0].RuleID != personal.ID {
		t.Fatalf("next personal alert: %+v", alerts)
	}
}

func TestQuietHoursApplyToMetadataWatches(t *testing.T) {
	now := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	quiet, _ := domain.NewQuietHours(11*60, 14*60, "UTC")
	e := NewEngine([]domain.WatchRule{{ID: 1, UserID: 3, Type: domain.RuleAircraftType, Value: "B738", Enabled: true, QuietHours: quiet}}, nil)
	v := domain.Enrichment{ICAO: "ABC123", Found: true, Aircraft: &domain.AircraftMetadata{ICAOType: "B738"}}
	alerts, _ := e.EvaluateEnrichment(v, domain.Aircraft{ICAO: v.ICAO}, now)
	if len(alerts) != 0 {
		t.Fatal("quiet metadata alert escaped")
	}
}
