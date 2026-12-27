package discord

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	d "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

func (router *Router) authorizedTier(ctx context.Context, guildID uint64, roleIDs []uint64, administrator bool, required string) bool {
	if administrator && required == "admin" {
		return true
	}
	bindings, err := router.repository.RoleBindings(ctx, guildID)
	if err != nil {
		return false
	}
	return tierAllowed(bindings, roleIDs, administrator, required)
}

func tierAllowed(bindings []storage.RoleBinding, roleIDs []uint64, administrator bool, required string) bool {
	if administrator && required == "admin" {
		return true
	}
	requiredRank := tierRank(required)
	if requiredRank == 0 {
		return false
	}
	for _, binding := range bindings {
		if tierRank(binding.Tier) < requiredRank || !containsID(roleIDs, binding.RoleID) {
			continue
		}
		return true
	}
	return false
}

func tierRank(tier string) int {
	switch tier {
	case "operator":
		return 1
	case "moderator":
		return 2
	case "admin":
		return 3
	default:
		return 0
	}
}

func containsID(values []uint64, wanted uint64) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func hasNativeModerationPermission(permissions d.Permissions, administrator bool, action string) bool {
	if administrator || permissions.Has(d.PermissionAdministrator) {
		return true
	}
	switch action {
	case "kick":
		return permissions.Has(d.PermissionKickMembers)
	case "ban", "unban":
		return permissions.Has(d.PermissionBanMembers)
	case "delete-message":
		return permissions.Has(d.PermissionManageMessages)
	case "case", "history":
		return permissions.Has(d.PermissionModerateMembers) || permissions.Has(d.PermissionKickMembers) || permissions.Has(d.PermissionBanMembers)
	default:
		return permissions.Has(d.PermissionModerateMembers)
	}
}

// ControlDiscord is a narrow adapter for fresh Discord authorization. The
// integration never needs a member list, message content or role write access.
type ControlDiscord interface {
	Inspect(context.Context, uint64, uint64, bool) (GuildAccess, error)
	SendControlTest(context.Context, uint64, string, string) error
}

type GuildAccess struct {
	GuildID, OwnerID uint64
	Name             string
	Member, Bot      d.Member
	Roles            []d.Role
	Channels         []d.GuildChannel
}

func (s *GatewayService) Inspect(ctx context.Context, guildID, userID uint64, full bool) (GuildAccess, error) {
	c := s.client.Load()
	if c == nil || s.config.GuildID != guildID || userID == 0 {
		return GuildAccess{}, errUnavailable
	}
	gid := snowflake.ID(guildID)
	g, err := c.Rest.GetGuild(gid, false, rest.WithCtx(ctx))
	if err != nil || g == nil || g.ID != gid || g.OwnerID == 0 {
		return GuildAccess{}, errUnavailable
	}
	m, err := c.Rest.GetMember(gid, snowflake.ID(userID), rest.WithCtx(ctx))
	if err != nil || m == nil || uint64(m.User.ID) != userID {
		return GuildAccess{}, errForbidden
	}
	a := GuildAccess{GuildID: guildID, OwnerID: uint64(g.OwnerID), Name: g.Name, Member: *m, Roles: g.Roles}
	if full {
		botID := botUserID(c)
		b, err := c.Rest.GetMember(gid, botID, rest.WithCtx(ctx))
		if err != nil || b == nil || b.User.ID != botID || botID == 0 {
			return GuildAccess{}, errUnavailable
		}
		a.Bot = *b
		a.Channels, err = c.Rest.GetGuildChannels(gid, rest.WithCtx(ctx))
		if err != nil {
			return GuildAccess{}, errUnavailable
		}
	}
	return a, nil
}

func (s *GatewayService) SendControlTest(ctx context.Context, channel uint64, purpose, id string) error {
	client := s.client.Load()
	if client == nil || channel == 0 || !slices.Contains(testPurposes, purpose) {
		return errUnavailable
	}
	msg := render.SafeMessage(render.DestinationTest(purpose), false).WithNonce(boundedNonce("review-" + id)).WithEnforceNonce(true)
	if _, err := client.Rest.CreateMessage(snowflake.ID(channel), msg, rest.WithCtx(ctx)); err != nil {
		return errUnavailable
	}
	return nil
}

func (a GuildAccess) actor() uint64 { return uint64(a.Member.User.ID) }

func (a GuildAccess) permissions() d.Permissions {
	if a.OwnerID != 0 && a.actor() == a.OwnerID {
		return d.PermissionsAll
	}
	return memberPermissions(snowflake.ID(a.GuildID), a.Roles, a.Member.RoleIDs)
}

func (a GuildAccess) recovery() bool { return a.permissions().Has(d.PermissionAdministrator) }

