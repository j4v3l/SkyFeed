package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

func TestParseMessageTargetAcceptsSafeInputsOnly(t *testing.T) {
	const guild = uint64(123456789012345670)
	tests := []struct {
		name    string
		lookup  MessageLookup
		channel uint64
		message uint64
		wantErr bool
	}{
		{name: "raw", lookup: MessageLookup{GuildID: guild, Input: "123456789012345678"}, message: 123456789012345678},
		{name: "zero channel", lookup: MessageLookup{GuildID: guild, Input: "https://discord.com/channels/123456789012345670/0/123456789012345678"}, wantErr: true},
		{name: "zero message", lookup: MessageLookup{GuildID: guild, Input: "https://discord.com/channels/123456789012345670/123456789012345679/0"}, wantErr: true},
		{name: "raw with channel", lookup: MessageLookup{GuildID: guild, Input: "123456789012345678", ChannelID: 123456789012345679}, channel: 123456789012345679, message: 123456789012345678},
		{name: "link", lookup: MessageLookup{GuildID: guild, Input: "https://discord.com/channels/123456789012345670/123456789012345679/123456789012345678"}, channel: 123456789012345679, message: 123456789012345678},
		{name: "canary", lookup: MessageLookup{GuildID: guild, Input: "https://canary.discord.com/channels/123456789012345670/123456789012345679/123456789012345678"}, channel: 123456789012345679, message: 123456789012345678},
		{name: "other guild", lookup: MessageLookup{GuildID: guild, Input: "https://discord.com/channels/223456789012345670/123456789012345679/123456789012345678"}, wantErr: true},
		{name: "untrusted host", lookup: MessageLookup{GuildID: guild, Input: "https://example.com/channels/123456789012345670/123456789012345679/123456789012345678"}, wantErr: true},
		{name: "query", lookup: MessageLookup{GuildID: guild, Input: "https://discord.com/channels/123456789012345670/123456789012345679/123456789012345678?x=1"}, wantErr: true},
		{name: "malformed", lookup: MessageLookup{GuildID: guild, Input: "not-an-id"}, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, channel, message, err := parseMessageTarget(test.lookup)
			if (err != nil) != test.wantErr {
				t.Fatalf("err=%v", err)
			}
			if err == nil && (uint64(channel) != test.channel || uint64(message) != test.message) {
				t.Fatalf("channel=%d message=%d", channel, message)
			}
		})
	}
}

type messageDeletionRESTStub struct {
	guild        *disgocord.RestGuild
	members      map[snowflake.ID]*disgocord.Member
	channels     []disgocord.GuildChannel
	messages     map[snowflake.ID]*disgocord.Message
	threadMember *disgocord.ThreadMember
	getErr       error
	getCalls     atomic.Int64
	deleted      *disgocord.Message
}

func (stub *messageDeletionRESTStub) GetGuild(snowflake.ID, bool, ...rest.RequestOpt) (*disgocord.RestGuild, error) {
	return stub.guild, nil
}
func (stub *messageDeletionRESTStub) GetMember(_ snowflake.ID, id snowflake.ID, _ ...rest.RequestOpt) (*disgocord.Member, error) {
	return stub.members[id], nil
}
func (stub *messageDeletionRESTStub) GetGuildChannels(snowflake.ID, ...rest.RequestOpt) ([]disgocord.GuildChannel, error) {
	return stub.channels, nil
}
func (stub *messageDeletionRESTStub) GetActiveGuildThreads(snowflake.ID, ...rest.RequestOpt) (*disgocord.GuildActiveThreads, error) {
	return &disgocord.GuildActiveThreads{}, nil
}
func (stub *messageDeletionRESTStub) GetThreadMember(threadID, userID snowflake.ID, withMember bool, _ ...rest.RequestOpt) (*disgocord.ThreadMember, error) {
	if stub.threadMember == nil || threadID != 101 || userID != 2 || withMember {
		return nil, &rest.Error{Response: &http.Response{StatusCode: http.StatusNotFound}}
	}
	return stub.threadMember, nil
}
func (stub *messageDeletionRESTStub) GetChannel(id snowflake.ID, _ ...rest.RequestOpt) (disgocord.Channel, error) {
	for _, channel := range stub.channels {
		if channel.ID() == id {
			return channel, nil
		}
	}
	return nil, &rest.Error{Code: rest.JSONErrorCodeUnknownChannel}
}
func (stub *messageDeletionRESTStub) GetMessage(channelID, _ snowflake.ID, _ ...rest.RequestOpt) (*disgocord.Message, error) {
	stub.getCalls.Add(1)
	if stub.getErr != nil {
		return nil, stub.getErr
	}
	if message := stub.messages[channelID]; message != nil {
		copyMessage := *message
		return &copyMessage, nil
	}
	return nil, &rest.Error{Code: rest.JSONErrorCodeUnknownMessage}
}
func (stub *messageDeletionRESTStub) DeleteMessage(channelID, messageID snowflake.ID, _ ...rest.RequestOpt) error {
	message := stub.messages[channelID]
	if message == nil || message.ID != messageID {
		return &rest.Error{Code: rest.JSONErrorCodeUnknownMessage}
	}
	stub.deleted = message
	delete(stub.messages, channelID)
	return nil
}

