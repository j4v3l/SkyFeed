package discord

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

func TestPreviewRequiresExplicitOwnerSaveAndKeepsScope(t *testing.T) {
	repo, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "preview.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	manager := state.NewFeederManager(time.Second)
	d := domain.FeederDescriptor{ID: "west", DisplayName: "West Field", SourceKind: domain.FeederSourceAgent, Enabled: true}
	if err := manager.Register(d); err != nil {
		t.Fatal(err)
	}
	frame := testSnapshot(time.Now())
	manager.Publish(d.ID, frame)
	router := NewRouter(manager, NewSessionManager(10, 10, time.Minute), 42, time.Now())
	router.SetRepository(repo)
	var reloads atomic.Int32
	router.SetRuleReload(func() { reloads.Add(1) })
	input := CommandRequest{Name: "watch", Subcommand: "preview", GuildID: 42, UserID: 7, ChannelID: 9, Strings: map[string]string{"feeder": "west", "kind": "callsign-prefix", "value": " sky "}}
	recorder := &responseRecorder{}
	if err := router.HandleCommand(input, recorder); err != nil {
		t.Fatal(err)
	}
	msg := recorder.created[0]
	body := fmt.Sprint(msg.Embeds)
	for _, want := range []string{"West Field", "2 matches", "starts with", "SKY123", "SKY456"} {
		if !strings.Contains(body, want) {
			t.Fatalf("%s missing in %s", want, body)
		}
	}
	if msg.Flags&disgocord.MessageFlagEphemeral == 0 || !deferredEphemeral(input) {
		t.Fatal("preview must be private")
	}
	rules, err := repo.AllWatchRules(t.Context(), 42, 5)
	if err != nil || len(rules) != 0 || reloads.Load() != 0 {
		t.Fatal("preview wrote watch rules")
	}
	if _, err := repo.GuildSettings(t.Context(), 42); err != sqlite.ErrNotFound {
		t.Fatalf("preview created guild: %v", err)
	}
	if states, err := repo.AlertStates(t.Context(), 5); err != nil || len(states) != 0 {
		t.Fatal("preview changed cooldowns")
	}
	choices := &responseRecorder{}
	if err := router.HandleAutocomplete(AutocompleteRequest{Name: "watch", Option: "feeder", GuildID: 42, Query: "west"}, choices); err != nil || len(choices.completions[0]) != 1 {
		t.Fatal("watch feeder autocomplete")
	}
	button, ok := buttonByLabel(msg, "Save personal watch")
	if !ok {
		t.Fatal("missing save control")
	}
	click := ComponentRequest{GuildID: 42, UserID: 8, ChannelID: 9, CustomID: button.CustomID}
	wrong := &responseRecorder{}
	if err := router.HandleComponent(click, wrong); err != nil {
		t.Fatal(err)
	}
	assertPrivateRejection(t, wrong)
	click.UserID = 7
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- router.HandleComponent(click, &responseRecorder{}) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	rules, err = repo.AllWatchRules(t.Context(), 42, 5)
	if err != nil || len(rules) != 1 || rules[0].FeederScope != "west" || rules[0].UserID != 7 || rules[0].Value != "SKY" || rules[0].ServerScope || reloads.Load() != 1 {
		t.Fatalf("saved: %+v %v", rules, err)
	}
	if err := manager.Register(domain.FeederDescriptor{ID: "west", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	denied := &responseRecorder{}
	if err := router.HandleCommand(input, denied); err != nil {
		t.Fatal(err)
	}
	assertPrivateRejection(t, denied)
}

type onlyPreview struct{ EnrichmentProvider }

func (onlyPreview) Preview(icao, callsign string) (domain.Enrichment, bool) {
	return domain.Enrichment{Found: true, ICAO: icao, Aircraft: &domain.AircraftMetadata{ICAOType: "B738"}}, icao == "ABC123"
}

func TestWatchPreviewUsesOnlyFreshCachedMetadata(t *testing.T) {
	frame := testSnapshot(time.Now())
	router := NewRouter(snapshotStub{frame}, NewSessionManager(10, 10, time.Minute), 42, time.Now())
	router.SetEnrichment(onlyPreview{})
	input := CommandRequest{Name: "watch", Subcommand: "preview", GuildID: 42, UserID: 7, Strings: map[string]string{"kind": "aircraft-type", "value": "b738"}}
	msg := &responseRecorder{}
	if err := router.HandleCommand(input, msg); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprint(msg.created[0].Embeds)
	if !strings.Contains(body, "1 of 2 checked") || !strings.Contains(body, "ABC123") || strings.Contains(body, "DEF456") {
		t.Fatal(body)
	}
	frame.Health.Aircraft.Status = domain.HealthStale
	stale := &responseRecorder{}
	if err := router.HandleCommand(input, stale); err != nil {
		t.Fatal(err)
	}
	assertPrivateRejection(t, stale)
}

func TestWatchDeliverySharesPolicyWithoutWritingOrLeakingIDs(t *testing.T) {
	ctx := t.Context()
	repo, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "preview.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if err := repo.UpsertGuildSettings(ctx, storage.GuildSettings{GuildID: 42, AlertsPaused: true, MutedSquawks: "1200,7700"}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 2, 1, 0, 0, 0, time.UTC)
	router := NewRouter(snapshotStub{testSnapshot(now)}, NewSessionManager(10, 10, time.Minute), 42, now)
	router.now = func() time.Time { return now }
	router.SetRepository(repo)
	rule := domain.WatchRule{GuildID: 42, UserID: 7, Type: domain.RuleSquawk, Value: "1200", Cooldown: 15 * time.Minute}
	if body := fmt.Sprint(router.watchDelivery(rule)); !strings.Contains(body, "No alert destination") {
		t.Fatal(body)
	}
	hours, err := domain.NewQuietHours(22*60, 7*60, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetQuietHours(ctx, 42, 7, hours); err != nil {
		t.Fatal(err)
	}
	for _, binding := range []storage.ChannelBinding{{GuildID: 42, Purpose: "alerts", ChannelID: 100001}, {GuildID: 42, Purpose: "emergencies", ChannelID: 100002}} {
		if err := repo.UpsertChannelBinding(ctx, binding); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.UpsertAlertConfig(ctx, storage.AlertConfig{GuildID: 42, Category: "watch", Enabled: false, Destination: 100003, Cooldown: 3 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	input := CommandRequest{Name: "watch", Subcommand: "preview", GuildID: 42, UserID: 7, ChannelID: 9, Strings: map[string]string{"kind": "squawk", "value": "1200"}}
	recorder := &responseRecorder{}
	if err := router.HandleCommand(input, recorder); err != nil {
		t.Fatal(err)
	}
	msg := recorder.created[0]
	body := fmt.Sprint(msg.Embeds)
	if msg.Flags&disgocord.MessageFlagEphemeral == 0 || strings.Contains(body, "10000") {
		t.Fatalf("exposed destination: %s", body)
	}
	for _, want := range []string{"hidden", "disabled", "muted", "paused", "Paused now", "22:00", "15m", "3m"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	router.checkDestination = func(_ context.Context, guild, user, channel uint64) destinationAccess {
		if guild != 42 || user != 7 || channel != 100003 {
			t.Fatal("wrong permissions target")
		}
		return destinationAvailable
	}
	if body := fmt.Sprint(router.watchDelivery(rule)); !strings.Contains(body, "<#100003>") {
		t.Fatal(body)
	}
	if total, _, err := repo.WatchCounts(ctx, 42); total != 0 || err != nil {
		t.Fatal("preview changed rules")
	}
	emergency := domain.Alert{GuildID: 42, Type: domain.RuleEmergency, Priority: domain.AlertEmergency, Squawk: "7700"}
	p, err := resolveAlertPolicy(ctx, repo, emergency)
	if err != nil || p.suppressed() || p.destination != 100002 {
		t.Fatalf("emergency policy: %+v %v", p, err)
	}
	if _, err := resolveAlertPolicy(ctx, repo, domain.Alert{GuildID: 43}); err == nil {
		t.Fatal("missing settings should fail")
	}
}

func TestWatchDestinationPermissions(t *testing.T) {
	api := newMessageDeletionRESTStub(t, 5)
	check := func(ctx context.Context, want destinationAccess) {
		t.Helper()
		if got := checkTextDestination(ctx, api, 5, 1, 2, 100); got != want {
			t.Fatalf("access %v want %v", got, want)
		}
	}
	api.guild.Roles[0].Permissions = disgocord.PermissionViewChannel
	api.guild.Roles[1].Permissions = disgocord.PermissionViewChannel | disgocord.PermissionSendMessages
	check(t.Context(), destinationBlocked)
	api.guild.Roles[1].Permissions |= disgocord.PermissionEmbedLinks
	check(t.Context(), destinationAvailable)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check(ctx, destinationHidden)
	api.channels[0] = decodeTestChannel(t, `{"id":"100","guild_id":"1","type":0,"permission_overwrites":[{"id":"2","type":1,"allow":"0","deny":"1024"}]}`)
	check(t.Context(), destinationHidden)
	api.channels[0] = decodeTestChannel(t, `{"id":"100","guild_id":"42","type":0,"permission_overwrites":[]}`)
	check(t.Context(), destinationHidden)
	api.channels = nil
	check(t.Context(), destinationHidden)
}
