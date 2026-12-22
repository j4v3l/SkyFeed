package discord

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

func dashboardRequest(t *testing.T, r *Router, user uint64, sub string, request CommandRequest) disgocord.MessageCreate {
	t.Helper()
	request.Name, request.Subcommand = "dashboard", sub
	request.GuildID, request.ChannelID, request.UserID = 42, 7, user
	recorder := &responseRecorder{}
	if err := r.HandleCommand(request, recorder); err != nil {
		t.Fatal(err)
	}
	if len(recorder.created) != 1 {
		t.Fatalf("created %d messages", len(recorder.created))
	}
	msg := recorder.created[0]
	if !deferCommand(request) || !deferredEphemeral(request) || msg.Flags&disgocord.MessageFlagEphemeral == 0 || msg.AllowedMentions == nil || len(msg.Embeds) != 1 {
		t.Fatalf("expected one private response for %s", sub)
	}
	return msg
}

func TestPersonalDashboardScopePersistenceAndOwnerControls(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "dashboard.db")
	manager := state.NewFeederManager(time.Second)
	remote := domain.FeederDescriptor{ID: "east", DisplayName: "East Field", SourceKind: domain.FeederSourceAgent, Enabled: true, HasCenter: true, Latitude: 31.23456, Longitude: -88.34567}
	if err := manager.Register(remote); err != nil {
		t.Fatal(err)
	}
	frame := testSnapshot(time.Now())
	for i := range frame.Aircraft {
		frame.Aircraft[i].Squawk = "0123"
	}
	if !manager.Publish(remote.ID, frame) {
		t.Fatal("publish")
	}
	manager.Rebuild()
	open := func() (*Router, *sqlite.Store) {
		t.Helper()
		store, err := sqlite.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		r := NewRouter(manager, NewSessionManager(20, 10, time.Minute), 42, time.Now())
		r.SetRepository(store)
		return r, store
	}
	r, store := open()
	if err := store.EnsureGuild(ctx, 42); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertFeeder(ctx, storage.Feeder{Descriptor: remote, GuildID: 42}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertUserPreference(ctx, storage.UserPreference{GuildID: 42, UserID: 7, Units: "metric"}); err != nil {
		t.Fatal(err)
	}
	quiet, err := domain.NewQuietHours(1320, 420, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetQuietHours(ctx, 42, 7, quiet); err != nil {
		t.Fatal(err)
	}
	filters := CommandRequest{Strings: map[string]string{"feeder": "east", "sort": "altitude", "squawk": "0123"}, Ints: map[string]int{"altitude-min": 0, "altitude-max": 30000, "limit": 1}, Floats: map[string]float64{"radius-nm": 10.5}}
	saved := dashboardRequest(t, r, 7, "save", filters)
	if !strings.Contains(saved.Content, "saved") {
		t.Fatalf("save failed: %+v", saved.Embeds)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	r, store = open()
	defer store.Close()
	shown := dashboardRequest(t, r, 7, "show", CommandRequest{})
	body := fmt.Sprint(shown.Embeds)
	for _, want := range []string{"My dashboard", "East Field", "Sort by altitude", "Within 10.5 NM", "Min 0 ft", "Max 30000 ft", "Squawk 0123", "SKY456"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "SKY123") || strings.Contains(body, "31.23456") || strings.Contains(body, "88.34567") {
		t.Fatal(body)
	}
	next, ok := buttonByLabel(shown, "Next")
	if !ok || next.Disabled {
		t.Fatal("no next page")
	}
	id, _, err := ParseCustomID(next.CustomID)
	if err != nil {
		t.Fatal(err)
	}
	session, err := r.sessions.Get(id, 7, 42, 7)
	if err != nil || session.Units != "metric" || session.View != viewDashboard {
		t.Fatalf("session=%+v err=%v", session, err)
	}
	press := func(user uint64, action string, values ...string) *responseRecorder {
		t.Helper()
		recorder := &responseRecorder{}
		custom, err := CustomID(id, action)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.HandleComponent(ComponentRequest{CustomID: custom, UserID: user, GuildID: 42, ChannelID: 7, Values: values}, recorder); err != nil {
			t.Fatal(err)
		}
		return recorder
	}
	update := func(action string, values ...string) string {
		t.Helper()
		result := press(7, action, values...)
		if len(result.updated) != 1 || result.updated[0].Embeds == nil {
			t.Fatalf("missing update for %s", action)
		}
		return fmt.Sprint(*result.updated[0].Embeds)
	}
	if got := press(8, "next"); len(got.created) != 1 || len(got.updated) > 0 {
		t.Fatal("another member could page")
	}
	if got := press(7, "watch"); len(got.created) != 1 || len(got.modals) > 0 {
		t.Fatal("unrelated component was accepted")
	}
	if got := update("next"); !strings.Contains(got, "SKY123") || strings.Contains(got, "SKY456") {
		t.Fatal(got)
	}
	if got := update("sort", "distance"); !strings.Contains(got, "Sort by distance") || !strings.Contains(got, "SKY123") {
		t.Fatal(got)
	}
	other := dashboardRequest(t, r, 8, "show", CommandRequest{})
	if strings.Contains(other.Embeds[0].Description, "Squawk 0123") {
		t.Fatal("show leaked preference")
	}
	if _, ok, err := store.PersonalDashboard(ctx, 42, 8); err != nil || ok {
		t.Fatal("show wrote a preference")
	}
	remote.Enabled = false
	if err := manager.Register(remote); err != nil {
		t.Fatal(err)
	}
	// The aggregate may still hold the last frame. Never widen a saved scope.
	if got := update("refresh"); strings.Contains(got, "SKY") || strings.Contains(got, "East Field") || !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
	if failed := dashboardRequest(t, r, 7, "save", filters); !strings.Contains(failed.Embeds[0].Description, "enabled") {
		t.Fatal("accepted disabled feeder")
	}
	if d, ok, err := store.PersonalDashboard(ctx, 42, 7); err != nil || !ok || d.Sort != "altitude" || d.MinFeet == nil || *d.MinFeet != 0 || d.FeederID != remote.ID {
		t.Fatalf("saved view changed: %+v err=%v", d, err)
	}
	dashboardRequest(t, r, 7, "reset", CommandRequest{})
	if got := press(7, "refresh"); len(got.created) != 1 || len(got.updated) > 0 {
		t.Fatal("stale dashboard still active")
	}
	if _, ok, err := store.PersonalDashboard(ctx, 42, 7); err != nil || ok {
		t.Fatal("preference remains")
	}
	if q, err := store.QuietHours(ctx, 42, 7); err != nil || q != quiet || r.effectiveUnits(42, 7) != "metric" {
		t.Fatalf("reset changed preferences: %+v %v", q, err)
	}
}

func TestDashboardReplacementAndReadiness(t *testing.T) {
	store, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "views.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	manager := state.NewFeederManager(time.Second)
	r := NewRouter(manager, NewSessionManager(10, 5, time.Minute), 42, time.Now())
	r.SetRepository(store)
	msg := dashboardRequest(t, r, 3, "save", CommandRequest{Strings: map[string]string{"feeder": "all", "squawk": "7000"}})
	if !strings.Contains(msg.Embeds[0].Description, "No live data") {
		t.Fatal(msg.Embeds)
	}
	dashboardRequest(t, r, 3, "save", CommandRequest{Strings: map[string]string{"feeder": "all", "sort": "signal"}})
	d, ok, err := store.PersonalDashboard(t.Context(), 42, 3)
	if err != nil || !ok || d.Sort != "signal" || d.Squawk != "" || d.MinFeet != nil || d.FeederID != domain.FeederAll {
		t.Fatalf("replace failed: %+v %v", d, err)
	}
	if _, ok, err := store.PersonalDashboard(t.Context(), 43, 3); ok || err != nil {
		t.Fatal("another guild read preferences")
	}
	for _, input := range []CommandRequest{
		{Floats: map[string]float64{"radius-nm": math.NaN()}},
		{Floats: map[string]float64{"radius-nm": math.Inf(1)}},
		{Floats: map[string]float64{"radius-nm": 251}},
		{Ints: map[string]int{"altitude-min": 1, "altitude-max": 0}},
		{Ints: map[string]int{"altitude-min": -2001}},
		{Ints: map[string]int{"altitude-max": 100001}},
		{Ints: map[string]int{"limit": 0}},
		{Strings: map[string]string{"sort": "invalid"}},
		{Strings: map[string]string{"squawk": "1888"}},
		{Strings: map[string]string{"feeder": "missing"}},
	} {
		got := dashboardRequest(t, r, 3, "save", input)
		if got.Content != "" || len(got.Components) > 0 {
			t.Fatalf("invalid save accepted: %+v", input)
		}
	}
	if after, ok, err := store.PersonalDashboard(t.Context(), 42, 3); err != nil || !ok || after != d {
		t.Fatal("failed saves changed stored preference")
	}
}