func TestDiscordMessageDeletionSearchesBoundedlyAndRevalidates(t *testing.T) {
	api := newMessageDeletionRESTStub(t, 6)
	executor := discordMessageDeletion{rest: api, botUserID: 6}
	target, err := executor.ResolveMessage(context.Background(), MessageLookup{GuildID: 1, ModeratorID: 2, Input: "123456789012345678"})
	if err != nil {
		t.Fatal(err)
	}
	if target.ChannelID != 101 || target.AuthorID != 4 || api.getCalls.Load() > int64(len(api.channels)) {
		t.Fatalf("target=%+v calls=%d", target, api.getCalls.Load())
	}
	if err := executor.DeleteMessage(context.Background(), MessageDeleteExecution{CaseID: 7, ModeratorID: 2, Target: target, Reason: "Remove spam"}); err != nil {
		t.Fatal(err)
	}
	if api.deleted == nil {
		t.Fatal("message was not deleted")
	}
}

// Let the fake REST workers finish before the caller selects on Done.
// This reproduces a descheduled caller without relying on sleeps.
type delayedSearchContext struct {
	context.Context
	waiting atomic.Bool
}

func (ctx *delayedSearchContext) Done() <-chan struct{} {
	// The child's cancellation may also consult its parent from a worker.
	if ctx.waiting.CompareAndSwap(false, true) {
		synctest.Wait()
		ctx.waiting.Store(false)
	}
	return ctx.Context.Done()
}

func TestMessageSearchCompletedBeforeCallerWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := newMessageDeletionRESTStub(t, 6)
		executor := discordMessageDeletion{rest: api, botUserID: 6}
		ctx := &delayedSearchContext{Context: context.Background()}
		id := api.messages[101].ID
		for range 20 {
			channel, message, err := executor.searchMessage(ctx, 1, id)
			if err != nil || channel != 101 || message == nil || message.ID != id {
				t.Fatalf("completed search returned channel %d, message %v, error %v", channel, message, err)
			}
		}
		api.getErr = &rest.Error{Response: &http.Response{StatusCode: http.StatusTooManyRequests}}
		for range 20 {
			if _, _, err := executor.searchMessage(ctx, 1, id); !errors.Is(err, ErrMessageRateLimited) {
				t.Fatalf("completed search lost rate limit, got %v", err)
			}
		}
		api.getErr = nil
		clear(api.messages)
		if _, _, err := executor.searchMessage(ctx, 1, id); !errors.Is(err, ErrMessageNotFound) {
			t.Fatalf("exhausted search returned %v", err)
		}
	})
}

func TestMessageSearchPreservesCancellation(t *testing.T) {
	api := newMessageDeletionRESTStub(t, 6)
	executor := discordMessageDeletion{rest: api, botUserID: 6}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := executor.searchMessage(ctx, 1, api.messages[101].ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled search returned %v", err)
	}
	if api.getCalls.Load() != 0 {
		t.Fatal("started a message request after cancellation")
	}
}

func TestMessageSearchBoundsChannelRequests(t *testing.T) {
	api := newMessageDeletionRESTStub(t, 6)
	executor := discordMessageDeletion{rest: api, botUserID: 6}
	api.channels = nil
	for i := range messageSearchLimit + 1 {
		api.channels = append(api.channels, testGuildChannel(t, snowflake.ID(1000+i)))
	}
	id := api.messages[101].ID
	if _, _, err := executor.searchMessage(t.Context(), 1, id); !errors.Is(err, ErrMessageSearchTooLarge) || api.getCalls.Load() != 0 {
		t.Fatalf("oversized search returned %v after %d calls", err, api.getCalls.Load())
	}
	api.channels[messageSearchLimit] = api.channels[0]
	if _, _, err := executor.searchMessage(t.Context(), 1, id); !errors.Is(err, ErrMessageNotFound) || api.getCalls.Load() != messageSearchLimit {
		t.Fatalf("deduplicated search returned %v after %d calls", err, api.getCalls.Load())
	}
}

