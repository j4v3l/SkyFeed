package discord

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

type alertRESTStub struct {
	rest.Rest
	channels []snowflake.ID
	fail     bool
}

func (stub *alertRESTStub) CreateMessage(id snowflake.ID, _ disgocord.MessageCreate, _ ...rest.RequestOpt) (*disgocord.Message, error) {
	if stub.fail {
		return nil, errors.New("transient failure")
	}
	stub.channels = append(stub.channels, id)
	return &disgocord.Message{ChannelID: id}, nil
}

func TestAlertDeliveryMutesCooldownAndEmergency(t *testing.T) {
	ctx := t.Context()
	repo, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alerts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	service := NewGatewayService(config.Discord{}, nil, nil, nil)
	service.SetRepository(repo)
	stub := &alertRESTStub{}
	service.client.Store(&bot.Client{Rest: stub})
	settings := storage.GuildSettings{GuildID: 42, MutedSquawks: "0123,7700"}
	if err := repo.UpsertGuildSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []storage.AlertConfig{
		{GuildID: 42, Category: "watch", Destination: 7, Enabled: true, Cooldown: time.Hour},
		{GuildID: 42, Category: "emergency", Destination: 8, Enabled: true, Cooldown: time.Hour},
	} {
		if err := repo.UpsertAlertConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
	}
	alert := domain.Alert{GuildID: 42, ID: "routine", Type: domain.RuleSquawk, ConditionFingerprint: "squawk:0123:0:0", Squawk: "0123", AircraftICAO: "ABC123", ObservedAt: time.Now().UTC()}
	if err := service.sendAlert(ctx, alert); !errors.Is(err, errSuppressed) {
		t.Fatalf("muted watch %v", err)
	}
	settings.MutedSquawks = "7700"
	if err := repo.UpsertGuildSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	stub.fail = true
	if err := service.sendAlert(ctx, alert); err == nil || errors.Is(err, errSuppressed) {
		t.Fatalf("failed send %v", err)
	}
	stub.fail = false
	if err := service.sendAlert(ctx, alert); err != nil {
		t.Fatalf("retry %v", err)
	}
	alert.ObservedAt = alert.ObservedAt.Add(time.Minute)
	if err := service.sendAlert(ctx, alert); !errors.Is(err, errSuppressed) {
		t.Fatalf("cooldown %v", err)
	}
	settings.AlertsPaused = true
	if err := repo.UpsertGuildSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	alert.ObservedAt = alert.ObservedAt.Add(time.Hour)
	if err := service.sendAlert(ctx, alert); !errors.Is(err, errSuppressed) {
		t.Fatalf("pause %v", err)
	}
	alert.Priority = domain.AlertEmergency
	alert.Type = domain.RuleEmergency
	alert.Squawk = "7700"
	alert.ConditionFingerprint = "emergency"
	for _, id := range []string{"first", "second"} {
		alert.ID = id
		if err := service.sendAlert(ctx, alert); err != nil {
			t.Fatalf("emergency %v", err)
		}
	}
	if !slices.Equal(stub.channels, []snowflake.ID{7, 8, 8}) {
		t.Fatalf("unexpected deliveries %v", stub.channels)
	}
}

func TestQueuedDeliveriesHonorRemovedOrDisabledRules(t *testing.T) {
	_, _, repo := controlFixture(t)
	service := NewGatewayService(config.Discord{}, nil, nil, nil)
	service.SetRepository(repo)
	stub := &alertRESTStub{}
	service.client.Store(&bot.Client{Rest: stub})
	ctx, now := t.Context(), time.Now().UTC()
	schedule, err := repo.UpsertReportSchedule(ctx, storage.ReportSchedule{GuildID: 42, Cadence: "daily", Enabled: true, Destination: 99, LastRun: now.Add(-48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	disabled := schedule
	disabled.Enabled = false
	if _, err = repo.UpsertReportSchedule(ctx, disabled); err != nil {
		t.Fatal(err)
	}
	if err = service.sendScheduledReport(ctx, schedule, now); err != nil {
		t.Fatal(err)
	}
	if err = repo.DeleteReport(ctx, 42, schedule.ID); err != nil {
		t.Fatal(err)
	}
	if err = service.sendScheduledReport(ctx, schedule, now); err != nil {
		t.Fatal(err)
	}
	if len(stub.channels) != 0 {
		t.Fatal("stale report sent")
	}
	schedule, err = repo.UpsertReportSchedule(ctx, schedule)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = service.sendScheduledReport(ctx, schedule, now); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(stub.channels, []snowflake.ID{99}) {
		t.Fatal("the same report period was posted twice")
	}
	rule, err := repo.CreateWatchRule(ctx, domain.WatchRule{GuildID: 42, UserID: 7, FeederScope: domain.FeederAll, ServerScope: true, Type: domain.RuleICAO, Value: "ABC123", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	alert := domain.Alert{GuildID: 42, UserID: 7, Type: rule.Type, RuleID: rule.ID, ObservedAt: now, FeederID: domain.FeederLocal, ConditionFingerprint: "icao:ABC123:0:0"}
	if err = repo.UpsertChannelBinding(ctx, storage.ChannelBinding{GuildID: 42, Purpose: "alerts", ChannelID: 99}); err != nil {
		t.Fatal(err)
	}
	if err = service.sendAlert(ctx, alert); err != nil {
		t.Fatal("current rule", err)
	}
	for _, edit := range []struct {
		value string
		scope domain.FeederID
	}{{"DEAD00", domain.FeederAll}, {"ABC123", "west"}} {
		rule.Value, rule.FeederScope = edit.value, edit.scope
		if err = repo.UpdateWatchRule(ctx, rule); err != nil {
			t.Fatal(err)
		}
		if err = service.sendAlert(ctx, alert); !errors.Is(err, errSuppressed) {
			t.Fatal("stale watch delivery", err)
		}
	}
	rule.FeederScope = domain.FeederAll
	rule.Enabled = false
	if err = repo.UpdateWatchRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if err = service.sendAlert(ctx, alert); !errors.Is(err, errSuppressed) {
		t.Fatal("disabled rule", err)
	}
	if err = repo.DeleteWatchRule(ctx, rule.ID, 42); err != nil {
		t.Fatal(err)
	}
	if err = service.sendAlert(ctx, alert); !errors.Is(err, errSuppressed) {
		t.Fatal("deleted rule", err)
	}
}
