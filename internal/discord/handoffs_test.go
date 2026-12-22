package discord

import (
	"fmt"
	"strings"
	"testing"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/track"
)

func TestAircraftHandoffsAreBoundPrivateAndUseCurrentApprovedNames(t *testing.T) {
	now := time.Now().UTC()
	manager := state.NewFeederManager(time.Second)
	for _, name := range []string{"East", "West", "Disabled"} {
		d := domain.FeederDescriptor{ID: domain.FeederID("id-" + strings.ToLower(name)), DisplayName: name, Enabled: name != "Disabled", Latitude: 38.123456, HasCenter: true, SourceKind: domain.FeederSourceAgent}
		if err := manager.Register(d); err != nil {
			t.Fatal(err)
		}
		if d.Enabled {
			manager.Publish(d.ID, testSnapshot(now))
		}
	}
	manager.Rebuild()
	store := track.NewStore()
	for i, ids := range [][]domain.FeederID{{"id-east"}, {"id-east", "id-west"}, {"id-disabled", "id-other"}, {"id-west"}} {
		store.Observe(&domain.Snapshot{PublishedAt: now.Add(time.Duration(i-3) * time.Minute), Aircraft: []domain.Aircraft{{ICAO: "ABC123", SeenBy: ids}}})
	}
	router := NewRouter(manager, NewSessionManager(10, 10, time.Minute), 42, now)
	router.SetTracks(store)
	recorder := &responseRecorder{}
	if err := router.HandleCommand(CommandRequest{Name: "aircraft", GuildID: 42, UserID: 1, ChannelID: 2, Strings: map[string]string{"query": "ABC123"}}, recorder); err != nil {
		t.Fatal(err)
	}
	menu, ok := selectMenuWithOption(recorder.created[0], "handoffs")
	if !ok {
		t.Fatal("missing handoff menu")
	}
	click := ComponentRequest{GuildID: 42, UserID: 7, ChannelID: 2, CustomID: menu.CustomID, Values: []string{"handoffs"}}
	wrong := &responseRecorder{}
	if err := router.HandleComponent(click, wrong); err != nil {
		t.Fatal(err)
	}
	assertPrivateRejection(t, wrong)
	click.UserID = 1
	result := &responseRecorder{}
	if err := router.HandleComponent(click, result); err != nil {
		t.Fatal(err)
	}
	msg := result.created[0]
	body := fmt.Sprint(msg.Embeds)
	if msg.Flags&disgocord.MessageFlagEphemeral == 0 || !strings.Contains(body, "Overlap") || !strings.Contains(body, "Sampling gap") || !strings.Contains(body, "East + West") {
		t.Fatal(body)
	}
	for _, value := range []string{"id-", "38.123456", "Disabled"} {
		if strings.Contains(body, value) {
			t.Fatalf("disclosed ID or disabled feeder: %s", body)
		}
	}
}