func TestDiscordMessageDeletionRequiresBotAndModeratorPermission(t *testing.T) {
	api := newMessageDeletionRESTStub(t, 6)
	api.guild.Roles[1].Permissions = disgocord.PermissionViewChannel | disgocord.PermissionReadMessageHistory
	executor := discordMessageDeletion{rest: api, botUserID: 6}
	_, err := executor.ResolveMessage(context.Background(), MessageLookup{GuildID: 1, ModeratorID: 2, ChannelID: 101, MessageID: 123456789012345678})
	if !errors.Is(err, ErrMessageAccess) {
		t.Fatalf("expected bot access error, got %v", err)
	}

	api = newMessageDeletionRESTStub(t, 6)
	api.guild.Roles[0].Permissions = 0
	executor.rest = api
	_, err = executor.ResolveMessage(context.Background(), MessageLookup{GuildID: 1, ModeratorID: 2, ChannelID: 101, MessageID: 123456789012345678})
	if !errors.Is(err, ErrModerationPermission) {
		t.Fatalf("expected moderator permission error, got %v", err)
	}
}

func TestMessageDeletionUsesVerifiedChannelForRESTMessages(t *testing.T) {
	for _, channel := range []uint64{0, 101} {
		api := newMessageDeletionRESTStub(t, 6)
		executor := discordMessageDeletion{rest: api, botUserID: 6}
		const payload = `{"id":"123456789012345678","channel_id":"101","author":{"id":"4"},"timestamp":"2026-08-28T12:00:00Z","content":"sample"}`
		var msg disgocord.Message
		if err := json.Unmarshal([]byte(payload), &msg); err != nil {
			t.Fatal(err)
		}
		api.messages[101] = &msg
		target, err := executor.ResolveMessage(t.Context(), MessageLookup{GuildID: 1, ModeratorID: 2, ChannelID: channel, MessageID: uint64(msg.ID)})
		if err != nil || target.GuildID != 1 || target.ChannelID != 101 || target.AuthorID != 4 || target.Preview != "sample" {
			t.Fatalf("channel %d resolved to %+v with %v", channel, target, err)
		}
		if err := executor.DeleteMessage(t.Context(), MessageDeleteExecution{CaseID: 8, ModeratorID: 2, Target: target}); err != nil || api.deleted == nil {
			t.Fatalf("deleting a verified message returned %v", err)
		}
	}
}

func TestMessageDeletionRechecksIdentity(t *testing.T) {
	otherGuild := snowflake.ID(99)
	for _, tt := range []struct {
		name   string
		change func(*disgocord.Message)
	}{
		{"guild", func(m *disgocord.Message) { m.GuildID = &otherGuild }},
		{"channel", func(m *disgocord.Message) { m.ChannelID++ }},
		{"message", func(m *disgocord.Message) { m.ID++ }},
		{"author", func(m *disgocord.Message) { m.Author.ID++ }},
		{"timestamp", func(m *disgocord.Message) { m.CreatedAt = m.CreatedAt.Add(time.Second) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := newMessageDeletionRESTStub(t, 6)
			executor := discordMessageDeletion{rest: api, botUserID: 6}
			target, err := executor.ResolveMessage(t.Context(), MessageLookup{GuildID: 1, ModeratorID: 2, ChannelID: 101, MessageID: uint64(api.messages[101].ID)})
			if err != nil {
				t.Fatal(err)
			}
			tt.change(api.messages[101])
			err = executor.DeleteMessage(t.Context(), MessageDeleteExecution{CaseID: 8, ModeratorID: 2, Target: target})
			if !errors.Is(err, ErrMessageInvalidTarget) || api.deleted != nil {
				t.Fatalf("changed identity returned %v, deleted=%v", err, api.deleted != nil)
			}
		})
	}
}

