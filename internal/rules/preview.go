package rules

import (
	"strings"

	"github.com/j4v3l/SkyFeed/internal/domain"
)

// PreviewMatch tests one normalized watch without observing it in the live
// engine. Observation thresholds, transitions and cooldowns apply only on save.
func PreviewMatch(rule domain.WatchRule, a domain.Aircraft, metadata domain.Enrichment) bool {
	value := rule.Value
	if value == "" {
		return false
	}
	switch rule.Type {
	case domain.RuleICAO:
		return a.ICAO == value
	case domain.RuleCallsign:
		return a.Callsign == value
	case domain.RuleCallsignPrefix:
		return strings.HasPrefix(a.Callsign, value)
	case domain.RuleRegistration:
		return a.Registration == value
	case domain.RuleSquawk:
		return a.Squawk == value
	case domain.RuleOperator, domain.RuleOwner, domain.RuleAircraftType:
		if metadata.ICAO != a.ICAO || metadata.Stale {
			return false
		}
		operator, owner, aircraftType := watchMetadata(metadata)
		switch rule.Type {
		case domain.RuleOperator:
			return operator == value
		case domain.RuleOwner:
			return owner == value
		default:
			return aircraftType == value
		}
	}
	return false
}

func watchMetadata(value domain.Enrichment) (operator, owner, aircraftType string) {
	if v := value.Aircraft; value.Found && v != nil {
		operator = strings.ToUpper(strings.TrimSpace(v.OperatorFlag))
		owner = strings.ToUpper(strings.TrimSpace(v.Owner))
		aircraftType = strings.ToUpper(strings.TrimSpace(firstNonEmpty(v.ICAOType, v.AircraftType)))
	}
	return
}
