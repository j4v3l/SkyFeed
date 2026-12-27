package discord

import (
	"context"
	"fmt"
	"slices"
	"strings"

	d "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

func parseRoleSet(admin, operator, moderator string) (storage.RoleSet, error) {
	var roles storage.RoleSet
	var err error
	if roles.Admin, err = parseID(admin, true); err != nil {
		return roles, err
	}
	if roles.Operator, err = parseID(operator, true); err != nil {
		return roles, err
	}
	roles.Moderator, err = parseID(moderator, true)
	return roles, err
}

func (v settingsView) rolePlan(ctx context.Context, c ControlChange) (settingPlan, error) {
	var p settingPlan
	a := v.access
	if !v.canManageRoles() || a.OwnerID == 0 {
		return p, errForbidden
	}
	p.review.Discord = true
	current := storage.Roles(v.roles)
	state := v.state
	switch c.Kind {
	case "role":
		if !slices.Contains(roleTiers, c.Tier) {
			return p, errBadRequest
		}
		if v.owner.Locked(c.Tier, state) {
			return p, errLocked
		}
		role, err := parseID(c.RoleID, true)
		old := current.ID(c.Tier)
		if err != nil || role != 0 && !a.bindable(role) || role == 0 && old == 0 {
			return p, errBadRequest
		}
		if c.Tier == "admin" && old != role && !a.recovery() && (role == 0 || !containsID(a.actorRoles(), role)) {
			return p, errForbidden
		}
		p.review.Title = "Change " + c.Tier + " access"
		p.diff("Bound role", a.roleLabel(old), a.roleLabel(role))
		if role != 0 {
			p.note("New tier allows " + roleCommands(c.Tier) + ".")
			native := memberPermissions(snowflake.ID(a.GuildID), a.Roles, []snowflake.ID{snowflake.ID(role)})
			if !native.Has(d.PermissionManageGuild) {
				p.note("This role alone lacks Manage Server.")
			}
			if c.Tier == "admin" && !native.Has(d.PermissionManageRoles) {
				p.note("This role alone lacks Manage Roles for access changes.")
			}
		}
		p.note("Existing Discord permissions and role order still apply. The server owner and Discord Administrators retain recovery access.")
		p.write = func(tx storage.SettingsTx) (int64, error) {
			if role == 0 {
				return 0, tx.DeleteRoleBinding(ctx, a.GuildID, c.Tier)
			}
			return 0, tx.UpsertRoleBinding(ctx, storage.RoleBinding{GuildID: a.GuildID, Tier: c.Tier, RoleID: role})
		}
		return p, nil
	case "migration":
		if !v.canMigrate() {
			return p, errLocked
		}
		recorded, err := parseRoleSet(c.RecordedAdmin, c.RecordedOperator, c.RecordedModerator)
		if err != nil || recorded != v.owner.Recorded {
			return p, errConflict
		}
		target, err := parseRoleSet(c.Admin, c.Operator, c.Moderator)
		if err != nil {
			return p, err
		}
		if !a.recovery() && (target.Admin == 0 || !containsID(a.actorRoles(), target.Admin)) {
			return p, errForbidden
		}
		p.review.Title = "Let SkyFeed manage roles"
		for _, tier := range roleTiers {
			id := target.ID(tier)
			if id != 0 && !a.bindable(id) {
				return p, errBadRequest
			}
			from := fmt.Sprintf("Recorded %s · Nix %s · effective %s", a.roleLabel(recorded.ID(tier)), a.roleLabel(v.owner.Pins.ID(tier)), a.roleLabel(current.ID(tier)))
			p.diff(strings.ToUpper(tier), from, a.roleLabel(id))
		}
		p.note("This stages a review only. Remove all three startup IDs together in the Nix candidate. Compare the trial after two starts, then confirm as the server owner or a Discord Administrator.")
		p.note("A rollback to pinned IDs can reapply them. Keep the verified restore point. A host rollback cannot undo SQLite edits.")
		state = storage.RoleTransition{Phase: "reviewed", Review: storage.RoleReview{Original: current, Target: target, Pins: v.owner.Pins, Recorded: recorded, BackupID: v.owner.BackupID, Actor: a.actor()}}
	case "cancelMigration":
		if state.Phase != "reviewed" || v.owner.Managed {
			return p, errLocked
		}
		p.review.Title = "Cancel the pending role handoff"
		p.diff("Startup", "Reviewed", "Keep configured pins")
		state = storage.RoleTransition{}
	case "confirmMigration":
		if !v.canConfirm() {
			return p, errLocked
		}
		p.review.Title = "Confirm SkyFeed role ownership"
		for _, tier := range roleTiers {
			id := current.ID(tier)
			if id != 0 {
				role, ok := a.role(id)
				if !ok || role.Managed {
					return p, errBadRequest
				}
			}
			p.diff(strings.ToUpper(tier), a.roleLabel(id)+" · trial", a.roleLabel(id)+" · editable")
		}
		p.note("Recovery access verified after two starts. Rolling back to pinned startup can reapply the old IDs.")
		state.Phase = "confirmed"
	default:
		return p, errBadRequest
	}
	p.write = func(tx storage.SettingsTx) (int64, error) { return 0, tx.PutRoleTransition(ctx, a.GuildID, state) }
	return p, nil
}