func TestMessageDeletionChecksReadAccessBeforePreview(t *testing.T) {
	for _, permission := range []disgocord.Permissions{disgocord.PermissionViewChannel, disgocord.PermissionReadMessageHistory} {
		api := newMessageDeletionRESTStub(t, 6)
		api.guild.Roles[0].Permissions &^= permission
		executor := discordMessageDeletion{rest: api, botUserID: 6}
		_, err := executor.ResolveMessage(t.Context(), MessageLookup{GuildID: 1, ModeratorID: 2, ChannelID: 101, MessageID: uint64(api.messages[101].ID)})
		if !errors.Is(err, ErrModerationPermission) || api.getCalls.Load() != 0 {
			t.Fatalf("missing %v returned %v after %d message calls", permission, err, api.getCalls.Load())
		}
	}
}

func TestMessageDeletionRejectsOtherGuildAndChannelOverrides(t *testing.T) {
	api := newMessageDeletionRESTStub(t, 6)
	api.messages[101].GuildID = nil
	executor := discordMessageDeletion{rest: api, botUserID: 6}
	lookup := MessageLookup{GuildID: 1, ModeratorID: 2, ChannelID: 101, MessageID: uint64(api.messages[101].ID)}
	api.channels[1] = decodeTestChannel(t, `{"id":"101","guild_id":"99","type":0,"name":"elsewhere"}`)
	if _, err := executor.ResolveMessage(t.Context(), lookup); !errors.Is(err, ErrMessageInvalidTarget) || api.getCalls.Load() != 0 {
		t.Fatalf("other guild returned %v after %d message calls", err, api.getCalls.Load())
	}
	api.channels[1] = decodeTestChannel(t, fmt.Sprintf(`{"id":"101","guild_id":"1","type":0,"name":"hidden",
		"permission_overwrites":[{"id":"2","type":1,"allow":"0","deny":"%d"}]}`, disgocord.PermissionViewChannel))
	if _, err := executor.ResolveMessage(t.Context(), lookup); !errors.Is(err, ErrModerationPermission) || api.getCalls.Load() != 0 {
		t.Fatalf("hidden channel returned %v after %d message calls", err, api.getCalls.Load())
	}
	lookup.ChannelID = 0
	target, err := executor.ResolveMessage(t.Context(), lookup)
	if !errors.Is(err, ErrMessageNotFound) || target != (MessageTarget{}) {
		t.Fatalf("ID-only lookup returned %+v with %v", target, err)
	}
}

func TestMessageDeletionVoiceChannelNeedsConnect(t *testing.T) {
	api := newMessageDeletionRESTStub(t, 6)
	api.channels[1] = decodeTestChannel(t, `{"id":"101","guild_id":"1","type":2,"name":"voice"}`)
	executor := discordMessageDeletion{rest: api, botUserID: 6}
	lookup := MessageLookup{GuildID: 1, ModeratorID: 2, ChannelID: 101, MessageID: uint64(api.messages[101].ID)}
	if _, err := executor.ResolveMessage(t.Context(), lookup); !errors.Is(err, ErrModerationPermission) {
		t.Fatalf("moderator without Connect returned %v", err)
	}
	api.guild.Roles[0].Permissions |= disgocord.PermissionConnect
	if _, err := executor.ResolveMessage(t.Context(), lookup); !errors.Is(err, ErrMessageAccess) {
		t.Fatalf("bot without Connect returned %v", err)
	}
	if access, err := executor.AuditMessageDeletionAccess(t.Context(), 1); err != nil || access.Gaps != 1 {
		t.Fatalf("expected one voice channel gap, got %+v with %v", access, err)
	}
	api.guild.Roles[1].Permissions |= disgocord.PermissionConnect
	if _, err := executor.ResolveMessage(t.Context(), lookup); err != nil {
		t.Fatal(err)
	}
}

func TestMessageDeletionVerifiesPrivateThreadAccess(t *testing.T) {
	api := newMessageDeletionRESTStub(t, 6)
	api.channels[1] = decodeTestChannel(t, `{"id":"101","guild_id":"1","parent_id":"100","type":12,"name":"private"}`)
	executor := discordMessageDeletion{rest: api, botUserID: 6}
	lookup := MessageLookup{GuildID: 1, ModeratorID: 2, ChannelID: 101, MessageID: uint64(api.messages[101].ID)}
	for _, member := range []*disgocord.ThreadMember{nil, {ThreadID: 102, UserID: 2}, {ThreadID: 101, UserID: 3}} {
		api.threadMember = member
		if _, err := executor.ResolveMessage(t.Context(), lookup); !errors.Is(err, ErrModerationPermission) || api.getCalls.Load() != 0 {
			t.Fatalf("unverified membership returned %v after %d message calls", err, api.getCalls.Load())
		}
	}
	api.threadMember = &disgocord.ThreadMember{ThreadID: 101, UserID: 2}
	target, err := executor.ResolveMessage(t.Context(), lookup)
	if err != nil {
		t.Fatal(err)
	}
	api.threadMember = nil
	if err := executor.DeleteMessage(t.Context(), MessageDeleteExecution{CaseID: 8, ModeratorID: 2, Target: target}); !errors.Is(err, ErrModerationPermission) || api.deleted != nil {
		t.Fatalf("lost membership returned %v, deleted=%v", err, api.deleted != nil)
	}
	api.guild.Roles[0].Permissions |= disgocord.PermissionManageThreads
	if _, err := executor.ResolveMessage(t.Context(), lookup); err != nil {
		t.Fatalf("thread manager lost access: %v", err)
	}
	api.channels[0] = decodeTestChannel(t, `{"id":"100","guild_id":"99","type":0,"name":"other"}`)
	if _, err := executor.ResolveMessage(t.Context(), lookup); !errors.Is(err, ErrMessageInvalidTarget) {
		t.Fatalf("mismatched parent returned %v", err)
	}
}

