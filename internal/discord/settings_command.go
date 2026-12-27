package discord

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"time"

	d "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

// All server mutations, including Discord interactions when the dashboard is
// disabled, use the same planner. Personal watches never enter this service.
func (router *Router) saveSetting(q CommandRequest, c ControlChange, responder InteractionResponder) error {
	a := router.administration
	if a == nil || q.GuildID != a.options.GuildID || !(q.ManageGuild || q.Administrator) {
		return responder.CreateMessage(errorMessage("Server settings are unavailable or Manage Server is missing."))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	message, err := a.commandChange(ctx, q, c)
	if err != nil {
		a.audit(q.UserID, rand.Text(), "discord", changeContracts[c.Kind].section, c.auditFields(), controlError(err))
		return responder.CreateMessage(errorMessage(controlMessage(err)))
	}
	return responder.CreateMessage(message)
}

func (a *Administration) commandChange(ctx context.Context, q CommandRequest, c ControlChange) (d.MessageCreate, error) {
	scope := authoritySection(changeContracts[c.Kind].section, c.Kind)
	a.mu.Lock()
	generation := a.generation
	a.mu.Unlock()
	access, err := a.identity(ctx, q.UserID, true)
	if err != nil {
		return d.MessageCreate{}, err
	}
	var ticket reviewedChange
	var v settingsView
	err = a.repo.ViewSettings(ctx, func(r storage.SettingsReader) error {
		var err error
		v, err = loadSettings(ctx, r, access, a.options.Roles, scope)
		if err != nil {
			return err
		}
		// Slash commands edit a single code. Convert to the same reviewed,
		// normalized list as the administration editor, from this revision.
		if c.Kind == "mutes" {
			code := strings.TrimSpace(q.Strings["code"])
			if !squawkPattern.MatchString(code) {
				return errBadRequest
			}
			c.Value = joinMutedSquawk(v.guild.MutedSquawks, code)
			if q.Subcommand == "unmute-squawk" {
				c.Value = removeMutedSquawk(v.guild.MutedSquawks, code)
			}
		}
		if c.Kind == "test" {
			c.ChannelID = decimal(v.channelID(c.Purpose))
		}
		p, err := v.plan(ctx, r, c)
		if err != nil {
			return err
		}
		ticket = a.review(v, c, p)
		return nil
	})
	if err != nil {
		return d.MessageCreate{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneLocked(a.now())
	if generation != a.generation || !a.ready() {
		return d.MessageCreate{}, errUnavailable
	}
	if ticket.review.Discord || ticket.review.Test || ticket.review.Emergency || ticket.review.Deletion {
		if q.directMessage {
			return errorMessage("Run this change in the configured server for private approval."), nil
		}
		return a.promptLocked(v, privatePrompt{kind: "slash", actor: q.UserID, identity: ticket.identity, expires: a.now().Add(approvalTTL), slash: &ticket}, &ticket)
	}
	rec, _, err := a.commit(ctx, access, ticket, false)
	if err != nil {
		return d.MessageCreate{}, err
	}
	a.audit(rec.Actor, rec.RequestID, "discord", rec.Scope, rec.Fields, rec.Result)
	change := ticket.review.Changes[0]
	detail := fmt.Sprintf("%s · %s", render.PlainText(change.Field), render.PlainText(change.After))
	if len(ticket.review.Notes) > 0 && !strings.HasPrefix(ticket.review.Notes[0], "Server-wide") {
		detail += "\n" + render.PlainText(ticket.review.Notes[0])
	}
	return infoMessage(ticket.review.Title+" saved", detail), nil
}

func (router *Router) roleList(ctx context.Context, q CommandRequest, responder InteractionResponder) error {
	a := router.administration
	if a == nil {
		return responder.CreateMessage(errorMessage("Current Discord roles could not be verified."))
	}
	v, err := a.checked(ctx, q.UserID, false, "roles", "")
	if err != nil {
		return responder.CreateMessage(errorMessage(controlMessage(err)))
	}
	var out ControlResponse
	v.roleRows(&out)
	var sections []render.FactGroup
	for _, row := range out.Items {
		lines := []string{"**Effective**  " + render.PlainText(row.Display)}
		if row.Managed {
			lines = append(lines, "Managed by Nix · configured "+render.InlineCode(row.Configured))
		}
		if row.Proposed != "" {
			lines = append(lines, "Reviewed · "+render.PlainText(row.Proposed))
		}
		if len(row.Missing) > 0 {
			lines = append(lines, "Role alone lacks "+strings.Join(row.Missing, ", "))
		}
		sections = append(sections, render.FactGroup{Title: row.Label, Lines: lines})
	}
	embed := render.Card(render.CardModel{View: "Role access", Status: "🔐 **" + render.PlainText(v.access.Name) + "**  ·  Revision " + fmt.Sprint(v.guild.Revision), Purpose: "Viewer access is automatic. Server owners and Discord Administrators keep recovery access.", Color: render.Scope, Timestamp: router.now(), Sections: sections})
	return responder.CreateMessage(render.SafeMessage(embed, true))
}
