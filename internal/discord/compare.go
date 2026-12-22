package discord

import (
	"context"
	"time"

	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/report"
)

func (router *Router) compareTraffic(ctx context.Context, request CommandRequest, responder InteractionResponder) error {
	if !(request.Administrator || request.ManageGuild) || !router.authorizedTier(ctx, request.GuildID, request.RoleIDs, request.Administrator, "operator") {
		return responder.CreateMessage(errorMessage("An Operator or Admin role plus Manage Server permission is required for traffic comparisons."))
	}
	now := router.now()
	end, period, err := report.CompletedWindow(now, request.Strings["period"])
	if err != nil {
		return responder.CreateMessage(errorMessage(err.Error()))
	}
	scope := requestFeederID(request)
	name := "All feeders"
	if scope != domain.FeederAll {
		feeder, err := router.repository.Feeder(ctx, scope)
		if err != nil || feeder.GuildID != request.GuildID {
			return responder.CreateMessage(errorMessage("Choose an approved feeder."))
		}
		name = feeder.Descriptor.DisplayName
	}
	comparison, err := router.repository.CompareTraffic(ctx, request.GuildID, scope, end, period)
	if err != nil {
		return responder.CreateMessage(errorMessage("The traffic comparison could not be loaded."))
	}
	label := map[time.Duration]string{time.Hour: "hours", 24 * time.Hour: "days", 7 * 24 * time.Hour: "weeks"}[period]
	units := router.effectiveUnits(request.GuildID, request.UserID)
	return responder.CreateMessage(render.SafeMessage(render.TrafficComparison(comparison, name, label, units, now), true))
}
