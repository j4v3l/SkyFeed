package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
)

type AssistantAnswer struct {
	Answer         string `json:"answer"`
	Classification string `json:"classification"`
	Evidence       []struct {
		Source string `json:"source"`
	} `json:"evidence"`
	MissingData []string `json:"missing_data"`
}

type AssistantProvider interface {
	Ask(context.Context, string, string) (AssistantAnswer, error)
}

type assistantHTTP struct {
	endpoint string
	token    config.Secret
	client   *http.Client
	slots    chan struct{}
}

func newAssistant(cfg config.Discord) AssistantProvider {
	if cfg.AssistantURL == "" || cfg.AssistantToken.Reveal() == "" {
		return nil
	}
	return &assistantHTTP{endpoint: cfg.AssistantURL + "/v1/ask", token: cfg.AssistantToken, slots: make(chan struct{}, 4),
		client: &http.Client{Timeout: 90 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 4, IdleConnTimeout: time.Minute},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (client *assistantHTTP) Ask(ctx context.Context, question, scope string) (AssistantAnswer, error) {
	select {
	case client.slots <- struct{}{}:
		defer func() { <-client.slots }()
	default:
		return AssistantAnswer{}, errors.New("assistant busy")
	}
	payload, _ := json.Marshal(map[string]string{"question": question, "scope": scope})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.endpoint, bytes.NewReader(payload))
	if err != nil {
		return AssistantAnswer{}, err
	}
	req.Header.Set("Authorization", "Bearer "+client.token.Reveal())
	req.Header.Set("Content-Type", "application/json")
	response, err := client.client.Do(req)
	if err != nil {
		return AssistantAnswer{}, errors.New("assistant unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode == 429 {
		return AssistantAnswer{}, errors.New("assistant is busy; try again shortly")
	}
	if response.StatusCode != 200 {
		return AssistantAnswer{}, errors.New("assistant unavailable")
	}
	var answer AssistantAnswer
	body, err := io.ReadAll(io.LimitReader(response.Body, 32*1024+1))
	if err != nil || len(body) > 32*1024 || json.Unmarshal(body, &answer) != nil || strings.TrimSpace(answer.Answer) == "" {
		return AssistantAnswer{}, errors.New("assistant returned an invalid answer")
	}
	return answer, nil
}

type assistantLimiter struct {
	mu     sync.Mutex
	users  map[uint64]time.Time
	events map[string]time.Time
}

// Replays are checked at the gateway before responding. Only authorized
// requests consume the per-member cooldown.
func (limiter *assistantLimiter) admit(user uint64, now time.Time) bool {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if limiter.users == nil {
		limiter.users = map[uint64]time.Time{}
	}
	for id, until := range limiter.users {
		if !now.Before(until) {
			delete(limiter.users, id)
		}
	}
	if now.Before(limiter.users[user]) || len(limiter.users) >= 1000 {
		return false
	}
	limiter.users[user] = now.Add(30 * time.Second)
	return true
}

func (limiter *assistantLimiter) duplicate(event string, now time.Time) bool {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if limiter.events == nil {
		limiter.events = map[string]time.Time{}
	}
	for id, until := range limiter.events {
		if !now.Before(until) {
			delete(limiter.events, id)
		}
	}
	if now.Before(limiter.events[event]) || len(limiter.events) >= 5000 {
		return true
	}
	limiter.events[event] = now.Add(10 * time.Minute)
	return false
}

func mentionQuestion(message disgocord.Message, guildID, configuredGuildID uint64, botID snowflake.ID) (string, bool) {
	if guildID == 0 || guildID != configuredGuildID || message.Author.Bot || message.WebhookID != nil || botID == 0 {
		return "", false
	}
	mentioned := false
	for _, user := range message.Mentions {
		if user.ID == botID {
			mentioned = true
			break
		}
	}
	if !mentioned {
		return "", false
	}
	question := strings.ReplaceAll(message.Content, "<@"+botID.String()+">", "")
	question = strings.TrimSpace(strings.ReplaceAll(question, "<@!"+botID.String()+">", ""))
	return question, question != ""
}

func (service *GatewayService) assistantMentionEvent(event *events.MessageCreate) {
	if service.router.assistant == nil || event.GuildID == nil {
		return
	}
	question, ok := mentionQuestion(event.Message, uint64(*event.GuildID), service.config.GuildID, snowflake.ID(service.config.ApplicationID))
	if !ok || service.router.assistantLimits.duplicate(event.MessageID.String(), time.Now()) {
		return
	}
	req := CommandRequest{Name: "ask", GuildID: uint64(*event.GuildID), ChannelID: uint64(event.ChannelID), UserID: uint64(event.Message.Author.ID), Strings: map[string]string{"question": question}}
	responder := eventResponder{create: func(message disgocord.MessageCreate, _ ...rest.RequestOpt) error {
		// This path only uses the flights scope. Station evidence never enters public mentions.
		if message.Flags.Has(disgocord.MessageFlagEphemeral) {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := event.Client().Rest.CreateMessage(event.ChannelID, message, rest.WithCtx(ctx))
		return err
	}}
	if err := service.router.HandleCommand(req, responder); err != nil {
		service.logInteractionError("mention", "ask", err)
	}
}

func (router *Router) canDiagnose(ctx context.Context, request CommandRequest) bool {
	if router.administration == nil || (!request.ManageGuild && !request.Administrator) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	v, err := router.administration.checked(ctx, request.UserID, false, "", "")
	return err == nil && (v.access.recovery() || v.allowed("alerts"))
}

func (router *Router) handleAssistant(request CommandRequest, responder InteractionResponder) error {
	// These commands are guild-only, including when called through the existing DM router.
	if request.directMessage || request.GuildID == 0 || request.GuildID != router.configuredGuildID || request.UserID == 0 {
		return responder.CreateMessage(errorMessage("Use the AI commands in the configured server."))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	scope := "flights"
	if request.Name == "diagnose" {
		if !router.canDiagnose(ctx, request) {
			return responder.CreateMessage(errorMessage("Station diagnostics require Manage Server and an operator or admin role."))
		}
		scope = "station"
	}
	if router.assistant == nil {
		return responder.CreateMessage(errorMessage("The local assistant is not enabled yet."))
	}
	question := strings.TrimSpace(request.Strings["question"])
	if question == "" || utf8.RuneCountInString(question) > 1000 {
		return responder.CreateMessage(errorMessage("Enter a question of 1–1000 characters."))
	}
	if !router.assistantLimits.admit(request.UserID, router.now()) {
		return responder.CreateMessage(errorMessage("Please wait 30 seconds before asking again."))
	}
	answer, err := router.assistant.Ask(ctx, question, scope)
	if err != nil {
		return responder.CreateMessage(errorMessage("The local assistant is busy or unavailable. Try again shortly."))
	}
	if scope == "flights" {
		switch answer.Classification {
		case "flights", "unavailable", "unsupported":
		default:
			return responder.CreateMessage(render.SafeMessage(render.InfoMarkup("Private station diagnostics", "Use `/diagnose` in this server to request a private station check.", router.now()), false))
		}
	}
	sources := []string{}
	seen := map[string]bool{}
	for _, evidence := range answer.Evidence {
		// Never render arbitrary upstream URLs, hostnames, identifiers, or credentials.
		if scope == "flights" && evidence.Source != "readsb" && evidence.Source != "adsbdb" && evidence.Source != "deterministic" && evidence.Source != "policy" {
			return responder.CreateMessage(errorMessage("No public flight evidence is available."))
		}
		switch evidence.Source {
		case "readsb", "adsbdb", "receiver_metrics", "autogain", "service_health", "deterministic", "policy":
			if !seen[evidence.Source] {
				sources = append(sources, evidence.Source)
				seen[evidence.Source] = true
			}
		}
	}
	description := render.Truncate(render.PlainText(answer.Answer), 3400)
	if len(sources) > 0 {
		description += "\n\n**Sources**  " + strings.Join(sources, ", ")
	}
	if len(answer.MissingData) > 0 {
		description += fmt.Sprintf("\n%d evidence fields unavailable.", len(answer.MissingData))
	}
	embed := disgocord.Embed{Title: "SkyFeed • ADS-B assistant", Description: description, Color: render.Scope}
	return responder.CreateMessage(render.SafeMessage(embed, scope == "station"))
}
