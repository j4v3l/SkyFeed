package discord

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/rules"
)

const viewWatchPreview = "watch-preview"
const maxPreviewLookups = 2000

type previewCache interface {
	Preview(icao, callsign string) (domain.Enrichment, bool)
}

func watchDraft(request CommandRequest) (domain.WatchRule, error) {
	kind := domain.RuleType(request.Strings["kind"])
	if !validRuleType(kind) {
		return domain.WatchRule{}, errors.New("that watch rule type is not supported")
	}
	value := strings.ToUpper(strings.TrimSpace(request.Strings["value"]))
	if value == "" || utf8.RuneCountInString(value) > 64 || strings.ContainsAny(value, "\r\n\t") {
		return domain.WatchRule{}, errors.New("watch values must contain 1–64 characters on one line")
	}
	bestEffort := kind == domain.RuleOperator || kind == domain.RuleOwner || kind == domain.RuleAircraftType
	minimum := 2
	if bestEffort {
		minimum = 1
	}
	return domain.WatchRule{
		GuildID: request.GuildID, UserID: request.UserID, ServerScope: request.Bools["server"],
		FeederScope: requestFeederID(request), Type: kind, Value: value, Enabled: true,
		Cooldown: 15 * time.Minute, MinimumObservations: minimum, BestEffortEnrichment: bestEffort,
	}, nil
}

func (router *Router) previewWatch(request CommandRequest, responder InteractionResponder, snapshot *domain.Snapshot) error {
	rule, err := watchDraft(request)
	if err != nil {
		return responder.CreateMessage(errorMessage(err.Error()))
	}
	if snapshot == nil || snapshot.FetchedAt.IsZero() || (snapshot.Health.Aircraft.Status != domain.HealthHealthy && snapshot.Health.Aircraft.Status != domain.HealthDegraded) {
		return responder.CreateMessage(errorMessage("This feeder has no fresh aircraft snapshot. Try again after its next delivery."))
	}
	scope := "All feeders"
	if rule.FeederScope != domain.FeederAll {
		scope = "Local feeder"
		if d, ok := router.feederDescriptor(rule.FeederScope); ok {
			scope = d.DisplayName
		}
	}
	cache, _ := router.enrichment.(previewCache)
	matches := render.FactGroup{Title: "Matching aircraft"}
	total, checked, known := 0, 0, 0
	for _, aircraft := range snapshot.Aircraft {
		var metadata domain.Enrichment
		if rule.BestEffortEnrichment {
			if cache == nil || checked >= maxPreviewLookups {
				break
			}
			checked++
			value, ok := cache.Preview(aircraft.ICAO, aircraft.Callsign)
			if !ok {
				continue
			}
			known++
			metadata = value
		}
		if rules.PreviewMatch(rule, aircraft, metadata) {
			total++
			if len(matches.Lines) < render.DefaultPageSize {
				matches.Lines = append(matches.Lines, render.Facts(render.InlineCode(aircraft.ICAO), render.PlainText(aircraft.Callsign), render.PlainText(aircraft.Registration)))
			}
		}
	}
	label, condition := string(rule.Type), "equals"
	if rule.Type == domain.RuleCallsignPrefix {
		label, condition = "Callsign", "starts with"
	}
	count := fmt.Sprintf("%d matches", total)
	if total == 1 {
		count = "1 match"
	}
	summary := fmt.Sprintf("**%s** · %s\n%s %s %s", count, render.PlainText(scope), render.PlainText(label), condition, render.InlineCode(rule.Value))
	if total > len(matches.Lines) {
		matches.Title = fmt.Sprintf("First %d matches", len(matches.Lines))
	}
	if total == 0 {
		matches.Lines = []string{"No matching aircraft in the checked data."}
	}
	explanation := "Saved watches require two observations. Matches use the server's configured alerts channel."
	if rule.BestEffortEnrichment {
		explanation = fmt.Sprintf("Best effort • Fresh cached metadata for %d of %d checked (%d visible). No lookups sent. Matches use the server's alerts channel.", known, checked, len(snapshot.Aircraft))
		if cache == nil {
			explanation = "Cached metadata is unavailable. This watch needs ADSBDB enrichment to match."
		}
	}
	embed := render.Card(render.CardModel{View: "Watch preview", Status: summary, Purpose: explanation, Timestamp: router.now(), Sections: []render.FactGroup{matches}, Footer: "Private preview • Nothing saved or sent • No cooldown started"})
	message := render.SafeMessage(embed, true)
	if router.repository == nil {
		return responder.CreateMessage(message)
	}
	session, err := router.sessions.CreateWithTTL(request.UserID, request.GuildID, request.ChannelID, viewWatchPreview, "", rule.Value, "", 5*time.Minute)
	if err != nil {
		return responder.CreateMessage(message)
	}
	session.WatchKind, session.FeederID = rule.Type, rule.FeederScope
	if err := router.sessions.Update(session); err != nil {
		router.sessions.Delete(session.ID)
		return responder.CreateMessage(message)
	}
	save, _ := CustomID(session.ID, "watch-confirm")
	closeID, _ := CustomID(session.ID, "close")
	message = message.AddActionRow(disgocord.NewPrimaryButton("Save personal watch", save), disgocord.NewSecondaryButton("Cancel", closeID))
	return responder.CreateMessage(message)
}

func (router *Router) confirmWatch(session Session, action string, responder InteractionResponder) error {
	if (action != "watch-confirm" && action != "close") || !router.sessions.consume(session) {
		return responder.CreateMessage(errorMessage("This preview has expired or was already used."))
	}
	finish := func(message disgocord.MessageCreate) error {
		return responder.UpdateMessage(messageUpdate(message).ClearComponents())
	}
	if action == "close" {
		return finish(infoMessage("Preview closed", "No watch was saved."))
	}
	if _, multi := router.snapshots.(FeederSnapshotProvider); multi && session.FeederID != domain.FeederAll {
		if descriptor, ok := router.feederDescriptor(session.FeederID); !ok || !descriptor.Enabled {
			return finish(errorMessage("That feeder is no longer available. Preview the watch again."))
		}
	}
	draft, err := watchDraft(CommandRequest{GuildID: session.GuildID, UserID: session.UserID, Strings: map[string]string{"feeder": string(session.FeederID), "kind": string(session.WatchKind), "value": session.Query}})
	if err != nil {
		return finish(errorMessage(err.Error()))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if router.repository == nil || router.ensureGuild(ctx, session.GuildID) != nil {
		return finish(errorMessage("Watch storage is temporarily unavailable."))
	}
	rule, err := router.repository.CreateWatchRule(ctx, draft)
	if err != nil {
		return finish(errorMessage("The watch rule could not be saved."))
	}
	router.requestRuleReload()
	return finish(infoMessage("Watch rule saved", fmt.Sprintf("Personal rule %d watches %s %s.", rule.ID, rule.Type, rule.Value)))
}
