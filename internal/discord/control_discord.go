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

func (a *Administration) dashboardCommand(q CommandRequest, responder InteractionResponder) error {
	if q.GuildID != a.options.GuildID || q.UserID == 0 {
		return responder.CreateMessage(errorMessage("Run this command in the configured server."))
	}
	if q.Subcommand == "unlink" {
		a.mu.Lock()
		for proof, s := range a.sessions {
			if s.actor == q.UserID {
				delete(a.sessions, proof)
			}
		}
		for id, p := range a.prompts {
			if p.actor == q.UserID && p.kind != "slash" {
				delete(a.prompts, id)
			}
		}
		a.mu.Unlock()
		a.audit(q.UserID, rand.Text(), "unlink", "dashboard", "", "unlinked")
		return responder.CreateMessage(infoMessage("Station unlinked", "Your active links and pending approvals have been revoked."))
	}
	prompt, err := a.dashboardPrompt(q)
	if err != nil {
		a.audit(q.UserID, rand.Text(), "linkReview", "dashboard", "", controlError(err))
		return responder.CreateMessage(errorMessage("This request is unavailable. Check the server, code, your permissions and the expiry time on the station."))
	}
	return responder.CreateMessage(prompt)
}

func (a *Administration) dashboardPrompt(q CommandRequest) (d.MessageCreate, error) {
	if !a.stationReady() {
		return d.MessageCreate{}, errUnavailable
	}
	a.mu.Lock()
	now := a.now()
	a.pruneLocked(now)
	if a.rateLimitedLocked(now) {
		a.mu.Unlock()
		return d.MessageCreate{}, errUnavailable
	}
	code := strings.ToUpper(strings.TrimSpace(q.Strings["code"]))
	id := q.Strings["request"]
	var proof string
	var ticket *reviewedChange
	for key, s := range a.sessions {
		switch q.Subcommand {
		case "link":
			if len(code) == 16 && s.challenge == code && s.actor == 0 {
				proof = key
				s.challenge = ""
			}
		case "approve":
			if s.actor == q.UserID && s.review != nil && s.review.id == id && s.review.review.Discord {
				proof = key
				ticket = s.review
			}
		}
	}
	a.mu.Unlock()
	if proof == "" {
		return d.MessageCreate{}, errExpired
	}
	scope, identity := "", ""
	if ticket != nil {
		scope, identity = "roles", ticket.identity
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, err := a.checked(ctx, q.UserID, false, scope, identity)
	if err != nil {
		a.revokeSession(proof)
		return d.MessageCreate{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneLocked(a.now())
	s := a.sessions[proof]
	if s == nil || !a.stationReady() || (ticket != nil && (s.review != ticket || ticket.revision != v.guild.Revision || !v.canManageRoles())) {
		return d.MessageCreate{}, errExpired
	}
	p := privatePrompt{kind: q.Subcommand, actor: q.UserID, proof: proof, identity: v.access.fingerprint(v.roles), expires: a.now().Add(approvalTTL)}
	if ticket != nil {
		p.requestID = ticket.id
	}
	return a.promptLocked(v, p, ticket)
}

func (a *Administration) promptLocked(v settingsView, p privatePrompt, ticket *reviewedChange) (d.MessageCreate, error) {
	if len(a.prompts) >= 128 {
		return d.MessageCreate{}, errUnavailable
	}
	title, label := "Link station dashboard", "Link this account"
	lines := []string{
		"**Server**  " + render.PlainText(v.access.Name) + "  ·  " + decimal(v.access.GuildID),
		"**Account**  " + render.PlainText(v.access.Member.User.Username) + "  ·  " + decimal(p.actor),
	}
	if p.kind != "slash" {
		lines = append(lines, "**Station**  "+render.PlainText(a.options.Station))
	}
	if ticket == nil {
		lines = append(lines, "Only confirm a link you started. This signed-in station session will use your Discord access for up to 10 minutes. Use `/settings dashboard unlink` to revoke it.")
	} else {
		title, label = ticket.review.Title, "Confirm change"
		if p.kind == "approve" {
			label = "Approve this review"
		}
		if ticket.review.Test {
			label = "Send one test"
		}
		lines = append(lines, fmt.Sprintf("**Revision**  %d  ·  %s", ticket.revision, render.InlineCode(ticket.id)))
		for _, diff := range ticket.review.Changes {
			lines = append(lines, "**"+render.PlainText(diff.Field)+"**  "+render.PlainText(diff.Before)+" → "+render.PlainText(diff.After))
		}
		for _, note := range ticket.review.Notes {
			lines = append(lines, render.PlainText(note))
		}
		if ticket.review.Deletion {
			lines = append(lines, "This will remove the saved item.")
		}
		if p.kind == "approve" {
			lines = append(lines, "Approval lasts 60 seconds. Apply this exact review on the station to save it.")
		}
	}
	body := strings.Join(lines, "\n")
	if len([]rune(body)) > 3800 {
		return d.MessageCreate{}, errBadRequest
	}
	id := rand.Text()
	confirm, _ := CustomID(id, "control-confirm")
	cancel, _ := CustomID(id, "control-cancel")
	p.generation = a.generation
	a.prompts[id] = p
	message := render.SafeMessage(render.InfoMarkup(render.PlainText(title), body, a.now()), true)
	if ticket != nil {
		return message.AddActionRow(d.NewDangerButton(label, confirm), d.NewSecondaryButton("Cancel", cancel)), nil
	}
	return message.AddActionRow(d.NewPrimaryButton(label, confirm), d.NewSecondaryButton("Cancel", cancel)), nil
}

func (a *Administration) confirmPrivate(q ComponentRequest, id string, approve bool, responder InteractionResponder) error {
	a.mu.Lock()
	a.pruneLocked(a.now())
	p, ok := a.prompts[id]
	if !ok || p.actor != q.UserID || q.GuildID != a.options.GuildID {
		a.mu.Unlock()
		return responder.CreateMessage(errorMessage("This private approval is invalid or has expired."))
	}
	delete(a.prompts, id)
	if !approve {
		if p.kind == "link" {
			delete(a.sessions, p.proof)
		}
		if s := a.sessions[p.proof]; s != nil && s.review != nil && s.review.id == p.requestID {
			s.review = nil
		}
		a.mu.Unlock()
		return responder.CreateMessage(infoMessage("Cancelled", "Nothing was applied or sent."))
	}
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	message, err := a.approve(ctx, p)
	status := "confirmed"
	if err != nil {
		message = errorMessage(controlMessage(err))
		status = controlError(err)
	}
	a.audit(q.UserID, id, p.kind, "privateConfirmation", "", status)
	return responder.CreateMessage(message)
}

func (a *Administration) revokeSession(proof string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, proof)
}

func (a *Administration) approve(ctx context.Context, p privatePrompt) (d.MessageCreate, error) {
	scope := ""
	if p.kind == "approve" {
		scope = "roles"
	}
	if p.slash != nil {
		scope = changeContracts[p.slash.change.Kind].section
	}
	v, err := a.checked(ctx, p.actor, p.kind == "slash", scope, p.identity)
	if err != nil {
		if p.proof != "" {
			a.revokeSession(p.proof)
		}
		return d.MessageCreate{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.pruneLocked(now)
	if p.generation != a.generation || !a.ready() || (p.slash == nil && !a.stationReady()) || !now.Before(p.expires) {
		return d.MessageCreate{}, errExpired
	}
	if p.slash != nil {
		r, send, err := a.commit(ctx, v.access, *p.slash, false)
		if err != nil {
			return d.MessageCreate{}, err
		}
		if send != 0 {
			r = a.deliverTestLocked(ctx, r, send, p.slash.change.Purpose)
		}
		a.audit(r.Actor, r.RequestID, "discord", r.Scope, r.Fields, r.Result)
		return slashReceipt(r), nil
	}
	s := a.sessions[p.proof]
	if s == nil {
		return d.MessageCreate{}, errExpired
	}
	if p.kind == "link" && s.actor == 0 {
		s.actor, s.identity, s.expires = p.actor, p.identity, now.Add(dashboardTTL)
		return infoMessage("Station linked", "Return to "+render.PlainText(a.options.Station)+". Use `/settings dashboard unlink` to end this session immediately."), nil
	}
	if p.kind == "approve" && s.actor == p.actor && s.identity == p.identity && s.review != nil && s.review.id == p.requestID && s.review.revision == v.guild.Revision && s.review.review.Discord && v.canManageRoles() {
		s.review.approvedUntil = now.Add(approvalTTL)
		return infoMessage("Review approved", "Apply this exact change on the station within 60 seconds. Nothing has been saved yet."), nil
	}
	return d.MessageCreate{}, errExpired
}

func slashReceipt(r storage.Receipt) d.MessageCreate {
	switch r.Result {
	case "sent":
		return infoMessage("Test sent", "Discord accepted one test with mentions disabled.")
	case "uncertain":
		return infoMessage("Delivery uncertain", "Check the selected Discord channel. SkyFeed will not send this test again.")
	default:
		return infoMessage("Server settings updated", fmt.Sprintf("Confirmed in Discord and saved at revision %d.", r.Revision))
	}
}
