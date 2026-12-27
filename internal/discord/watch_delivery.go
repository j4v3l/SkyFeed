package discord

import (
	"context"
	"fmt"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
)

type destinationAccess uint8

const (
	destinationHidden destinationAccess = iota
	destinationBlocked
	destinationAvailable
)

type destinationChecker func(context.Context, uint64, uint64, uint64) destinationAccess

func (service *GatewayService) checkDestination(ctx context.Context, guild, user, channel uint64) destinationAccess {
	client := service.client.Load()
	if client == nil {
		return destinationHidden
	}
	return checkTextDestination(ctx, client.Rest, botUserID(client), snowflake.ID(guild), snowflake.ID(user), snowflake.ID(channel))
}

// Do not disclose IDs based on the interaction's permissions in another
// channel. Only ordinary text and announcement destinations are verified.
func checkTextDestination(ctx context.Context, api messageDeletionREST, botID, guildID, userID, channelID snowflake.ID) destinationAccess {
	if ctx.Err() != nil || botID == 0 || guildID == 0 || userID == 0 || channelID == 0 {
		return destinationHidden
	}
	raw, err := api.GetChannel(channelID, rest.WithCtx(ctx))
	channel, ok := raw.(disgocord.GuildMessageChannel)
	if err != nil || !ok || channel.ID() != channelID || channel.GuildID() != guildID ||
		(channel.Type() != disgocord.ChannelTypeGuildText && channel.Type() != disgocord.ChannelTypeGuildNews) {
		return destinationHidden
	}
	guild, err := api.GetGuild(guildID, false, rest.WithCtx(ctx))
	if err != nil || guild == nil || guild.ID != guildID {
		return destinationHidden
	}
	member, err := api.GetMember(guildID, userID, rest.WithCtx(ctx))
	if err != nil || member == nil || member.User.ID != userID {
		return destinationHidden
	}
	if guild.OwnerID != userID && !effectivePermissions(guildID, guild.Roles, *member, channel).Has(disgocord.PermissionViewChannel) {
		return destinationHidden
	}
	bot, err := api.GetMember(guildID, botID, rest.WithCtx(ctx))
	if err != nil || bot == nil || bot.User.ID != botID || ctx.Err() != nil {
		return destinationHidden
	}
	required := disgocord.PermissionViewChannel | disgocord.PermissionSendMessages | disgocord.PermissionEmbedLinks
	if !effectivePermissions(guildID, guild.Roles, *bot, channel).Has(required) {
		return destinationBlocked
	}
	return destinationAvailable
}

func (router *Router) watchDelivery(rule domain.WatchRule) render.FactGroup {
	group := render.FactGroup{Title: "Delivery if saved"}
	if router.repository == nil {
		group.Lines = []string{"Watch storage is unavailable."}
		return group
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	lines := []string{fmt.Sprintf("Watch cooldown %s", rule.Cooldown)}
	hours, err := router.repository.QuietHours(ctx, rule.GuildID, rule.UserID)
	switch {
	case err != nil:
		lines = append(lines, "Quiet hours could not be verified.")
	case hours.Location == nil:
		lines = append(lines, "Quiet hours off")
	default:
		label := "Quiet hours"
		if hours.Contains(router.now()) {
			label = "Paused now for quiet hours"
		}
		lines = append(lines, fmt.Sprintf("%s · %02d:%02d–%02d:%02d %s", label, hours.StartMinute/60, hours.StartMinute%60, hours.EndMinute/60, hours.EndMinute%60, render.PlainText(hours.Location.String())))
	}
	policy, err := resolveAlertPolicy(ctx, router.repository, domain.Alert{GuildID: rule.GuildID, Type: rule.Type, Squawk: rule.Value, Priority: domain.AlertNormal})
	if err != nil {
		group.Lines = append(lines, "Server delivery settings could not be verified.")
		return group
	}
	lines[0] += fmt.Sprintf(" · Category cooldown %s", policy.cooldown)
	if policy.paused {
		lines = append(lines, "Server alerts are paused.")
	}
	if policy.disabled {
		lines = append(lines, "Watch alerts are disabled.")
	}
	if policy.muted {
		lines = append(lines, "This squawk watch is muted. Emergency alerts continue.")
	}
	if policy.destination == 0 {
		lines = append(lines, "No alert destination configured.")
	} else {
		access := destinationHidden
		if router.checkDestination != nil {
			access = router.checkDestination(ctx, rule.GuildID, rule.UserID, policy.destination)
		}
		switch access {
		case destinationAvailable:
			lines = append(lines, fmt.Sprintf("Destination <#%d>", policy.destination))
		case destinationBlocked:
			lines = append(lines, fmt.Sprintf("SkyFeed lacks posting permissions in <#%d>.", policy.destination))
		default:
			lines = append(lines, "Destination hidden or unverified.")
		}
	}
	group.Lines = lines
	return group
}
