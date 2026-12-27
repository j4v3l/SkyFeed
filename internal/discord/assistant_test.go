package discord

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

type assistantStub struct {
	calls int
	scope string
}

func (a *assistantStub) Ask(_ context.Context, _, scope string) (AssistantAnswer, error) {
	a.calls++
	a.scope = scope
	return AssistantAnswer{Answer: "Available evidence only. @everyone", Classification: "flights"}, nil
}

func TestAssistantPermissionsAndPrivateDiagnostics(t *testing.T) {
	now := time.Now()
	repository, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "skyfeed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := repository.EnsureGuild(context.Background(), 42); err != nil {
		t.Fatal(err)
	}
	if err := repository.UpsertRoleBinding(context.Background(), storage.RoleBinding{GuildID: 42, Tier: "operator", RoleID: 88}); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(snapshotStub{testSnapshot(now)}, NewSessionManager(2000, 20, time.Minute), 42, now)
	router.SetRepository(repository)
	client := &assistantStub{}
	router.assistant = client
	req := CommandRequest{Name: "diagnose", GuildID: 42, UserID: 7, Strings: map[string]string{"question": "station health"}}
	recorder := &responseRecorder{}
	if err := router.HandleCommand(req, recorder); err != nil {
		t.Fatal(err)
	}
	if client.calls != 0 {
		t.Fatal("unauthorized diagnostics reached backend")
	}
	req.RoleIDs = []uint64{88}
	req.ManageGuild = true
	if err := router.HandleCommand(req, &responseRecorder{}); err != nil || client.calls != 0 {
		t.Fatal("missing live authorization must fail closed")
	}
	fake := testControl(t, router, repository)
	fake.access.OwnerID = 123
	fake.access.Member.RoleIDs = []snowflake.ID{99}
	if err := router.HandleCommand(req, &responseRecorder{}); err != nil || client.calls != 0 {
		t.Fatal("stale role on interaction granted diagnostics")
	}
	fake.access.Member.RoleIDs = []snowflake.ID{88}
	recorder = &responseRecorder{}
	if err := router.HandleCommand(req, recorder); err != nil {
		t.Fatal(err)
	}
	if client.calls != 1 || client.scope != "station" {
		t.Fatalf("calls=%d scope=%s", client.calls, client.scope)
	}
	if !recorder.created[0].Flags.Has(disgocord.MessageFlagEphemeral) {
		t.Fatal("diagnostics must be private")
	}
	if recorder.created[0].AllowedMentions == nil || len(recorder.created[0].AllowedMentions.Parse) > 0 {
		t.Fatal("generated mentions must be disabled")
	}
	req.Name = "ask"
	req.RoleIDs = nil
	req.UserID = 8
	recorder = &responseRecorder{}
	if err := router.HandleCommand(req, recorder); err != nil {
		t.Fatal(err)
	}
	if client.scope != "flights" {
		t.Fatal("member received station scope")
	}
}

func TestAssistantCooldownAndReplay(t *testing.T) {
	var limiter assistantLimiter
	now := time.Now()
	if !limiter.admit(1, now) || limiter.admit(1, now.Add(time.Second)) {
		t.Fatal("cooldown")
	}
	if !limiter.admit(1, now.Add(time.Minute)) {
		t.Fatal("cooldown expiry")
	}
	if limiter.duplicate("message", now) || !limiter.duplicate("message", now.Add(time.Second)) {
		t.Fatal("message replay")
	}
	if limiter.duplicate("message", now.Add(11*time.Minute)) {
		t.Fatal("replay key did not expire")
	}
}

func TestOnlyDirectGuildMentionsTriggerAI(t *testing.T) {
	bot := snowflake.ID(10)
	message := disgocord.Message{Content: "<@10> which flights?", Author: disgocord.User{ID: 20}, Mentions: []disgocord.User{{ID: bot}}}
	if question, ok := mentionQuestion(message, 42, 42, bot); !ok || strings.Contains(question, "<@") {
		t.Fatal("direct mention")
	}
	if _, ok := mentionQuestion(message, 43, 42, bot); ok {
		t.Fatal("wrong guild")
	}
	if _, ok := mentionQuestion(message, 0, 42, bot); ok {
		t.Fatal("DM")
	}
	message.Author.Bot = true
	if _, ok := mentionQuestion(message, 42, 42, bot); ok {
		t.Fatal("bot loop")
	}
	message.Author.Bot = false
	message.WebhookID = &bot
	if _, ok := mentionQuestion(message, 42, 42, bot); ok {
		t.Fatal("webhook loop")
	}
	message.WebhookID = nil
	message.Mentions = nil
	if _, ok := mentionQuestion(message, 42, 42, bot); ok {
		t.Fatal("unrelated message")
	}
}

