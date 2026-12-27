//go:build linux && skyfeedfixture

package app

// This adapter is compiled only into a dedicated integration test binary.
// It has no connection to Discord and is never linked into the SkyFeed CLI.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	d "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

type fixtureDiscord struct{ channels []d.GuildChannel }

func (f fixtureDiscord) Current() *domain.Snapshot { return nil }
func (f fixtureDiscord) Inspect(context.Context, uint64, uint64, bool) (discord.GuildAccess, error) {
	return discord.GuildAccess{
		GuildID: 42, OwnerID: 7, Name: "Flight Club · Test Server",
		Member: d.Member{User: d.User{ID: 7, Username: "tower.admin"}, RoleIDs: []snowflake.ID{88}},
		Bot:    d.Member{User: d.User{ID: 9, Bot: true}, RoleIDs: []snowflake.ID{44}},
		Roles: []d.Role{
			{ID: 42, Name: "@everyone", Permissions: d.PermissionViewChannel | d.PermissionUseApplicationCommands},
			{ID: 88, Name: "Station staff", Position: 7, Permissions: d.PermissionManageGuild | d.PermissionManageRoles},
			{ID: 99, Name: "Dispatch", Position: 5, Permissions: d.PermissionManageGuild},
			{ID: 33, Name: "Spotters", Position: 2, Permissions: d.PermissionManageGuild},
			{ID: 55, Name: "Moderators", Position: 4, Permissions: d.PermissionModerateMembers},
			{ID: 44, Name: "SkyFeed", Managed: true, Permissions: d.PermissionEmbedLinks | d.PermissionSendMessages | d.PermissionReadMessageHistory},
		}, Channels: f.channels,
	}, nil
}
func (f fixtureDiscord) SendControlTest(context.Context, uint64, string, string) error {
	return errors.New("fixture cannot send messages")
}

type fixtureReply struct {
	discord.InteractionResponder
	message d.MessageCreate
}

func (r *fixtureReply) CreateMessage(v d.MessageCreate) error { r.message = v; return nil }

// Complete the same one-time button that an owner presses in the private
// Discord interaction. The external protocol has no way to self-approve.
func fixtureConfirm(router *discord.Router, command string, args map[string]string) error {
	reply := &fixtureReply{}
	if err := router.HandleCommand(discord.CommandRequest{GuildID: 42, UserID: 7, ChannelID: 11, Name: "settings", Group: "dashboard", Subcommand: command, Strings: args}, reply); err != nil {
		return err
	}
	var rows []struct {
		Components []struct {
			ID string `json:"custom_id"`
		} `json:"components"`
	}
	data, err := json.Marshal(reply.message.Components)
	if err != nil || json.Unmarshal(data, &rows) != nil || len(rows) == 0 || len(rows[0].Components) == 0 || reply.message.Flags&d.MessageFlagEphemeral == 0 {
		return errors.New("fixture expected private approval")
	}
	if err = router.HandleComponent(discord.ComponentRequest{GuildID: 42, UserID: 7, ChannelID: 11, CustomID: rows[0].Components[0].ID}, reply); err != nil {
		return err
	}
	if len(reply.message.Embeds) != 1 || strings.Contains(reply.message.Embeds[0].Title, "Error") {
		return errors.New("private approval failed")
	}
	return nil
}

func TestControlFixture(t *testing.T) {
	if os.Getenv("SKYFEED_TEST_FIXTURE") != "1" {
		t.Skip("dedicated NixOS test only")
	}
	ctx, cancel := signal.NotifyContext(t.Context(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Discord.GuildID != 42 || cfg.Discord.ApplicationID != 9 || cfg.Discord.Token.Reveal() != "synthetic.test.token" {
		t.Fatal("expected synthetic Discord credentials")
	}
	owner, err := roleOwnership(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if err = repo.EnsureGuild(ctx, 42); err != nil {
		t.Fatal(err)
	}
	if err = bootstrapRoleBindings(ctx, repo, 42, owner); err != nil {
		t.Fatal(err)
	}
	// Optional illustrative bindings for the browser rehearsal. Keep the
	// interesting-aircraft binding empty to exercise restoration to unbound.
	if os.Getenv("SKYFEED_TEST_SAMPLES") == "1" {
		for purpose, id := range map[string]uint64{"live": 100, "alerts": 102, "emergencies": 103, "reports": 104, "admin": 100} {
			if err := repo.UpsertChannelBinding(ctx, storage.ChannelBinding{GuildID: 42, Purpose: purpose, ChannelID: id}); err != nil {
				t.Fatal(err)
			}
		}
	}
	fake := fixtureDiscord{}
	for i, name := range []string{"operations", "aircraft", "flight-alerts", "emergencies", "briefings"} {
		var ch d.GuildTextChannel
		raw := fmt.Sprintf(`{"id":"%d","type":0,"name":"%s","guild_id":"42","permission_overwrites":[]}`, 100+i, name)
		if err = json.Unmarshal([]byte(raw), &ch); err != nil {
			t.Fatal(err)
		}
		fake.channels = append(fake.channels, ch)
	}
	router := discord.NewRouter(fake, discord.NewSessionManager(32, 8, time.Minute), 42, time.Now())
	router.SetRepository(repo)
	a := discord.NewAdministration(router, repo, fake, discord.AdministrationOptions{GuildID: 42, Station: cfg.Administration.Station, Roles: owner, Ready: func() bool { return true }, Enabled: true, Writes: cfg.Administration.WriteSections})
	err = serveControl(ctx, cfg.Administration, func(ctx context.Context, q discord.ControlRequest) discord.ControlResponse {
		out := a.Handle(ctx, q)
		var e error
		if q.Op == "link" && out.Status == "pending" {
			e = fixtureConfirm(router, "link", map[string]string{"code": out.Challenge})
		}
		if q.Op == "preview" && out.Review != nil && out.Review.Discord {
			e = fixtureConfirm(router, "approve", map[string]string{"request": out.RequestID})
		}
		if e != nil {
			t.Error(e)
			return discord.ControlResponse{Version: 1, Status: "error", Error: "unavailable"}
		}
		return out
	})
	if err != nil {
		t.Fatal(err)
	}
}
