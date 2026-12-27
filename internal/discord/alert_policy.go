package discord

import (
	"context"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

type alertPolicy struct {
	purpose, category       string
	destination             uint64
	cooldown                time.Duration
	units                   domain.UnitSystem
	paused, muted, disabled bool
}

func (policy alertPolicy) suppressed() bool {
	return policy.paused || policy.muted || policy.disabled
}

// Resolve settings once for both delivery and private watch previews. Routine
// squawk mutes do not apply to the independent emergency alert stream.
func resolveAlertPolicy(ctx context.Context, repo storage.Repository, alert domain.Alert) (alertPolicy, error) {
	var policy alertPolicy
	err := repo.ViewSettings(ctx, func(r storage.SettingsReader) error {
		var err error
		policy, err = alertPolicyAt(ctx, r, alert)
		return err
	})
	return policy, err
}

// Read pause, mutes, bindings and overrides at the same server revision.
func alertPolicyAt(ctx context.Context, repo storage.SettingsReader, alert domain.Alert) (alertPolicy, error) {
	var policy alertPolicy
	settings, err := repo.GuildSettings(ctx, alert.GuildID)
	if err != nil {
		return policy, err
	}
	policy.units = domain.NormalizeUnitSystem(settings.Units)
	if alert.Priority != domain.AlertEmergency {
		policy.paused = settings.AlertsPaused
		if alert.Type == domain.RuleSquawk {
			_, policy.muted = mutedSquawkSet(settings.MutedSquawks)[alert.Squawk]
		}
	}
	bindings, err := repo.ChannelBindings(ctx, alert.GuildID)
	if err != nil {
		return policy, err
	}
	policy.purpose, policy.category = alertDestination(alert)
	policy.destination, policy.purpose = boundAlertDestination(bindings, policy.purpose)
	configs, err := repo.AlertConfigs(ctx, alert.GuildID)
	if err != nil {
		return policy, err
	}
	for _, cfg := range configs {
		if cfg.Category != policy.category {
			continue
		}
		policy.disabled = !cfg.Enabled
		if cfg.Destination != 0 {
			policy.destination = cfg.Destination
		}
		if alert.Priority != domain.AlertEmergency {
			policy.cooldown = cfg.Cooldown
		}
		break
	}
	return policy, nil
}