func TestAssistantCommandsDeferBeforeGeneration(t *testing.T) {
	if !shouldDeferCommand(CommandRequest{Name: "ask"}) || !shouldDeferCommand(CommandRequest{Name: "diagnose"}) {
		t.Fatal("AI commands must defer")
	}
	if !deferredEphemeral(CommandRequest{Name: "diagnose"}) || deferredEphemeral(CommandRequest{Name: "ask"}) {
		t.Fatal("response visibility")
	}
}

func TestConfiguredCommandSets(t *testing.T) {
	for _, cfg := range []config.Discord{{}, {DashboardLink: true}, {AssistantURL: "http://127.0.0.1:11435"}, {DashboardLink: true, AssistantURL: "http://127.0.0.1:11435"}} {
		commands := configuredCommands(cfg)
		if err := validateDesiredCommands(commands); err != nil {
			t.Fatal(err)
		}
		assistant := 0
		link := false
		for _, raw := range commands {
			c, ok := raw.(disgocord.SlashCommandCreate)
			if !ok {
				continue
			}
			switch c.Name {
			case "settings":
				for _, o := range c.Options {
					if g, ok := o.(disgocord.ApplicationCommandOptionSubCommandGroup); ok && g.Name == "dashboard" {
						link = len(g.Options) == 3
					}
				}
			case "ask", "diagnose":
				assistant++
				if c.Name == "diagnose" && (!c.DefaultMemberPermissions.OK || *c.DefaultMemberPermissions.Value != disgocord.PermissionManageGuild) {
					t.Fatal("private diagnosis should require Manage Server")
				}
			}
		}
		if link != cfg.DashboardLink || (cfg.AssistantURL == "" && assistant != 0) || (cfg.AssistantURL != "" && assistant != 2) {
			t.Fatal("optional command set incorrect")
		}
	}
}

func TestAssistantOnlyUsesLocalOriginAndExpectedFields(t *testing.T) {
	var requests atomic.Int32
	credential := strings.Repeat("synthetic", 5)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "POST" || r.URL.Path != "/v1/ask" || r.Header.Get("Authorization") != "Bearer "+credential {
			t.Error("unexpected request")
			return
		}
		var input map[string]string
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 2 || input["scope"] != "flights" {
			t.Error("unexpected payload")
			return
		}
		switch input["question"] {
		case "redirect":
			http.Redirect(w, r, "/private", http.StatusTemporaryRedirect)
		case "large":
			_, _ = w.Write([]byte(strings.Repeat(" ", 33000)))
		default:
			_ = json.NewEncoder(w).Encode(AssistantAnswer{Classification: "flights", Answer: "Two aircraft."})
		}
	}))
	defer server.Close()
	env := map[string]string{"SKYFEED_ASSISTANT_URL": server.URL, "SKYFEED_ASSISTANT_TOKEN_FILE": "/station", "SKYFEED_DISCORD_TOKEN_FILE": "/discord", "SKYFEED_DISCORD_APPLICATION_ID": "9", "SKYFEED_DISCORD_GUILD_ID": "42", "SKYFEED_ADSB_BASE_URL": "http://receiver.invalid/data/"}
	cfg, err := config.LoadWith(func(key string) (string, bool) { v, ok := env[key]; return v, ok }, func(file string) ([]byte, error) {
		if file == "/station" {
			return []byte(credential), nil
		}
		return []byte("synthetic.test.token"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	client := newAssistant(cfg.Discord)
	for _, q := range []string{"redirect", "large", "question"} {
		a, err := client.Ask(t.Context(), q, "flights")
		if q == "question" {
			if err != nil || a.Answer != "Two aircraft." {
				t.Fatal("valid answer failed", err)
			}
		} else if err == nil {
			t.Fatal("unsafe reply accepted", q)
		}
	}
	if requests.Load() != 3 {
		t.Fatal("followed a redirect")
	}
}