func TestDiscordMessageDeletionAuditReportsPermissionGaps(t *testing.T) {
	api := newMessageDeletionRESTStub(t, 6)
	executor := discordMessageDeletion{rest: api, botUserID: 6}
	access, err := executor.AuditMessageDeletionAccess(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if access.Channels != 3 || access.Gaps != 0 {
		t.Fatalf("access = %+v", access)
	}
	api.guild.Roles[1].Permissions = disgocord.PermissionViewChannel | disgocord.PermissionReadMessageHistory
	access, err = executor.AuditMessageDeletionAccess(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if access.Gaps != access.Channels {
		t.Fatalf("access = %+v, want every channel reported", access)
	}
}

func TestMessageDeletionClassifiesDiscordResponses(t *testing.T) {
	tests := []struct {
		status int
		want   error
	}{
		{status: http.StatusForbidden, want: ErrMessageAccess},
		{status: http.StatusNotFound, want: ErrMessageNotFound},
		{status: http.StatusTooManyRequests, want: ErrMessageRateLimited},
		{status: http.StatusBadGateway, want: ErrMessageTemporary},
	}
	for _, test := range tests {
		err := classifyMessageRESTError(&rest.Error{Response: &http.Response{StatusCode: test.status}})
		if !errors.Is(err, test.want) {
			t.Fatalf("status %d classified as %v, want %v", test.status, err, test.want)
		}
	}
}

func newMessageDeletionRESTStub(t *testing.T, botID snowflake.ID) *messageDeletionRESTStub {
	t.Helper()
	channels := []disgocord.GuildChannel{testGuildChannel(t, 100), testGuildChannel(t, 101), testGuildChannel(t, 102)}
	permissions := disgocord.PermissionViewChannel | disgocord.PermissionReadMessageHistory | disgocord.PermissionManageMessages
	created := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	guildID := snowflake.ID(1)
	messageID := snowflake.ID(123456789012345678)
	return &messageDeletionRESTStub{
		guild: &disgocord.RestGuild{Guild: disgocord.Guild{ID: guildID, OwnerID: 3}, Roles: []disgocord.Role{
			{ID: 10, Permissions: permissions}, {ID: 11, Permissions: permissions},
		}},
		members: map[snowflake.ID]*disgocord.Member{
			2:     {User: disgocord.User{ID: 2}, RoleIDs: []snowflake.ID{10}},
			botID: {User: disgocord.User{ID: botID}, RoleIDs: []snowflake.ID{11}},
		},
		channels: channels,
		messages: map[snowflake.ID]*disgocord.Message{
			101: {ID: messageID, GuildID: &guildID, ChannelID: 101, Author: disgocord.User{ID: 4}, CreatedAt: created, Content: "spam"},
		},
	}
}

func testGuildChannel(t *testing.T, id snowflake.ID) disgocord.GuildChannel {
	t.Helper()
	raw := fmt.Sprintf(`{"id":"%d","guild_id":"1","type":0,"name":"channel-%d","position":0,"permission_overwrites":[]}`, id, id)
	return decodeTestChannel(t, raw)
}

func decodeTestChannel(t *testing.T, raw string) disgocord.GuildChannel {
	t.Helper()
	var value disgocord.UnmarshalChannel
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatal(err)
	}
	channel, ok := value.Channel.(disgocord.GuildChannel)
	if !ok {
		t.Fatalf("not a guild channel: %T", value.Channel)
	}
	return channel
}
