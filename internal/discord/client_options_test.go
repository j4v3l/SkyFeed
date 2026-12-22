package discord

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

// Exercise disgo's JSON flattening and the gateway adapter before the router.
// Manually constructed CommandRequests skip both steps.
func decodeSlashRequest(t *testing.T, name, subcommand, options string) CommandRequest {
	t.Helper()
	raw := fmt.Sprintf(`{"type":2,"id":"1","guild_id":"42","channel":{"id":"9","type":0},"member":{"user":{"id":"7"},"permissions":"0","roles":[]},"data":{"id":"1","name":%q,"type":1,"options":[{"name":%q,"type":1,"options":[%s]}]}}`, name, subcommand, options)
	var interaction disgocord.ApplicationCommandInteraction
	if err := json.Unmarshal([]byte(raw), &interaction); err != nil {
		t.Fatal(err)
	}
	request := commandRequest(interaction, interaction.SlashCommandInteractionData())
	if request.Name != name || request.Subcommand != subcommand || request.GuildID != 42 || request.UserID != 7 || request.ChannelID != 9 {
		t.Fatalf("wrong request: %+v", request)
	}
	return request
}

func TestGatewayRoutesPersonalPreferencesAndFilters(t *testing.T) {
	store, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "commands.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := NewRouter(state.NewFeederManager(time.Second), NewSessionManager(10, 10, time.Minute), 42, time.Now())
	r.SetRepository(store)
	run := func(name, subcommand, options string) {
		t.Helper()
		request := decodeSlashRequest(t, name, subcommand, options)
		recorder := &responseRecorder{}
		if err := r.HandleCommand(request, recorder); err != nil {
			t.Fatal(err)
		}
		if len(recorder.created) != 1 || recorder.created[0].Flags&disgocord.MessageFlagEphemeral == 0 {
			t.Fatal("missing private response")
		}
	}
	run("preferences", "units", `{"type":3,"name":"system","value":"metric"}`)
	if got := r.effectiveUnits(42, 7); got != "metric" {
		t.Fatal(got)
	}
	run("preferences", "quiet-hours", `{"type":3,"name":"start","value":"22:00"},{"type":3,"name":"end","value":"06:45"},{"type":3,"name":"timezone","value":"America/New_York"}`)
	if q, err := store.QuietHours(t.Context(), 42, 7); err != nil || q.StartMinute != 1320 || q.EndMinute != 405 || q.Location == nil || q.Location.String() != "America/New_York" {
		t.Fatalf("%+v %v", q, err)
	}
	run("preferences", "quiet-hours", `{"type":5,"name":"clear","value":true}`)
	if q, err := store.QuietHours(t.Context(), 42, 7); err != nil || q.Location != nil {
		t.Fatalf("%+v %v", q, err)
	}
	run("dashboard", "save", `{"type":3,"name":"feeder","value":"all"},{"type":3,"name":"sort","value":"messages"},{"type":4,"name":"limit","value":4},{"type":4,"name":"altitude-min","value":0},{"type":10,"name":"radius-nm","value":12.5}`)
	if d, ok, err := store.PersonalDashboard(t.Context(), 42, 7); err != nil || !ok || d.RadiusNM != 12.5 || d.PageSize != 4 || d.MinFeet == nil || *d.MinFeet != 0 || d.Sort != "messages" {
		t.Fatalf("%+v %v", d, err)
	}
	request := decodeSlashRequest(t, "moderation", "delete-message", `{"type":3,"name":"message","value":"12345"},{"type":7,"name":"channel","value":"789"},{"type":6,"name":"user","value":"888"}`)
	if request.Strings["message"] != "12345" || request.IDs["channel"] != 789 || request.IDs["user"] != 0 {
		t.Fatalf("message options or unresolved user decoded incorrectly: %+v", request)
	}
}
