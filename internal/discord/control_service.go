package discord

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/j4v3l/SkyFeed/internal/storage"
)

const (
	challengeTTL = 2 * time.Minute
	dashboardTTL = 10 * time.Minute
	reviewTTL    = 3 * time.Minute
	approvalTTL  = time.Minute
)

type AdministrationOptions struct {
	GuildID      uint64
	Station      string
	Enabled      bool
	Writes       []string
	Roles        storage.RoleOwnership
	Ready        func() bool
	StationReady func() bool
	Logger       *slog.Logger
}

type reviewedChange struct {
	id, identity, server   string
	actor                  uint64
	revision               int64
	change                 ControlChange
	review                 ControlReview
	expires, approvedUntil time.Time
}

type controlSession struct {
	challenge, identity string
	actor               uint64
	expires             time.Time
	review              *reviewedChange
	preview             uint64
}

type privatePrompt struct {
	proof, kind, requestID, identity string
	actor                            uint64
	expires                          time.Time
	slash                            *reviewedChange
	generation                       uint64
}

// Administration is also the slash command settings service when the
// optional socket is disabled. Never hold mu across a Discord REST call.
type Administration struct {
	options    AdministrationOptions
	repo       storage.SettingsRepository
	directory  ControlDiscord
	router     *Router
	now        func() time.Time
	mu         sync.Mutex
	sessions   map[string]*controlSession
	prompts    map[string]privatePrompt
	attempts   []time.Time
	generation uint64
}

func NewAdministration(router *Router, repo storage.SettingsRepository, directory ControlDiscord, options AdministrationOptions) *Administration {
	a := &Administration{options: options, repo: repo, directory: directory, router: router, now: time.Now, sessions: make(map[string]*controlSession), prompts: make(map[string]privatePrompt)}
	router.administration = a
	return a
}

func (a *Administration) Disconnect() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.generation++
	clear(a.sessions)
	clear(a.prompts)
}

func (a *Administration) ready() bool {
	return a.options.GuildID != 0 && a.repo != nil && a.directory != nil && a.options.Ready != nil && a.options.Ready()
}

func (a *Administration) stationReady() bool {
	return a.options.Enabled && a.ready() && (a.options.StationReady == nil || a.options.StationReady())
}

func (a *Administration) pruneLocked(now time.Time) {
	for proof, s := range a.sessions {
		if !now.Before(s.expires) {
			delete(a.sessions, proof)
		} else if s.review != nil && !now.Before(s.review.expires) {
			s.review = nil
		}
	}
	for id, p := range a.prompts {
		if !now.Before(p.expires) {
			delete(a.prompts, id)
		}
	}
}

