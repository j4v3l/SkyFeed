package discord

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

const viewDashboard = "dashboard"

// aircraftFilters is shared with /nearby. Keep zero altitude distinct from
// an omitted bound and reject invalid filters before replacing a saved view.
func aircraftFilters(request CommandRequest) (storage.Dashboard, error) {
	d := storage.Dashboard{FeederID: requestFeederID(request), Sort: "distance", PageSize: render.DefaultPageSize}
	if s, ok := request.Strings["sort"]; ok {
		if !validSort(s) {
			return d, errors.New("choose an available aircraft ordering")
		}
		d.Sort = s
	}
	if n, ok := request.Ints["limit"]; ok {
		if n < 1 || n > 25 {
			return d, errors.New("choose a page size between 1 and 25")
		}
		d.PageSize = n
	}
	if r, ok := request.Floats["radius-nm"]; ok {
		if math.IsNaN(r) || math.IsInf(r, 0) || r < 1 || r > 250 {
			return d, errors.New("choose a radius between 1 and 250 nautical miles")
		}
		d.RadiusNM = r
	}
	if s, ok := request.Strings["squawk"]; ok {
		d.Squawk = normalizedSquawk(s)
		if d.Squawk == "" {
			return d, errors.New("enter a four-digit squawk using digits 0 through 7")
		}
	}
	if v, ok := request.Ints["altitude-min"]; ok {
		d.MinFeet = &v
	}
	if v, ok := request.Ints["altitude-max"]; ok {
		d.MaxFeet = &v
	}
	for _, bound := range []*int{d.MinFeet, d.MaxFeet} {
		if bound != nil && (*bound < -2000 || *bound > 100000) {
			return d, errors.New("choose an altitude from -2,000 to 100,000 feet")
		}
	}
	if d.MinFeet != nil && d.MaxFeet != nil && *d.MinFeet > *d.MaxFeet {
		return d, errors.New("minimum altitude cannot be greater than maximum altitude")
	}
	return d, nil
}

func (router *Router) handleDashboard(request CommandRequest, responder InteractionResponder) error {
	if router.repository == nil || request.GuildID == 0 || request.UserID == 0 {
		return responder.CreateMessage(errorMessage("Personal dashboards are unavailable."))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	guild, user := request.GuildID, request.UserID
	var d storage.Dashboard
	switch request.Subcommand {
	case "reset":
		if err := router.repository.SetPersonalDashboard(ctx, guild, user, nil); err != nil {
			return responder.CreateMessage(errorMessage("I could not reset your dashboard. Try again."))
		}
		router.sessions.clearDashboards(guild, user)
		return responder.CreateMessage(infoMessage("My dashboard", "Your dashboard now uses server defaults. Your watches, quiet hours and units are unchanged."))
	case "show":
		saved, ok, err := router.repository.PersonalDashboard(ctx, guild, user)
		if err != nil {
			return responder.CreateMessage(errorMessage("I could not read your dashboard. Try again."))
		}
		d = saved
		if !ok {
			_, id, _ := router.snapshotFor(guild, "")
			d = storage.Dashboard{FeederID: id, Sort: "distance", PageSize: render.DefaultPageSize}
		}
	case "save":
		filters, err := aircraftFilters(request)
		if err != nil {
			return responder.CreateMessage(errorMessage(err.Error()))
		}
		d = filters
		if strings.TrimSpace(request.Strings["feeder"]) == "" {
			_, d.FeederID, _ = router.snapshotFor(guild, "")
		}
		if _, enabled := router.dashboardScope(d.FeederID); !d.FeederID.Valid() || !enabled {
			return responder.CreateMessage(errorMessage("Choose an enabled feeder from the suggestions."))
		}
		if router.ensureGuild(ctx, guild) != nil || router.repository.SetPersonalDashboard(ctx, guild, user, &d) != nil {
			return responder.CreateMessage(errorMessage("I could not save your dashboard. Check the feeder and try again."))
		}
		router.sessions.clearDashboards(guild, user)
	default:
		return responder.CreateMessage(errorMessage("Choose show, save or reset for your dashboard."))
	}
	return router.openAircraftList(request, responder, viewDashboard, d, nil)
}

func (manager *SessionManager) clearDashboards(guild, user uint64) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	for id, session := range manager.sessions {
		if session.View == viewDashboard && session.GuildID == guild && session.UserID == user {
			manager.deleteLocked(id, session)
		}
	}
}

func (router *Router) openAircraftList(request CommandRequest, responder InteractionResponder, view string, d storage.Dashboard, snapshot *domain.Snapshot) error {
	session, err := router.sessions.Create(request.UserID, request.GuildID, request.ChannelID, view, d.Sort, "", d.Squawk)
	if err != nil {
		if view == viewDashboard && request.Subcommand == "save" {
			return responder.CreateMessage(infoMessage("Dashboard saved", "Close an older view, then use `/dashboard show`."))
		}
		return responder.CreateMessage(errorMessage("Too many active views. Close an older SkyFeed view and try again."))
	}
	session.PageSize = d.PageSize
	session.Units = router.effectiveUnits(request.GuildID, request.UserID)
	session.FeederID = d.FeederID
	session.RadiusNM = d.RadiusNM
	if d.MinFeet != nil {
		session.HasMin, session.MinFeet = true, *d.MinFeet
	}
	if d.MaxFeet != nil {
		session.HasMax, session.MaxFeet = true, *d.MaxFeet
	}
	if view == viewDashboard {
		snapshot = router.snapshotForSession(session)
	}
	if err := router.sessions.Update(session); err != nil {
		return err
	}
	message, err := router.nearbyMessage(session, snapshot)
	if err != nil {
		return err
	}
	if view == viewDashboard && request.Subcommand == "save" {
		message = message.WithContent("Dashboard saved.")
	}
	if err := responder.CreateMessage(message); err != nil {
		router.sessions.Delete(session.ID)
		return err
	}
	return nil
}

func (router *Router) dashboardScope(id domain.FeederID) (string, bool) {
	if id == domain.FeederAll {
		return "All feeders", true
	}
	if _, ok := router.snapshots.(FeederSnapshotProvider); !ok && id == domain.FeederLocal {
		return "Local feeder", true
	}
	if d, ok := router.feederDescriptor(id); ok && d.Enabled {
		return render.PlainText(d.DisplayName), true
	}
	return "Feeder unavailable", false
}

func dashboardEmbed(embed disgocord.Embed, session Session, scope string, live bool) disgocord.Embed {
	embed.Title = "SkyFeed • My dashboard"
	if !live {
		embed.Description = "No live data for this scope. Refresh later or choose another feeder."
	}
	filters := []string{scope, "Sort by " + session.Sort, fmt.Sprintf("%d per page", session.PageSize)}
	if session.RadiusNM > 0 {
		filters = append(filters, fmt.Sprintf("Within %g NM", session.RadiusNM))
	}
	if session.HasMin {
		filters = append(filters, fmt.Sprintf("Min %d ft", session.MinFeet))
	}
	if session.HasMax {
		filters = append(filters, fmt.Sprintf("Max %d ft", session.MaxFeet))
	}
	if session.Squawk != "" {
		filters = append(filters, "Squawk "+session.Squawk)
	}
	embed.Description = strings.Join(filters, " • ") + "\n" + embed.Description + "\nUse `/dashboard save` to replace this view or `/dashboard reset` to clear it."
	return embed
}