func (a GuildAccess) actorRoles() []uint64 {
	ids := make([]uint64, 0, len(a.Member.RoleIDs))
	for _, id := range a.Member.RoleIDs {
		if _, ok := a.role(uint64(id)); ok {
			ids = append(ids, uint64(id))
		}
	}
	slices.Sort(ids)
	return ids
}

func (a GuildAccess) valid(guild, actor uint64, now time.Time) bool {
	return a.GuildID == guild && guild != 0 && a.OwnerID != 0 && actor != 0 && a.actor() == actor && !a.Member.User.Bot && !a.Member.Pending &&
		(a.Member.CommunicationDisabledUntil == nil || !a.Member.CommunicationDisabledUntil.After(now)) &&
		a.permissions().Has(d.PermissionManageGuild)
}

func (a GuildAccess) allowed(bindings []storage.RoleBinding, tier string) bool {
	return a.permissions().Has(d.PermissionManageGuild) && tierAllowed(bindings, a.actorRoles(), a.recovery(), tier)
}

func (a GuildAccess) fingerprint(bindings []storage.RoleBinding) string {
	// Membership and effective native permissions are checked again for every
	// request. A change to the caller's tier requires a new private link.
	ids := a.actorRoles()
	return fmt.Sprint(a.actor(), "/", a.OwnerID, "/", ids, "/", uint64(a.permissions()), "/", a.tier(ids, bindings))
}

func (a GuildAccess) tier(ids []uint64, bindings []storage.RoleBinding) string {
	if tierAllowed(bindings, ids, false, "admin") {
		return "admin"
	}
	if tierAllowed(bindings, ids, false, "moderator") {
		return "moderator"
	}
	if tierAllowed(bindings, ids, false, "operator") {
		return "operator"
	}
	return "viewer"
}

func (a GuildAccess) role(id uint64) (d.Role, bool) {
	for _, r := range a.Roles {
		if uint64(r.ID) == id && id != a.GuildID && id != 0 {
			return r, true
		}
	}
	return d.Role{}, false
}

func (a GuildAccess) bindable(id uint64) bool {
	role, ok := a.role(id)
	return ok && !role.Managed && (a.actor() == a.OwnerID || highestRolePosition(a.Roles, a.Member.RoleIDs) > role.Position)
}

func (a GuildAccess) channel(id uint64) (d.GuildChannel, bool) {
	for _, ch := range a.Channels {
		if ch == nil || uint64(ch.ID()) != id || uint64(ch.GuildID()) != a.GuildID || id == 0 ||
			(ch.Type() != d.ChannelTypeGuildText && ch.Type() != d.ChannelTypeGuildNews) {
			continue
		}
		if a.actor() != a.OwnerID && !effectivePermissions(snowflake.ID(a.GuildID), a.Roles, a.Member, ch).Has(d.PermissionViewChannel) {
			continue
		}
		return ch, true
	}
	return nil, false
}

func (a GuildAccess) missing(id uint64, purpose string) []string {
	ch, ok := a.channel(id)
	if !ok || a.Bot.User.ID == 0 {
		return []string{"Channel unavailable"}
	}
	p := effectivePermissions(snowflake.ID(a.GuildID), a.Roles, a.Bot, ch)
	required := []struct {
		bit  d.Permissions
		name string
	}{
		{d.PermissionViewChannel, "View Channel"}, {d.PermissionSendMessages, "Send Messages"}, {d.PermissionEmbedLinks, "Embed Links"},
	}
	var missing []string
	for _, perm := range required {
		if !p.Has(perm.bit) {
			missing = append(missing, perm.name)
		}
	}
	if (purpose == "live" || purpose == "reports") && !p.Has(d.PermissionReadMessageHistory) {
		missing = append(missing, "Read Message History")
	}
	return missing
}

func (a GuildAccess) destination(id uint64, purpose string) error {
	if id == 0 || len(a.missing(id, purpose)) != 0 {
		return errDestination
	}
	return nil
}

func (a GuildAccess) roleLabel(id uint64) string {
	if id == 0 {
		return "Unbound"
	}
	role, ok := a.role(id)
	if !ok {
		return "Deleted role · " + decimal(id)
	}
	return "@" + role.Name + " · " + decimal(id)
}

func (a GuildAccess) channelLabel(id uint64) string {
	if id == 0 {
		return "Not set"
	}
	if ch, ok := a.channel(id); ok {
		return "#" + ch.Name() + " · " + decimal(id)
	}
	return "Channel unavailable"
}

func (a GuildAccess) visibleID(id uint64) string {
	if _, ok := a.channel(id); ok {
		return decimal(id)
	}
	return ""
}

func decimal(id uint64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatUint(id, 10)
}

func parseID(value string, empty bool) (uint64, error) {
	if value == "" && empty {
		return 0, nil
	}
	n, err := strconv.ParseUint(value, 10, 63)
	if err != nil || n == 0 || decimal(n) != value {
		return 0, errBadRequest
	}
	return n, nil
}