func (a *Administration) rateLimitedLocked(now time.Time) bool {
	a.attempts = slices.DeleteFunc(a.attempts, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
	if len(a.attempts) >= 20 {
		return true
	}
	a.attempts = append(a.attempts, now)
	return false
}

func controlError(err error) string {
	for _, safe := range []error{errBadRequest, errForbidden, errUnavailable, errLocked, errDestination, errDuplicateSchedule, errApproval, errExpired, errConflict} {
		if errors.Is(err, safe) {
			return safe.Error()
		}
	}
	switch {
	case errors.Is(err, storage.ErrRevision), errors.Is(err, storage.ErrReceipt):
		return "conflict"
	case errors.Is(err, storage.ErrWatchLimit):
		return "watchLimit"
	default:
		return "unavailable"
	}
}

func (a *Administration) audit(actor uint64, id, op, scope, fields, result string) {
	// Do not add request/response objects or error strings here. Interactions,
	// channel names, link codes and session proofs are private.
	if a.options.Logger != nil {
		a.options.Logger.Info("SkyFeed settings", "event", "server_settings", "guild", a.options.GuildID, "actor", actor, "request_id", id, "operation", op, "scope", scope, "fields", fields, "result", result)
	}
}

func (a *Administration) capabilities() ControlResponse {
	return ControlResponse{Version: ControlProtocol, Status: "ok", Ready: a.stationReady(), Sections: controlSections, Writes: a.options.Writes, Limits: managementLimits(), Ownership: map[string]string{
		"membership": "Discord", "permissions": "Discord", "bindings": "SkyFeed or Nix", "settings": "SkyFeed", "startup": "ADSB-NIX",
	}}
}

func (a *Administration) beginLink() (ControlResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.pruneLocked(now)
	if !a.stationReady() || a.rateLimitedLocked(now) || len(a.sessions) >= 32 {
		return ControlResponse{}, errUnavailable
	}
	proof := rand.Text()
	code := strings.ToUpper(rand.Text()[:16])
	s := &controlSession{challenge: code, expires: now.Add(challengeTTL)}
	a.sessions[proof] = s
	return ControlResponse{Version: ControlProtocol, Status: "pending", Ready: true, Station: a.options.Station, Challenge: code, Proof: proof, ExpiresAt: timestamp(s.expires)}, nil
}

func timestamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func (a *Administration) identity(ctx context.Context, actor uint64, full bool) (GuildAccess, error) {
	if !a.ready() {
		return GuildAccess{}, errUnavailable
	}
	access, err := a.directory.Inspect(ctx, a.options.GuildID, actor, full)
	if err != nil {
		return GuildAccess{}, err
	}
	if !access.valid(a.options.GuildID, actor, a.now()) {
		return GuildAccess{}, errForbidden
	}
	return access, nil
}

func (a *Administration) checked(ctx context.Context, actor uint64, full bool, section, identity string) (settingsView, error) {
	access, err := a.identity(ctx, actor, full)
	if err != nil {
		return settingsView{}, err
	}
	var v settingsView
	err = a.repo.ViewSettings(ctx, func(r storage.SettingsReader) error {
		v, err = loadSettings(ctx, r, access, a.options.Roles, section)
		if err == nil && identity != "" && access.fingerprint(v.roles) != identity {
			return errExpired
		}
		return err
	})
	return v, err
}

// Handle receives only the strict typed protocol, never a bot token, guild
// selector, station user ID or caller-supplied permission claim.
func (a *Administration) Handle(ctx context.Context, q ControlRequest) (out ControlResponse) {
	if q.Op == "capabilities" {
		return a.capabilities()
	}
	var actor uint64
	scope, fields := q.Section, ""
	id := q.RequestID
	if id == "" {
		id = rand.Text()
	}
	defer func() {
		result := out.Status
		if out.Error != "" {
			result = out.Error
		}
		a.audit(actor, id, q.Op, scope, fields, result)
	}()
	fail := func(err error) ControlResponse {
		return ControlResponse{Version: ControlProtocol, Status: "error", Error: controlError(err), Ready: a.stationReady()}
	}
	if !a.options.Enabled {
		return fail(errUnavailable)
	}
	if q.Op == "unlink" {
		a.mu.Lock()
		if s := a.sessions[q.Proof]; s != nil {
			actor = s.actor
		}
		delete(a.sessions, q.Proof)
		a.mu.Unlock()
		return ControlResponse{Version: ControlProtocol, Status: "unlinked", Ready: a.stationReady()}
	}
	if !a.stationReady() {
		a.Disconnect()
		return fail(errUnavailable)
	}
	if q.Op == "link" {
		linked, err := a.beginLink()
		if err != nil {
			return fail(err)
		}
		return linked
	}
	if q.Op == "permissions" {
		scope = "roles"
	}
	if q.Op == "preview" {
		if q.Change == nil {
			return fail(errBadRequest)
		}
		scope, fields = changeContracts[q.Change.Kind].section, q.Change.auditFields()
	}
	a.mu.Lock()
	a.pruneLocked(a.now())
	s := a.sessions[q.Proof]
	if s == nil {
		a.mu.Unlock()
		return fail(errExpired)
	}
	actor = s.actor
	if actor == 0 {
		expiry := s.expires
		a.mu.Unlock()
		if q.Op != "linkStatus" {
			return fail(errForbidden)
		}
		return ControlResponse{Version: ControlProtocol, Ready: true, Status: "pending", ExpiresAt: timestamp(expiry)}
	}
	identity := s.identity
	// A new preview supersedes any prior approval, including a failed preview.
	if q.Op == "preview" {
		s.review = nil
		s.preview++
	}
	version := s.preview
	a.mu.Unlock()
	full := q.Op != "linkStatus" && q.Op != "result" && q.Op != "cancel"
	access, err := a.identity(ctx, actor, full)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneLocked(a.now())
	if err != nil || !a.stationReady() || a.sessions[q.Proof] != s {
		delete(a.sessions, q.Proof)
		if err != nil {
			return fail(err)
		}
		return fail(errExpired)
	}
	if q.Op == "preview" && s.preview != version {
		return fail(errConflict)
	}
	if q.Op == "apply" || q.Op == "sendTest" || q.Op == "result" {
		rec, found, lookupErr := a.repo.Receipt(ctx, access.GuildID, actor, q.RequestID)
		if lookupErr != nil {
			return fail(lookupErr)
		}
		if found {
			scope, fields = rec.Scope, rec.Fields
			if q.Op != "result" && (rec.PriorRevision != q.Revision || (q.Op == "sendTest") != (rec.Result != "applied")) {
				return fail(errConflict)
			}
		} else if s.review != nil && q.RequestID == s.review.id {
			fields = s.review.change.auditFields()
			scope = changeContracts[s.review.change.Kind].section
		} else if q.Op != "result" {
			return fail(errExpired)
		}
		if err = a.checkIdentity(ctx, access, identity, authoritySection(scope, fields)); err != nil {
			delete(a.sessions, q.Proof)
			return fail(err)
		}
		if found {
			return receiptResponse(rec)
		}
		if q.Op == "result" {
			return ControlResponse{Version: ControlProtocol, Status: "unknown", Ready: true, RequestID: q.RequestID}
		}
		ticket := *s.review
		if !slices.Contains(a.options.Writes, scope) {
			return fail(errLocked)
		}
		if q.Revision != ticket.revision || q.Op == "sendTest" != ticket.review.Test {
			s.review = nil
			return fail(errConflict)
		}
		if ticket.review.Emergency != q.Emergency || ticket.review.Deletion != q.Deletion || ticket.review.Test != q.Confirm ||
			ticket.review.Discord && !a.now().Before(ticket.approvedUntil) {
			return fail(errApproval)
		}
		s.review = nil
		rec, send, err := a.commit(ctx, access, ticket, true)
		if err != nil {
			return fail(err)
		}
		if send != 0 {
			rec = a.deliverTestLocked(ctx, rec, send, ticket.change.Purpose)
		}
		return receiptResponse(rec)
	}
	out = ControlResponse{Version: ControlProtocol, Ready: true, Status: "ok", Station: a.options.Station, ExpiresAt: timestamp(s.expires)}
	err = a.repo.ViewSettings(ctx, func(r storage.SettingsReader) error {
		v, err := loadSettings(ctx, r, access, a.options.Roles, scope)
		if err != nil {
			return err
		}
		if access.fingerprint(v.roles) != identity {
			return errExpired
		}
		out.Server, out.Account, out.GuildID, out.MemberID = access.Name, access.Member.User.Username, decimal(access.GuildID), decimal(actor)
		out.Revision, out.ReadAt, out.Sections = v.guild.Revision, timestamp(a.now()), v.allowedSections()
		for _, name := range out.Sections {
			if slices.Contains(a.options.Writes, name) {
				out.Writes = append(out.Writes, name)
			}
		}
		switch q.Op {
		case "linkStatus":
			out.Status = "linked"
		case "cancel":
			if s.review != nil && s.review.id == q.RequestID {
				s.review = nil
			}
			out.Status = "cancelled"
		case "settings":
			return v.rows(ctx, r, q, &out)
		case "choices":
			return v.choices(q, &out)
		case "permissions":
			role, err := parseID(q.RoleID, false)
			if err != nil {
				return err
			}
			channel, err := parseID(q.ChannelID, false)
			if err != nil {
				return err
			}
			out.Findings, err = access.accessFindings(v.roles, role, channel)
			return err
		case "preview":
			if !slices.Contains(out.Writes, scope) {
				return errLocked
			}
			if v.guild.Revision != q.Revision {
				return errConflict
			}
			p, err := v.plan(ctx, r, *q.Change)
			if err != nil {
				return err
			}
			ticket := a.review(v, *q.Change, p)
			ticket.id = id
			s.review = &ticket
			review := ticket.review
			review.ExpiresAt = timestamp(ticket.expires)
			if p.watch != nil {
				review.Notes = append(slices.Clone(review.Notes), a.router.previewWatchCount(*p.watch))
			}
			out.Review, out.RequestID, out.Status = &review, ticket.id, "review"
		default:
			return errBadRequest
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errForbidden) || errors.Is(err, errExpired) {
			delete(a.sessions, q.Proof)
		}
		return fail(err)
	}
	return out
}

func (a *Administration) checkIdentity(ctx context.Context, access GuildAccess, identity, scope string) error {
	return a.repo.ViewSettings(ctx, func(r storage.SettingsReader) error {
		v, err := loadSettings(ctx, r, access, a.options.Roles, scope)
		if err != nil {
			return err
		}
		if access.fingerprint(v.roles) != identity {
			return errExpired
		}
		return nil
	})
}

func (a *Administration) review(v settingsView, c ControlChange, p settingPlan) reviewedChange {
	return reviewedChange{id: rand.Text(), identity: v.access.fingerprint(v.roles), server: v.access.Name, actor: v.access.actor(), revision: v.guild.Revision, change: c, review: p.review, expires: a.now().Add(reviewTTL)}
}

// Called under mu. SQLite checks the expected revision before the callback
// and writes the result receipt in the same transaction as the operation.
func (a *Administration) commit(ctx context.Context, access GuildAccess, ticket reviewedChange, station bool) (storage.Receipt, uint64, error) {
	c := ticket.change
	r := storage.Receipt{GuildID: access.GuildID, Actor: ticket.actor, RequestID: ticket.id, Scope: changeContracts[c.Kind].section, Fields: c.auditFields(), PriorRevision: ticket.revision, Result: "applied"}
	if ticket.review.Test {
		r.Result = "uncertain"
	}
	var channel uint64
	r, replayed, err := a.repo.CommitSettings(ctx, r, func(tx storage.SettingsTx) (int64, error) {
		if !a.ready() || !a.now().Before(ticket.expires) || ticket.actor != access.actor() || ticket.server != access.Name {
			return 0, errExpired
		}
		if station && (!a.stationReady() || (ticket.review.Discord && !a.now().Before(ticket.approvedUntil))) {
			return 0, errExpired
		}
		v, err := loadSettings(ctx, tx, access, a.options.Roles, authoritySection(r.Scope, r.Fields))
		if err != nil {
			return 0, err
		}
		if access.fingerprint(v.roles) != ticket.identity {
			return 0, errExpired
		}
		p, err := v.plan(ctx, tx, c)
		if err != nil {
			return 0, err
		}
		if !reflect.DeepEqual(ticket.review, p.review) {
			return 0, errConflict
		}
		if p.review.Test {
			channel = p.testChannel
			return 0, nil
		}
		if p.write == nil {
			return 0, errBadRequest
		}
		return p.write(tx)
	})
	if err != nil || replayed {
		return r, 0, err
	}
	if r.Scope == "watches" {
		a.router.requestRuleReload()
	}
	return r, channel, nil
}

// The durable, initially uncertain receipt reserves the send. Other
// requests may check that receipt while waiting on Discord.
func (a *Administration) deliverTestLocked(ctx context.Context, r storage.Receipt, id uint64, purpose string) storage.Receipt {
	a.mu.Unlock()
	defer a.mu.Lock()
	if a.ready() && a.directory.SendControlTest(ctx, id, purpose, r.RequestID) == nil && a.repo.MarkTestSent(ctx, r) == nil {
		r.Result = "sent"
	}
	return r
}

func receiptResponse(r storage.Receipt) ControlResponse {
	return ControlResponse{Version: ControlProtocol, Status: r.Result, Ready: true, Revision: r.Revision, RequestID: r.RequestID, ItemID: decimal(uint64(r.ItemID))}
}

// Pause and squawk controls are presented under Alerts but retain the
// stricter /settings permission, including on a receipt lookup.
func authoritySection(scope, fields string) string {
	if scope == "alerts" && (fields == "pause" || fields == "mutes") {
		return "defaults"
	}
	return scope
}

// Only fixed protocol names enter the journal. Never include a watch
// value, ID, channel name, role name or unvalidated client input.
func (c ControlChange) auditFields() string {
	switch c.Kind {
	case "channel", "test":
		if slices.Contains(channelPurposes, c.Purpose) {
			return c.Kind + "." + c.Purpose
		}
	case "role":
		if slices.Contains(roleTiers, c.Tier) {
			return "role." + c.Tier
		}
	case "alert":
		if slices.Contains(alertCategories, c.Category) {
			return "alert." + c.Category + ".enabled,destination,cooldown"
		}
	case "migration":
		return "migration.admin,operator,moderator"
	case "editSchedule":
		return "schedule.cadence,destination,enabled"
	case "editWatch":
		return "watch.rule,value,feeder,enabled"
	}
	if _, ok := changeContracts[c.Kind]; ok {
		return c.Kind
	}
	return "invalid"
}
