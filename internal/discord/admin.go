package discord

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

func watchWriteError(err error) disgocord.MessageCreate {
	if errors.Is(err, storage.ErrWatchLimit) {
		return errorMessage(fmt.Sprintf("This server has reached its limit of %d enabled watches. Disable or remove a watch first.", storage.MaxEnabledWatches))
	}
	return errorMessage("The watch rule could not be saved.")
}

func (router *Router) handleWatch(request CommandRequest, responder InteractionResponder) error {
	if router.repository == nil {
		return responder.CreateMessage(errorMessage("Persistent watch storage is unavailable."))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := router.ensureGuild(ctx, request.GuildID); err != nil {
		return responder.CreateMessage(errorMessage("Watch storage is temporarily unavailable."))
	}
	switch request.Subcommand {
	case "add":
		draft, err := watchDraft(request)
		if err != nil {
			return responder.CreateMessage(errorMessage(err.Error()))
		}
		if draft.ServerScope {
			return router.saveSetting(request, ControlChange{Kind: "watch", Rule: string(draft.Type), Value: draft.Value, Feeder: string(draft.FeederScope)}, responder)
		}
		rule, err := router.repository.CreateWatchRule(ctx, draft)
		if err != nil {
			return responder.CreateMessage(watchWriteError(err))
		}
		router.requestRuleReload()
		return responder.CreateMessage(infoMessage("Watch rule saved", fmt.Sprintf("Rule %d watches %s %s.", rule.ID, rule.Type, rule.Value)))
	case "list":
		if _, err := router.repository.WatchRules(ctx, request.GuildID, request.UserID, 1); err != nil {
			return responder.CreateMessage(errorMessage("Watch rules could not be loaded."))
		}
		session, err := router.newStoredListSession(request, viewWatchRulesList)
		if err != nil {
			return responder.CreateMessage(errorMessage(err.Error()))
		}
		message, err := router.storedListMessage(session)
		if err != nil {
			router.sessions.Delete(session.ID)
			return responder.CreateMessage(errorMessage("Watch rules could not be loaded."))
		}
		return responder.CreateMessage(message)
	case "remove", "enable", "disable":
		return router.changeWatch(ctx, request, responder)
	default:
		return responder.CreateMessage(errorMessage("Choose a watch subcommand."))
	}
}

func (router *Router) changeWatch(ctx context.Context, request CommandRequest, responder InteractionResponder) error {
	id, err := strconv.ParseInt(request.Strings["rule"], 10, 64)
	if err != nil || id <= 0 {
		return responder.CreateMessage(errorMessage("Select a valid saved watch rule."))
	}
	rule, found, err := router.repository.VisibleWatchRule(ctx, request.GuildID, request.UserID, id)
	if err != nil {
		return responder.CreateMessage(errorMessage("Watch rules could not be loaded."))
	}
	if found {
		if rule.ServerScope {
			c := ControlChange{Kind: "watchState", ID: strconv.FormatInt(id, 10), Enabled: request.Subcommand == "enable"}
			if request.Subcommand == "remove" {
				c.Kind = "removeWatch"
			}
			return router.saveSetting(request, c, responder)
		}
		switch request.Subcommand {
		case "remove":
			err = router.repository.DeleteWatchRule(ctx, id, request.GuildID)
		case "enable":
			rule.Enabled = true
			err = router.repository.UpdateWatchRule(ctx, rule)
		case "disable":
			rule.Enabled = false
			err = router.repository.UpdateWatchRule(ctx, rule)
		}
		if err != nil {
			return responder.CreateMessage(watchWriteError(err))
		}
		router.requestRuleReload()
		return responder.CreateMessage(infoMessage("Watch rule updated", fmt.Sprintf("Rule %d was %s.", id, request.Subcommand)))
	}
	return responder.CreateMessage(errorMessage("That rule does not exist or is not visible to you."))
}

func (router *Router) handleAlerts(request CommandRequest, responder InteractionResponder) error {
	if router.repository == nil {
		return responder.CreateMessage(errorMessage("Persistent alert configuration is unavailable."))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := router.ensureGuild(ctx, request.GuildID); err != nil {
		return responder.CreateMessage(errorMessage("Alert configuration is temporarily unavailable."))
	}
	if request.Subcommand == "configure" {
		minutes, set := request.Ints["cooldown-minutes"]
		if !set {
			minutes = 15
		}
		return router.saveSetting(request, ControlChange{Kind: "alert", Category: request.Strings["category"], Enabled: request.Bools["enabled"], Cooldown: minutes, ChannelID: decimal(request.IDs["destination"])}, responder)
	}
	if !(request.Administrator || request.ManageGuild) || !router.authorizedTier(ctx, request.GuildID, request.RoleIDs, request.Administrator, "operator") {
		return responder.CreateMessage(errorMessage("An Operator or Admin role plus Manage Server permission is required to view alert settings."))
	}
	if _, err := router.repository.AlertConfigs(ctx, request.GuildID); err != nil {
		return responder.CreateMessage(errorMessage("Alert configuration could not be loaded."))
	}
	session, err := router.newStoredListSession(request, viewAlertConfigsList)
	if err != nil {
		return responder.CreateMessage(errorMessage(err.Error()))
	}
	message, err := router.storedListMessage(session)
	if err != nil {
		router.sessions.Delete(session.ID)
		return responder.CreateMessage(errorMessage("Alert configuration could not be loaded."))
	}
	return responder.CreateMessage(message)
}

func (router *Router) handleReports(request CommandRequest, responder InteractionResponder) error {
	if router.repository == nil {
		return responder.CreateMessage(errorMessage("Report storage is unavailable."))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := router.ensureGuild(ctx, request.GuildID); err != nil {
		return responder.CreateMessage(errorMessage("Report storage is temporarily unavailable."))
	}
	switch request.Subcommand {
	case "compare":
		return router.compareTraffic(ctx, request, responder)
	case "generate":
		period, err := time.ParseDuration(request.Strings["period"])
		if err != nil || period < time.Hour || period > 7*24*time.Hour {
			return responder.CreateMessage(errorMessage("Choose a valid bounded report period."))
		}
		to := router.now().UTC()
		feederScope := requestFeederID(request)
		if feederScope != domain.FeederAll && !feederScope.Valid() {
			return responder.CreateMessage(errorMessage("Choose a valid approved feeder."))
		}
		summary, err := router.repository.ReportSummaryForScope(ctx, request.GuildID, feederScope, to.Add(-period), to)
		if err != nil {
			return responder.CreateMessage(errorMessage("The report could not be generated."))
		}
		return responder.CreateMessage(render.SafeMessage(render.ReportWithUnits(summary, router.effectiveUnits(request.GuildID, request.UserID)), false))
	case "schedule":
		return router.saveSetting(request, ControlChange{Kind: "schedule", Cadence: request.Strings["cadence"], ChannelID: decimal(request.IDs["destination"])}, responder)
	case "list":
		if !(request.Administrator || request.ManageGuild) || !router.authorizedTier(ctx, request.GuildID, request.RoleIDs, request.Administrator, "operator") {
			return responder.CreateMessage(errorMessage("An Operator or Admin role plus Manage Server permission is required to view report schedules."))
		}
		if _, err := router.repository.ReportSchedules(ctx, request.GuildID); err != nil {
			return responder.CreateMessage(errorMessage("Report schedules could not be loaded."))
		}
		session, err := router.newStoredListSession(request, viewReportSchedulesList)
		if err != nil {
			return responder.CreateMessage(errorMessage(err.Error()))
		}
		message, err := router.storedListMessage(session)
		if err != nil {
			router.sessions.Delete(session.ID)
			return responder.CreateMessage(errorMessage("Report schedules could not be loaded."))
		}
		return responder.CreateMessage(message)
	default:
		return responder.CreateMessage(errorMessage("Choose a reports subcommand."))
	}
}

func (router *Router) handleSettings(request CommandRequest, responder InteractionResponder) error {
	if router.repository == nil {
		return responder.CreateMessage(errorMessage("Persistent server settings are unavailable."))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := router.ensureGuild(ctx, request.GuildID); err != nil {
		return responder.CreateMessage(errorMessage("Server settings are temporarily unavailable."))
	}
	if !(request.Administrator || request.ManageGuild) || !router.authorizedTier(ctx, request.GuildID, request.RoleIDs, request.Administrator, "admin") {
		return responder.CreateMessage(errorMessage("A configured Admin role plus Manage Server permission is required. A Discord Administrator can bootstrap the first binding."))
	}
	if request.Group == "roles" {
		if (request.Subcommand == "bind" || request.Subcommand == "remove") && !request.Administrator && !request.Permissions.Has(disgocord.PermissionManageRoles) {
			return responder.CreateMessage(errorMessage("Manage Roles permission is additionally required to change SkyFeed role bindings."))
		}
		switch request.Subcommand {
		case "list":
			return router.roleList(ctx, request, responder)
		case "bind", "remove":
			role := decimal(request.IDs["role"])
			if request.Subcommand == "bind" && role == "" {
				return responder.CreateMessage(errorMessage("Select a valid role."))
			}
			if request.Subcommand == "remove" {
				role = ""
			}
			return router.saveSetting(request, ControlChange{Kind: "role", Tier: request.Strings["tier"], RoleID: role}, responder)
		default:
			return responder.CreateMessage(errorMessage("Choose a roles subcommand."))
		}
	}
	switch request.Subcommand {
	case "layout":
		return router.saveSetting(request, ControlChange{Kind: "layout", Value: request.Strings["style"]}, responder)
	case "clear-channel":
		return router.saveSetting(request, ControlChange{Kind: "channel", Purpose: request.Strings["purpose"]}, responder)
	case "channels":
		if request.IDs["channel"] == 0 {
			return responder.CreateMessage(errorMessage("Select a Discord channel. Use /settings clear-channel to remove a binding."))
		}
		return router.saveSetting(request, ControlChange{Kind: "channel", Purpose: request.Strings["purpose"], ChannelID: decimal(request.IDs["channel"])}, responder)
	case "test":
		return router.saveSetting(request, ControlChange{Kind: "test", Purpose: request.Strings["purpose"]}, responder)
	case "units":
		return router.saveSetting(request, ControlChange{Kind: "units", Value: request.Strings["system"]}, responder)
	case "pause-alerts", "resume-alerts":
		return router.saveSetting(request, ControlChange{Kind: "pause", Enabled: request.Subcommand == "pause-alerts"}, responder)
	case "mute-squawk", "unmute-squawk":
		return router.saveSetting(request, ControlChange{Kind: "mutes"}, responder)
	case "recreate-dashboard":
		if router.dashboardReset == nil {
			return responder.CreateMessage(errorMessage("Dashboard recreation is not ready."))
		}
		if err := router.dashboardReset(ctx); err != nil {
			return responder.CreateMessage(errorMessage("The live dashboard could not be recreated."))
		}
		return responder.CreateMessage(infoMessage("Dashboard reset", "The stored dashboard binding was cleared. SkyFeed will post a fresh live message on the next refresh."))
	default:
		return responder.CreateMessage(errorMessage("Choose a settings subcommand."))
	}
}

func joinMutedSquawk(existing, code string) string {
	parts := splitMutedSquawks(existing)
	for _, part := range parts {
		if part == code {
			return strings.Join(parts, ",")
		}
	}
	parts = append(parts, code)
	return strings.Join(parts, ",")
}

func removeMutedSquawk(existing, code string) string {
	parts := splitMutedSquawks(existing)
	next := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != code {
			next = append(next, part)
		}
	}
	return strings.Join(next, ",")
}

func splitMutedSquawks(raw string) []string {
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	seen := make(map[string]struct{})
	for _, part := range parts {
		code := strings.TrimSpace(part)
		if !squawkPattern.MatchString(code) {
			continue
		}
		if _, exists := seen[code]; exists {
			continue
		}
		seen[code] = struct{}{}
		result = append(result, code)
	}
	return result
}

func mutedSquawkSet(raw string) map[string]struct{} {
	parts := splitMutedSquawks(raw)
	result := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		result[part] = struct{}{}
	}
	return result
}

func (router *Router) autocompleteRules(request AutocompleteRequest, responder InteractionResponder) error {
	if router.repository == nil {
		return responder.Autocomplete(nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	rules, _, err := router.repository.VisibleWatchPage(ctx, request.GuildID, request.UserID, storage.WatchFilter{Search: request.Query, Size: 25})
	if err != nil {
		return responder.Autocomplete(nil)
	}
	choices := make([]disgocord.AutocompleteChoice, 0, min(25, len(rules)))
	for _, rule := range rules {
		label := fmt.Sprintf("#%d • %s • %s", rule.ID, rule.Type, rule.Value)
		choices = append(choices, disgocord.AutocompleteChoiceString{Name: render.Truncate(label, 100), Value: strconv.FormatInt(rule.ID, 10)})
	}
	return responder.Autocomplete(choices)
}

func (router *Router) ensureGuild(ctx context.Context, guildID uint64) error {
	return router.repository.EnsureGuild(ctx, guildID)
}

func validRuleType(value domain.RuleType) bool {
	switch value {
	case domain.RuleICAO, domain.RuleRegistration, domain.RuleCallsign, domain.RuleCallsignPrefix, domain.RuleSquawk, domain.RuleOperator, domain.RuleOwner, domain.RuleAircraftType:
		return true
	default:
		return false
	}
}