func (a GuildAccess) accessFindings(bindings []storage.RoleBinding, roleID, channelID uint64) ([]PermissionFinding, error) {
	_, ok := a.role(roleID)
	ch, visible := a.channel(channelID)
	if !ok || !visible {
		return nil, errForbidden
	}
	hypothetical := d.Member{RoleIDs: []snowflake.ID{snowflake.ID(roleID)}}
	perms := effectivePermissions(snowflake.ID(a.GuildID), a.Roles, hypothetical, ch)
	bot := effectivePermissions(snowflake.ID(a.GuildID), a.Roles, a.Bot, ch)
	ids := []uint64{roleID}
	type check struct {
		action, command, tier, member, bot string
		userBits, botBits                  d.Permissions
		hierarchy                          bool
	}
	const use = d.PermissionViewChannel | d.PermissionUseApplicationCommands
	const posts = d.PermissionViewChannel | d.PermissionSendMessages | d.PermissionEmbedLinks
	const read = d.PermissionReadMessageHistory
	checks := []check{
		{"", "/settings · server defaults", "admin", "Manage Server", "View, send and embed", d.PermissionManageGuild, posts, false},
		{"", "/settings roles bind or remove", "admin", "Manage Server and Manage Roles", "View, send and embed", d.PermissionManageGuild | d.PermissionManageRoles, posts, true},
		{"", "/alerts · /reports schedule · /watch server", "operator", "Manage Server", "View, send and embed", d.PermissionManageGuild, posts, false},
		{"warn", "/moderation warn", "moderator", "Moderate Members", "View, send and embed", 0, posts, true},
		{"timeout", "/moderation timeout · remove-timeout", "moderator", "Moderate Members", "Moderate Members", 0, d.PermissionModerateMembers, true},
		{"kick", "/moderation kick", "moderator", "Kick Members", "Kick Members", 0, d.PermissionKickMembers, true},
		{"ban", "/moderation ban · unban", "moderator", "Ban Members", "Ban Members", 0, d.PermissionBanMembers, true},
		{"history", "/moderation history · case", "moderator", "Moderate, Kick or Ban Members", "View, send and embed", 0, posts, false},
		{"delete-message", "/moderation delete-message", "admin", "Manage Messages and Read Message History", "View, read history and manage messages", read, d.PermissionViewChannel | read | d.PermissionManageMessages, false},
	}
	var result []PermissionFinding
	for _, c := range checks {
		f := PermissionFinding{Command: c.command, Tier: c.tier, Member: c.member, Bot: c.bot, Status: "Eligible", Reason: "With this role alone. Actual member access is checked again."}
		switch {
		case !bot.Has(c.botBits):
			f.Status, f.Reason = "Blocked", "Bot permissions are missing in this channel."
		case !tierAllowed(bindings, ids, perms.Has(d.PermissionAdministrator), c.tier):
			f.Status, f.Reason = "Unknown", "Another bound role would be required."
		case !perms.Has(use|c.userBits) || (c.action != "" && !hasNativeModerationPermission(perms, false, c.action)):
			f.Status, f.Reason = "Unknown", "This role alone lacks channel or command permissions."
		case c.hierarchy:
			f.Status, f.Reason = "Unknown", "Depends on the target and Discord role order."
		case len(ch.PermissionOverwrites()) > 0 && !perms.Has(d.PermissionAdministrator):
			f.Status, f.Reason = "Unknown", "Individual overwrites or other roles can change access."
		}
		result = append(result, f)
	}
	return result, nil
}

func controlMessage(err error) string {
	switch {
	case errors.Is(err, errDestination):
		return "Choose an accessible text channel where SkyFeed can post embeds. Live and report channels also need Read Message History."
	case errors.Is(err, errLocked):
		return "Managed by Nix or locked during role migration. Review startup ownership before editing."
	case errors.Is(err, errForbidden):
		return "Your server role or Discord permissions no longer allow this action."
	case errors.Is(err, storage.ErrRevision), errors.Is(err, errConflict):
		return "Server settings changed. Review the current values and try again."
	case errors.Is(err, errBadRequest):
		return "Check the selected values. Roles must exist, be below your highest role and be managed by a person."
	case errors.Is(err, storage.ErrWatchLimit):
		return fmt.Sprintf("The limit is %d enabled watches.", storage.MaxEnabledWatches)
	case errors.Is(err, errExpired):
		return "This private review expired. Start a new review."
	default:
		return "SkyFeed could not verify the request. Check the connection and try again."
	}
}

func roleCommands(tier string) string {
	var commands []string
	if tierRank(tier) >= 1 {
		commands = append(commands, "/alerts, /reports schedule and server-wide /watch")
	}
	if tierRank(tier) >= 2 {
		commands = append(commands, "/moderation subject to role order")
	}
	if tierRank(tier) >= 3 {
		commands = append(commands, "/settings, /audit and message deletion")
	}
	return strings.Join(commands, " · ")
}
