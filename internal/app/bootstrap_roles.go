package app

import (
	"context"
	"errors"

	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

func roleOwnership(ctx context.Context, cfg config.Config) (storage.RoleOwnership, error) {
	d := cfg.Discord
	owner := storage.RoleOwnership{Pins: storage.RoleSet{Admin: d.AdminRoleID, Operator: d.OperatorRoleID, Moderator: d.ModeratorRoleID}, Managed: cfg.Administration.RoleMode == "skyfeed"}
	if cfg.Administration.RoleBackup != "" {
		recorded, id, err := sqlite.VerifyRoleBackup(ctx, cfg.Administration.RoleBackup, cfg.DatabasePath, d.GuildID)
		if err != nil {
			return owner, err
		}
		owner.Recorded, owner.BackupID = recorded, id
	}
	return owner, nil
}

// Existing installations retain their startup pins. A trial consumes a
// specific review exactly once. Every transition and its binding changes are
// committed together, so a failed start cannot leave half a role mapping.
func bootstrapRoleBindings(ctx context.Context, repo storage.SettingsRepository, guild uint64, owner storage.RoleOwnership) error {
	return repo.UpdateSettings(ctx, func(tx storage.SettingsTx) error {
		state, err := tx.RoleTransition(ctx, guild)
		if err != nil {
			return err
		}
		bindings, err := tx.RoleBindings(ctx, guild)
		if err != nil {
			return err
		}
		current := storage.Roles(bindings)
		target := owner.Pins
		if owner.Managed {
			if owner.Pins != (storage.RoleSet{}) {
				return errors.New("role handoff requires removal of all startup pins")
			}
			if state.Phase == "confirmed" {
				return nil
			} // persisted values, including empty tiers, win from now on
			if owner.BackupID == "" || owner.BackupID != state.Review.BackupID || state.Review.Recorded != owner.Recorded {
				return errors.New("role handoff requires a review and its verified restore point")
			}
			target = state.Review.Target
			switch state.Phase {
			case "reviewed":
				if current != state.Review.Original {
					return errors.New("role bindings changed after review")
				}
				state.Phase, state.Starts = "trial", 1
			case "trial":
				if current != target {
					return errors.New("role bindings differ from the reviewed trial")
				}
				state.Starts = 2
			default:
				return errors.New("review role ownership before enabling the trial")
			}
		} else if state.Phase != "" && (state.Phase != "reviewed" || owner.Pins != state.Review.Pins || current != state.Review.Original || owner.BackupID != state.Review.BackupID) {
			// Returning to pinned startup invalidates any previous authorization.
			// A new handoff needs a new review against the effective roles.
			state = storage.RoleTransition{}
		}
		for _, tier := range []string{"admin", "operator", "moderator"} {
			role := target.ID(tier)
			if role == current.ID(tier) || (role == 0 && !owner.Managed) {
				continue
			}
			if role == 0 {
				err = tx.DeleteRoleBinding(ctx, guild, tier)
			} else {
				err = tx.UpsertRoleBinding(ctx, storage.RoleBinding{GuildID: guild, Tier: tier, RoleID: role})
			}
			if err != nil {
				return err
			}
		}
		return tx.PutRoleTransition(ctx, guild, state)
	})
}
