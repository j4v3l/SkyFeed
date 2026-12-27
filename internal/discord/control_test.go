package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	d "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

type fakeControl struct {
	access    GuildAccess
	offline   atomic.Bool
	sends     atomic.Int32
	uncertain bool
}

func (f *fakeControl) Inspect(_ context.Context, guild, user uint64, _ bool) (GuildAccess, error) {
	if f.offline.Load() || f.access.GuildID != guild || user != f.access.actor() {
		return GuildAccess{}, errUnavailable
	}
	return f.access, nil
}
func (f *fakeControl) SendControlTest(_ context.Context, id uint64, purpose, key string) error {
	if id == 0 || purpose == "" || key == "" {
		return errors.New("incomplete test")
	}
	f.sends.Add(1)
	if f.uncertain {
		return errors.New("fake discord request timeout")
	}
	return nil
}

func fakeTextChannel(t *testing.T, id uint64, name, overwrites string) d.GuildTextChannel {
	t.Helper()
	var ch d.GuildTextChannel
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"type":0,"id":"%d","guild_id":"42","name":"%s","permission_overwrites":%s}`, id, name, overwrites)), &ch); err != nil {
		t.Fatal(err)
	}
	return ch
}

func testControl(t *testing.T, router *Router, repo storage.SettingsRepository) *fakeControl {
	t.Helper()
	fake := &fakeControl{access: GuildAccess{
		GuildID: 42, OwnerID: 7, Name: "Test Flight Club",
		Member: d.Member{User: d.User{ID: 7, Username: "controller"}, RoleIDs: []snowflake.ID{88, 99}},
		Bot:    d.Member{User: d.User{ID: 9, Username: "skyfeed", Bot: true}, RoleIDs: []snowflake.ID{44}},
		Roles: []d.Role{
			{ID: 42, Name: "@everyone", Permissions: d.PermissionViewChannel | d.PermissionUseApplicationCommands},
			{ID: 44, Name: "App", Managed: true, Position: 7, Permissions: d.PermissionSendMessages | d.PermissionEmbedLinks | d.PermissionReadMessageHistory},
			{ID: 88, Name: "Tower", Position: 6, Permissions: d.PermissionManageGuild | d.PermissionManageRoles},
			{ID: 99, Name: "Dispatch", Position: 2, Permissions: d.PermissionManageGuild},
			{ID: 33, Name: "Crew", Position: 1},
		},
		Channels: []d.GuildChannel{fakeTextChannel(t, 99, "operations", "[]"), fakeTextChannel(t, 101, "aircraft", "[]"), fakeTextChannel(t, 102, "restricted", `[{"id":"9","type":1,"allow":"0","deny":"16384"}]`)},
	}}
	NewAdministration(router, repo, fake, AdministrationOptions{GuildID: 42, Enabled: true, Station: "Station A", Writes: controlSections, Ready: func() bool { return !fake.offline.Load() }})
	return fake
}

func approveInteraction(t *testing.T, router *Router, user uint64, rec *responseRecorder) string {
	t.Helper()
	if len(rec.created) != 1 || rec.created[0].Flags&d.MessageFlagEphemeral == 0 {
		t.Fatal("approval did not use a private response")
	}
	data, err := json.Marshal(rec.created[0].Components)
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Components []struct {
			ID string `json:"custom_id"`
		} `json:"components"`
	}
	if err = json.Unmarshal(data, &rows); err != nil || len(rows) == 0 || len(rows[0].Components) == 0 {
		t.Fatalf("missing confirmation: %+v %v", rec.created[0].Embeds, err)
	}
	id := rows[0].Components[0].ID
	response := &responseRecorder{}
	if err = router.HandleComponent(ComponentRequest{CustomID: id, GuildID: 42, UserID: user, ChannelID: 9}, response); err != nil {
		t.Fatal(err)
	}
	if len(response.created) != 1 || response.created[0].Flags&d.MessageFlagEphemeral == 0 || strings.Contains(response.created[0].Embeds[0].Title, "Error") {
		t.Fatalf("approval failed %#v", response.created)
	}
	return id
}

func controlFixture(t *testing.T) (*Administration, *fakeControl, *sqlite.Store) {
	t.Helper()
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.EnsureGuild(t.Context(), 42); err != nil {
		t.Fatal(err)
	}
	if err = db.UpsertRoleBinding(t.Context(), storage.RoleBinding{GuildID: 42, Tier: "admin", RoleID: 88}); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(snapshotStub{testSnapshot(time.Now())}, NewSessionManager(100, 10, time.Minute), 42, time.Now())
	router.SetRepository(db)
	f := testControl(t, router, db)
	return router.administration, f, db
}

func linkControl(t *testing.T, a *Administration) string {
	t.Helper()
	pending := a.Handle(t.Context(), ControlRequest{Op: "link"})
	if pending.Status != "pending" || pending.Proof == "" || pending.Challenge == "" {
		t.Fatal("no challenge")
	}
	q := CommandRequest{GuildID: 42, Name: "settings", Group: "dashboard", Subcommand: "link", UserID: 7, Strings: map[string]string{"code": pending.Challenge}}
	rec := &responseRecorder{}
	if err := a.router.HandleCommand(q, rec); err != nil {
		t.Fatal(err)
	}
	if res := a.Handle(t.Context(), ControlRequest{Op: "linkStatus", Proof: pending.Proof}); res.Status != "pending" {
		t.Fatal("linked without approval")
	}
	if _, err := a.dashboardPrompt(q); err == nil {
		t.Fatal("reused one-time challenge")
	}
	approveInteraction(t, a.router, 7, rec)
	if res := a.Handle(t.Context(), ControlRequest{Op: "linkStatus", Proof: pending.Proof}); res.Status != "linked" || res.MemberID != "7" || res.GuildID != "42" {
		t.Fatal("link failed", res)
	}
	return pending.Proof
}
func TestControlReviewAndDelivery(t *testing.T) {
	a, f, db := controlFixture(t)
	ctx := t.Context()
	caps := a.Handle(ctx, ControlRequest{Op: "capabilities"})
	if !caps.Ready || caps.Limits.CooldownMin != 0 || caps.GuildID != "" || caps.Account != "" || caps.Station != "" {
		t.Fatal("capabilities disclosed server data")
	}
	key := linkControl(t, a)
	call := func(q ControlRequest) ControlResponse { q.Proof = key; return a.Handle(ctx, q) }
	channels := call(ControlRequest{Op: "settings", Section: "channels"})
	if len(channels.Items) != 8 || channels.Revision < 1 || channels.Server == "" {
		t.Fatal(channels)
	}
	draft := ControlChange{Kind: "channel", Purpose: "interesting", ChannelID: "101"}
	preview := call(ControlRequest{Op: "preview", Revision: channels.Revision, Change: &draft})
	if preview.Status != "review" || preview.Review.Test || !strings.Contains(preview.Review.Changes[0].After, "aircraft") {
		t.Fatal(preview)
	}
	rows, _ := db.ChannelBindings(ctx, 42)
	if len(rows) != 0 || f.sends.Load() != 0 {
		t.Fatal("preview had side effects")
	}
	apply := ControlRequest{Op: "apply", Revision: preview.Revision, RequestID: preview.RequestID}
	first := call(apply)
	if first.Status != "applied" || first.Revision <= preview.Revision || f.sends.Load() != 0 {
		t.Fatal("invalid save", first)
	}
	if again := call(apply); again.Revision != first.Revision || again.Status != "applied" {
		t.Fatal("retry", again)
	}
	confirmed := call(ControlRequest{Op: "settings", Section: "channels"})
	if confirmed.Revision != first.Revision || confirmed.Items[3].Value != "101" || !confirmed.Items[3].CanTest {
		t.Fatal(confirmed)
	}
	draft.Kind = "test"
	test := call(ControlRequest{Op: "preview", Revision: first.Revision, Change: &draft})
	if test.Review == nil || !test.Review.Test || f.sends.Load() != 0 {
		t.Fatal(test)
	}
	send := ControlRequest{Op: "sendTest", RequestID: test.RequestID, Revision: test.Revision}
	if call(send).Error != "approval" || f.sends.Load() != 0 {
		t.Fatal("unconfirmed send")
	}
	send.Confirm = true
	f.uncertain = true
	initial, retry := call(send), call(send)
	if initial.Status != "uncertain" || retry.Status != "uncertain" || f.sends.Load() != 1 {
		t.Fatal("retried an uncertain delivery")
	}
	if got := call(ControlRequest{Op: "result", RequestID: test.RequestID}); got.Status != "uncertain" {
		t.Fatal(got)
	}
	if got := call(ControlRequest{Op: "unlink"}); got.Status != "unlinked" {
		t.Fatal(got)
	}
	if got := call(ControlRequest{Op: "settings", Section: "channels"}); got.Error != "expired" {
		t.Fatal(got)
	}
}

func TestControlRechecksPermissionsAndRevision(t *testing.T) {
	for _, condition := range []string{"member", "role", "channel", "revision", "deleted", "disconnect", "expired", "ownership"} {
		t.Run(condition, func(t *testing.T) {
			a, f, db := controlFixture(t)
			f.access.OwnerID = 123
			now := time.Now()
			a.now = func() time.Time { return now }
			key := linkControl(t, a)
			call := func(q ControlRequest) ControlResponse { q.Proof = key; return a.Handle(t.Context(), q) }
			section := call(ControlRequest{Op: "settings", Section: "channels"})
			preview := call(ControlRequest{Op: "preview", Revision: section.Revision, Change: &ControlChange{Kind: "channel", Purpose: "alerts", ChannelID: "101"}})
			if preview.Status != "review" {
				t.Fatal(preview)
			}
			switch condition {
			case "member":
				f.access.Member.User.ID = 8
			case "role":
				f.access.Member.RoleIDs = []snowflake.ID{99}
			case "channel":
				f.access.Channels[1] = fakeTextChannel(t, 101, "aircraft", `[{"id":"9","type":1,"deny":"16384","allow":"0"}]`)
			case "deleted":
				f.access.Channels = f.access.Channels[:1]
			case "revision":
				if err := a.router.HandleCommand(CommandRequest{Name: "settings", Subcommand: "units", ManageGuild: true, RoleIDs: []uint64{88}, GuildID: 42, UserID: 7, Strings: map[string]string{"system": "metric"}}, &responseRecorder{}); err != nil {
					t.Fatal(err)
				}
			case "disconnect":
				a.Disconnect()
			case "expired":
				now = now.Add(11 * time.Minute)
			case "ownership":
				a.options.Writes = nil
			}
			result := call(ControlRequest{Op: "apply", Revision: preview.Revision, RequestID: preview.RequestID})
			if result.Error == "" || condition == "revision" && result.Error != "conflict" {
				t.Fatal("stale review accepted", result)
			}
			rows, err := db.ChannelBindings(t.Context(), 42)
			if err != nil || len(rows) != 0 {
				t.Fatal("unsafe update", rows, err)
			}
		})
	}
}

func TestControlPrivateApprovals(t *testing.T) {
	a, _, db := controlFixture(t)
	key := linkControl(t, a)
	call := func(q ControlRequest) ControlResponse { q.Proof = key; return a.Handle(t.Context(), q) }
	roles := call(ControlRequest{Op: "settings", Section: "roles"})
	next := func(id string) ControlResponse {
		return call(ControlRequest{Op: "preview", Revision: roles.Revision, Change: &ControlChange{Kind: "role", Tier: "operator", RoleID: id}})
	}
	for _, id := range []string{"44", "42", "999", "-1", "01"} {
		if got := next(id); got.Error == "" {
			t.Fatal("invalid role accepted", id)
		}
	}
	confirm := func(id string) {
		q := CommandRequest{GuildID: 42, Name: "settings", Group: "dashboard", Subcommand: "approve", UserID: 7, Strings: map[string]string{"request": id}}
		rec := &responseRecorder{}
		if err := a.router.HandleCommand(q, rec); err != nil {
			t.Fatal(err)
		}
		approveInteraction(t, a.router, 7, rec)
	}
	review := next("33")
	if review.Review == nil || !review.Review.Discord {
		t.Fatal(review)
	}
	apply := ControlRequest{Op: "apply", Revision: review.Revision, RequestID: review.RequestID}
	if call(apply).Error != "approval" {
		t.Fatal("accepted without approval")
	}
	confirm(review.RequestID)
	replacement := next("99")
	if call(apply).Error == "" {
		t.Fatal("approved changed request")
	}
	apply.RequestID = replacement.RequestID
	if call(apply).Error != "approval" {
		t.Fatal("approval transferred")
	}
	confirm(replacement.RequestID)
	if got := call(apply); got.Status != "applied" {
		t.Fatal(got)
	}
	saved, _ := db.RoleBindings(t.Context(), 42)
	if storage.Roles(saved).Operator != 99 {
		t.Fatal(saved)
	}
	a.options.Roles.Pins.Operator = 99
	if got := call(ControlRequest{Op: "preview", Revision: roles.Revision + 1, Change: &ControlChange{Kind: "role", Tier: "operator", RoleID: "33"}}); got.Error != "managed" {
		t.Fatal(got)
	}
	rec := &responseRecorder{}
	if err := a.router.HandleCommand(CommandRequest{Name: "settings", Group: "roles", Subcommand: "remove", UserID: 7, GuildID: 42, Administrator: true, Strings: map[string]string{"tier": "operator"}}, rec); err != nil || !strings.Contains(rec.created[0].Embeds[0].Description, "Managed by Nix") {
		t.Fatal("slash bypassed ownership")
	}
}

func TestControlProtocolRejectsInvalidFields(t *testing.T) {
	const proof = "abcdefghijklmnop"
	for _, body := range []string{
		`{"op":"capabilities","guildId":"7"}`, `{"op":"settings","op":"link"}`, `{"Op":"link"}`, `{"op":"link"}{}`, `{"op":"link","proof":null}`,
		`{"op":"settings","proof":"` + proof + `","section":"personal"}`,
		`{"op":"preview","proof":"` + proof + `","revision":1,"change":{"kind":"alert","category":"watch","cooldown":0,"channelId":""}}`,
		`{"op":"preview","proof":"` + proof + `","revision":1,"change":{"kind":"channel","purpose":"live","channelId":123}}`,
		`{"op":"preview","proof":"` + proof + `","revision":1,"change":{"kind":"role","tier":"operator","roleId":"5","send":true}}`,
	} {
		if _, err := DecodeControlRequest([]byte(body)); err == nil {
			t.Fatal("accepted invalid request", body)
		}
	}
	if _, err := DecodeControlRequest([]byte(`{"op":"preview","proof":"` + proof + `","revision":2,"change":{"kind":"channel","purpose":"live","channelId":"123456789012345678"}}`)); err != nil {
		t.Fatal(err)
	}
}

func TestControlVisibleChannelsAndEmergencyPolicy(t *testing.T) {
	a, f, db := controlFixture(t)
	f.access.OwnerID = 123
	ctx := t.Context()
	f.access.Channels = append(f.access.Channels, fakeTextChannel(t, 105, "private-flight-ops", `[{"id":"7","type":1,"deny":"1024","allow":"0"}]`))
	if err := db.UpsertChannelBinding(ctx, storage.ChannelBinding{GuildID: 42, Purpose: "admin", ChannelID: 105}); err != nil {
		t.Fatal(err)
	}
	proof := linkControl(t, a)
	call := func(q ControlRequest) ControlResponse { q.Proof = proof; return a.Handle(ctx, q) }
	channels := call(ControlRequest{Op: "settings", Section: "channels"})
	choices := call(ControlRequest{Op: "choices", Section: "channels", List: "channels"})
	if len(choices.Choices) != 3 || !choices.Choices[2].Disabled || !strings.Contains(choices.Choices[2].Detail, "Embed Links") {
		t.Fatal(choices.Choices)
	}
	raw, err := json.Marshal(channels)
	if err != nil || strings.Contains(string(raw), "private-flight-ops") || strings.Contains(string(raw), `"105"`) {
		t.Fatal("invisible destination disclosed")
	}
	review := func(c ControlChange) ControlResponse {
		return call(ControlRequest{Op: "preview", Revision: channels.Revision, Change: &c})
	}
	for _, id := range []string{"105", "102", "1008"} {
		if outcome := review(ControlChange{Kind: "channel", Purpose: "interesting", ChannelID: id}); outcome.Error != "destination" {
			t.Fatal(outcome)
		}
	}
	change := func(c ControlChange, emergency bool) {
		t.Helper()
		result := review(c)
		if result.Review == nil || result.Review.Emergency != emergency {
			t.Fatal(result)
		}
		req := ControlRequest{Op: "apply", RequestID: result.RequestID, Revision: result.Revision}
		if emergency {
			if call(req).Error != "approval" {
				t.Fatal("emergency update applied without separate warning")
			}
			req.Emergency = true
		}
		receipt := call(req)
		if receipt.Status != "applied" {
			t.Fatal(receipt)
		}
		channels.Revision = receipt.Revision
	}
	change(ControlChange{Kind: "channel", Purpose: "emergencies", ChannelID: "99"}, true)
	change(ControlChange{Kind: "alert", Category: "emergency", ChannelID: "101", Enabled: true}, true)
	change(ControlChange{Kind: "pause", Enabled: true}, false)
	change(ControlChange{Kind: "mutes", Value: "7700,7600"}, false)
	policy, err := resolveAlertPolicy(ctx, db, domain.Alert{GuildID: 42, Type: domain.RuleSquawk, Squawk: "7700", Priority: domain.AlertEmergency})
	if err != nil || policy.suppressed() || policy.destination != 101 || policy.cooldown != 0 {
		t.Fatal("incorrect emergency policy", policy, err)
	}
	override := review(ControlChange{Kind: "channel", Purpose: "emergencies", ChannelID: "101"})
	if override.Review == nil || !strings.Contains(strings.Join(override.Review.Notes, " "), "override → #aircraft") {
		t.Fatal(override.Review)
	}
	change(ControlChange{Kind: "alert", Category: "emergency", Enabled: false}, true)
	policy, err = resolveAlertPolicy(ctx, db, domain.Alert{GuildID: 42, Priority: domain.AlertEmergency})
	if err != nil || !policy.disabled || f.sends.Load() != 0 {
		t.Fatal("unexpected delivery", err)
	}
}

func TestControlOnlyReturnsServerWatchesAndChecksItemID(t *testing.T) {
	a, f, db := controlFixture(t)
	var log bytes.Buffer
	a.options.Logger = slog.New(slog.NewJSONHandler(&log, nil))
	ctx := t.Context()
	draft := domain.WatchRule{GuildID: 42, UserID: 7, FeederScope: domain.FeederAll, Enabled: true, Type: domain.RuleCallsign, Value: "PRIVATE", Cooldown: time.Minute, MinimumObservations: 2}
	private, err := db.CreateWatchRule(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	draft.ServerScope = true
	for i := range controlPageSize + 1 {
		draft.Value = fmt.Sprintf("DEMO%02d", i)
		if _, err = db.CreateWatchRule(ctx, draft); err != nil {
			t.Fatal(err)
		}
	}
	proof := linkControl(t, a)
	call := func(q ControlRequest) ControlResponse { q.Proof = proof; return a.Handle(ctx, q) }
	list := call(ControlRequest{Op: "settings", Section: "watches", ItemID: decimal(uint64(private.ID))})
	if len(list.Items) != controlPageSize || !list.More || list.Item != nil {
		t.Fatal("private watch or page boundary", list.Error)
	}
	data, err := json.Marshal(list)
	if err != nil || strings.Contains(string(data), "PRIVATE") || strings.Contains(string(data), "quiet") {
		t.Fatal("disclosed personal settings")
	}
	for _, kind := range []string{"watchState", "removeWatch"} {
		change := ControlChange{Kind: kind, ID: decimal(uint64(private.ID))}
		if call(ControlRequest{Op: "preview", Revision: list.Revision, Change: &change}).Error != "invalid" {
			t.Fatal("station touched a member watch")
		}
	}
	change := ControlChange{Kind: "watch", Rule: "callsign", Value: "TESTLOG", Feeder: "all"}
	review := call(ControlRequest{Op: "preview", Revision: list.Revision, Change: &change})
	if review.Review == nil || len(review.Review.Notes) < 2 {
		t.Fatal(review)
	}
	req := ControlRequest{Op: "apply", Revision: list.Revision, RequestID: review.RequestID}
	receipt := call(req)
	if receipt.ItemID == "" || call(req).ItemID != receipt.ItemID {
		t.Fatal(receipt)
	}
	read := call(ControlRequest{Op: "settings", Section: "watches", ItemID: receipt.ItemID})
	if read.Item == nil || read.Item.Display != "TESTLOG" || read.Item.Value != "all" || read.Revision != receipt.Revision || !read.More || f.sends.Load() != 0 {
		t.Fatal("record readback failed")
	}
	if strings.Contains(log.String(), proof) || strings.Contains(log.String(), "TESTLOG") || !strings.Contains(log.String(), review.RequestID) || !strings.Contains(log.String(), `"fields":"watch"`) {
		t.Fatal("unexpected audit projection")
	}
}

type duringAuthorization struct {
	ControlDiscord
	onRead func()
}

func (d duringAuthorization) Inspect(ctx context.Context, guild, user uint64, full bool) (GuildAccess, error) {
	access, err := d.ControlDiscord.Inspect(ctx, guild, user, full)
	d.onRead()
	return access, err
}

func TestDisconnectDuringPrivateConfirmation(t *testing.T) {
	a, f, db := controlFixture(t)
	ctx := t.Context()
	q := CommandRequest{GuildID: 42, UserID: 7, Name: "settings", Subcommand: "channels", ManageGuild: true}
	if _, err := a.commandChange(ctx, q, ControlChange{Kind: "channel", Purpose: "emergencies", ChannelID: "101"}); err != nil {
		t.Fatal(err)
	}
	if len(a.prompts) != 1 {
		t.Fatal("expected a private prompt")
	}
	a.directory = duringAuthorization{ControlDiscord: f, onRead: a.Disconnect}
	for id := range a.prompts {
		rec := &responseRecorder{}
		if err := a.confirmPrivate(ComponentRequest{GuildID: 42, UserID: 7}, id, true, rec); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rec.created[0].Embeds[0].Description, "expired") {
			t.Fatal("prompt survived a disconnect")
		}
	}
	if bindings, err := db.ChannelBindings(ctx, 42); err != nil || len(bindings) != 0 {
		t.Fatal("disconnected approval wrote a setting")
	}
}

func TestOnlyNewestConcurrentPreviewCanBeApplied(t *testing.T) {
	a, f, db := controlFixture(t)
	ctx := t.Context()
	key := linkControl(t, a)
	guild, err := db.GuildSettings(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	paused, resume := make(chan struct{}), make(chan struct{})
	first := atomic.Bool{}
	a.directory = duringAuthorization{ControlDiscord: f, onRead: func() {
		if first.CompareAndSwap(false, true) {
			close(paused)
			<-resume
		}
	}}
	review := func(value string) ControlResponse {
		return a.Handle(ctx, ControlRequest{Op: "preview", Proof: key, Revision: guild.Revision, Change: &ControlChange{Kind: "units", Value: value}})
	}
	slow := make(chan ControlResponse, 1)
	go func() { slow <- review("aviation") }()
	<-paused
	newest := review("metric")
	close(resume)
	if (<-slow).Error != "conflict" || newest.Status != "review" {
		t.Fatal("older reply replaced the current draft")
	}
	apply := ControlRequest{Op: "apply", Proof: key, Revision: guild.Revision, RequestID: newest.RequestID}
	receipts := make(chan ControlResponse, 4)
	for range cap(receipts) {
		go func() { receipts <- a.Handle(ctx, apply) }()
	}
	for range cap(receipts) {
		r := <-receipts
		if r.Status != "applied" || r.Revision != guild.Revision+1 {
			t.Fatal("non-idempotent apply", r)
		}
	}
}

func TestRoleLossInvalidatesLinkDuringApproval(t *testing.T) {
	a, f, db := controlFixture(t)
	f.access.OwnerID = 10
	ctx := t.Context()
	key := linkControl(t, a)
	guild, err := db.GuildSettings(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	p := a.Handle(ctx, ControlRequest{Op: "preview", Proof: key, Revision: guild.Revision, Change: &ControlChange{Kind: "role", Tier: "operator", RoleID: "33"}})
	if p.Review == nil || !p.Review.Discord {
		t.Fatal(p)
	}
	f.access.Member.RoleIDs = []snowflake.ID{99}
	_, err = a.dashboardPrompt(CommandRequest{Subcommand: "approve", UserID: 7, Strings: map[string]string{"request": p.RequestID}})
	if err == nil {
		t.Fatal("confirmed with revoked membership")
	}
	f.access.Member.RoleIDs = []snowflake.ID{88, 99}
	if got := a.Handle(ctx, ControlRequest{Op: "linkStatus", Proof: key}); got.Error != "expired" {
		t.Fatal("stale link was reactivated")
	}
}

func TestDuplicateDestinationLabelsStayDistinctAfterFiltering(t *testing.T) {
	a, f, _ := controlFixture(t)
	f.access.OwnerID = 123
	f.access.Channels = append(f.access.Channels,
		fakeTextChannel(t, 104, "aircraft", "[]"),
		fakeTextChannel(t, 105, "operations", `[{"id":"7","type":1,"deny":"1024","allow":"0"}]`))
	proof := linkControl(t, a)
	for search, label := range map[string]string{"104": "#aircraft · 104", "101": "#aircraft · 101", "operations": "#operations"} {
		res := a.Handle(t.Context(), ControlRequest{Op: "choices", Proof: proof, Section: "channels", List: "channels", Search: search})
		if len(res.Choices) != 1 || res.Choices[0].Label != label {
			t.Errorf("search %s got %+v", search, res.Choices)
		}
	}
}

func TestControlEditExistingScheduleAndWatch(t *testing.T) {
	a, _, db := controlFixture(t)
	ctx := t.Context()
	proof := linkControl(t, a)
	preview := func(c ControlChange, want string) ControlResponse {
		t.Helper()
		before, err := db.GuildSettings(ctx, 42)
		if err != nil {
			t.Fatal(err)
		}
		p := a.Handle(ctx, ControlRequest{Op: "preview", Proof: proof, Revision: before.Revision, Change: &c})
		if p.Error != want || (want == "" && p.Review == nil) {
			t.Fatalf("%s: %s (want %q)", c.Kind, p.Error, want)
		}
		return p
	}
	apply := func(p ControlResponse, id int64) {
		t.Helper()
		q := ControlRequest{Op: "apply", Proof: proof, Revision: p.Revision, RequestID: p.RequestID}
		r := a.Handle(ctx, q)
		if r.Status != "applied" || r.Revision != p.Revision+1 || r.ItemID != decimal(uint64(id)) {
			t.Fatalf("receipt %s/%s revision %d, ID %q", r.Status, r.Error, r.Revision, r.ItemID)
		}
		if again := a.Handle(ctx, q); again.Revision != r.Revision || again.ItemID != r.ItemID || again.Status != r.Status {
			t.Fatal("edit replay changed the response")
		}
	}
	schedule, err := db.UpsertReportSchedule(ctx, storage.ReportSchedule{GuildID: 42, Cadence: "daily", Destination: 99, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.UpsertReportSchedule(ctx, storage.ReportSchedule{GuildID: 42, Cadence: "weekly", Destination: 101, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	dest := ControlChange{Kind: "editSchedule", ID: decimal(uint64(schedule.ID)), Cadence: "weekly", ChannelID: "101", Enabled: true}
	preview(dest, "duplicateSchedule")
	dest.ChannelID = "102"
	preview(dest, "destination")
	dest.Cadence, dest.ChannelID = "daily", "101"
	review := preview(dest, "")
	when := time.Now().UTC().Truncate(time.Second)
	if err = db.MarkReportScheduleRun(ctx, schedule.ID, 42, when); err != nil {
		t.Fatal(err)
	}
	apply(review, schedule.ID)
	r, ok, err := db.ReportByID(ctx, 42, schedule.ID)
	if err != nil || !ok || !r.LastRun.Equal(when) || r.Destination != 101 {
		t.Fatal("lost the report or its delivery time", err)
	}
	dest.Cadence, dest.ChannelID = "weekly", "99"
	apply(preview(dest, ""), schedule.ID)
	rows, err := db.ReportSchedules(ctx, 42)
	if err != nil || len(rows) != 2 || rows[0].ID != schedule.ID || rows[0].Cadence != "weekly" {
		t.Fatal("schedule replaced", err)
	}

	watch := domain.WatchRule{GuildID: 42, UserID: 22, Type: domain.RuleICAO, Enabled: true, Value: "ABC123", FeederScope: domain.FeederAll, Cooldown: 23 * time.Minute}
	private, err := db.CreateWatchRule(ctx, watch)
	if err != nil {
		t.Fatal(err)
	}
	edit := ControlChange{Kind: "editWatch", ID: decimal(uint64(private.ID)), Rule: "operator", Value: "demo", Feeder: "all", Enabled: false}
	preview(edit, "invalid")
	watch.ServerScope = true
	shared, err := db.CreateWatchRule(ctx, watch)
	if err != nil {
		t.Fatal(err)
	}
	edit.ID = decimal(uint64(shared.ID))
	edit.Feeder = "missing"
	preview(edit, "invalid")
	edit.Feeder = "all"
	apply(preview(edit, ""), shared.ID)
	rule, found, err := db.ServerWatch(ctx, 42, shared.ID)
	if err != nil || !found || rule.UserID != 22 || rule.Cooldown != watch.Cooldown || rule.Type != domain.RuleOperator || rule.Value != "DEMO" || rule.Enabled || !rule.BestEffortEnrichment || rule.MinimumObservations != 1 {
		t.Fatal("incorrect server watch", err)
	}
	member, found, err := db.VisibleWatchRule(ctx, 42, 22, private.ID)
	if err != nil || !found || member.Value != watch.Value || member.ServerScope || !member.Enabled {
		t.Fatal("personal watch changed", err)
	}
}
