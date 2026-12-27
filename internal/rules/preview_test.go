package rules

import (
	"github.com/j4v3l/SkyFeed/internal/domain"
	"testing"
	"time"
)

func TestPreviewMatchesLiveWatchKinds(t *testing.T) {
	now := time.Now()
	a := domain.Aircraft{ICAO: "ABC123", Registration: "N123SF", Callsign: "SKY01", Squawk: "1200"}
	v := domain.Enrichment{ICAO: a.ICAO, Found: true, Aircraft: &domain.AircraftMetadata{OperatorFlag: "Test", Owner: "Test Co", ICAOType: "B738"}}
	for kind, value := range map[domain.RuleType]string{
		domain.RuleCallsign: "SKY01", domain.RuleCallsignPrefix: "SKY", domain.RuleSquawk: "1200", domain.RuleICAO: "ABC123", domain.RuleRegistration: "N123SF", domain.RuleOperator: "TEST", domain.RuleOwner: "TEST CO", domain.RuleAircraftType: "B738",
	} {
		for _, candidate := range []string{value, "NO MATCH"} {
			rule := domain.WatchRule{ID: 1, Type: kind, Enabled: true, MinimumObservations: 1, Value: candidate}
			engine := NewEngine([]domain.WatchRule{rule}, nil)
			preview := PreviewMatch(rule, a, v)
			live, _ := engine.Evaluate(ruleSnapshot(now, a))
			bestEffort, _ := engine.EvaluateEnrichment(v, a, now)
			if preview != (candidate == value) || preview != (len(live)+len(bestEffort) == 1) {
				t.Fatalf("kind=%s candidate=%s preview=%v live=%v metadata=%v", kind, candidate, preview, live, bestEffort)
			}
		}
	}
}

func TestMetadataWatchesHonorEveryReportingFeeder(t *testing.T) {
	v := domain.Enrichment{ICAO: "ABC123", Found: true, Aircraft: &domain.AircraftMetadata{Owner: "Test Co"}}
	var rules []domain.WatchRule
	for i, id := range []domain.FeederID{"all", "east", "west", "other"} {
		rules = append(rules, domain.WatchRule{ID: int64(i + 1), Type: domain.RuleOwner, Enabled: true, Value: "TEST CO", FeederScope: id})
	}
	for _, seen := range [][]domain.FeederID{{"east"}, {"east", "west"}} {
		e := NewEngine(rules, nil)
		a := domain.Aircraft{ICAO: v.ICAO, SeenBy: seen}
		v.Stale = true
		if alerts, updates := e.EvaluateEnrichment(v, a, time.Now()); len(alerts) != 0 || len(updates) != 0 || PreviewMatch(rules[0], a, v) {
			t.Fatal("accepted stale data")
		}
		v.Stale = false
		alerts, _ := e.EvaluateEnrichment(v, a, time.Now())
		if len(alerts) != len(seen)+1 {
			t.Fatalf("observed by %v: %+v", seen, alerts)
		}
		for _, alert := range alerts {
			if alert.FeederID == "other" {
				t.Fatal("unrelated scope matched")
			}
		}
	}
}
