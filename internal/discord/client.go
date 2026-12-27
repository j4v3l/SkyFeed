package discord

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo"
	"github.com/disgoorg/disgo/bot"
	disgocord "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/report"
	"github.com/j4v3l/SkyFeed/internal/rules"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

type ReadyFunc func(bool)

type GatewayService struct {
	config                   config.Discord
	router                   *Router
	logger                   *slog.Logger
	onReady                  ReadyFunc
	repository               storage.Repository
	outbound                 *OutboundScheduler
	client                   atomic.Pointer[bot.Client]
	gatewayState             atomic.Pointer[string]
	heartbeat                atomic.Pointer[time.Time]
	dashboardInterval        time.Duration
	flightLeadersInterval    time.Duration
	reportInterval           time.Duration
	adminDigestInterval      time.Duration
	interactionMetric        func(time.Duration)
	interactionHandlerMetric func(time.Duration)
	cooldownMu               sync.Mutex
	lastDelivered            map[string]time.Time
}

func NewGatewayService(cfg config.Discord, router *Router, logger *slog.Logger, onReady ReadyFunc) *GatewayService {
	if onReady == nil {
		onReady = func(bool) {}
	}
	service := &GatewayService{config: cfg, router: router, logger: logger, onReady: onReady, outbound: NewOutboundScheduler(64, 128, 256, 32), reportInterval: time.Minute, lastDelivered: make(map[string]time.Time)}
	if router != nil {
		router.checkDestination = service.checkDestination
		router.assistant = newAssistant(cfg)
	}
	return service
}

func RegisterCommands(ctx context.Context, cfg config.Discord, logger *slog.Logger) (RegistrationStats, error) {
	client, err := disgo.New(cfg.Token.Reveal(), bot.WithLogger(logger.With("component", "discord")))
	if err != nil {
		return RegistrationStats{}, fmt.Errorf("create Discord REST client: %w", err)
	}
	defer func() {
		closeContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		client.Close(closeContext)
	}()
	if client.ApplicationID != snowflake.ID(cfg.ApplicationID) {
		return RegistrationStats{}, errors.New("discord token application ID does not match configured application ID")
	}
	if cfg.GlobalCommands {
		stats, err := SyncGlobalCommands(ctx, client.Rest, client.ApplicationID, configuredCommands(cfg))
		if err != nil {
			return RegistrationStats{}, err
		}
		if cfg.GuildID != 0 {
			if _, purgeErr := PurgeOwnedGuildCommands(ctx, client.Rest, client.ApplicationID, snowflake.ID(cfg.GuildID)); purgeErr != nil {
				return stats, purgeErr
			}
		}
		return stats, nil
	}
	return SyncGuildCommands(ctx, client.Rest, client.ApplicationID, snowflake.ID(cfg.GuildID), configuredCommands(cfg))
}

func (service *GatewayService) SetRepository(repository storage.Repository) {
	service.repository = repository
}
func (service *GatewayService) SetDashboardInterval(interval time.Duration) {
	service.dashboardInterval = interval
}

func (service *GatewayService) SetFlightLeadersInterval(interval time.Duration) {
	service.flightLeadersInterval = interval
}

func (service *GatewayService) SetReportInterval(interval time.Duration) {
	service.reportInterval = interval
}

func (service *GatewayService) SetAdminDigestInterval(interval time.Duration) {
	service.adminDigestInterval = interval
}

func (service *GatewayService) SetInteractionObserver(observer func(time.Duration)) {
	service.interactionMetric = observer
}

func (service *GatewayService) SetInteractionHandlerObserver(observer func(time.Duration)) {
	service.interactionHandlerMetric = observer
}

func (service *GatewayService) GuildMember(ctx context.Context, guildID, userID uint64) (GuildMemberInfo, error) {
	client := service.client.Load()
	if client == nil {
		return GuildMemberInfo{}, errors.New("discord client unavailable")
	}
	guildSnowflake := snowflake.ID(guildID)
	userSnowflake := snowflake.ID(userID)
	guild, err := client.Rest.GetGuild(guildSnowflake, false, rest.WithCtx(ctx))
	if err != nil {
		return GuildMemberInfo{}, err
	}
	member, err := client.Rest.GetMember(guildSnowflake, userSnowflake, rest.WithCtx(ctx))
	if err != nil {
		return GuildMemberInfo{}, err
	}
	roleIDs := make([]uint64, len(member.RoleIDs))
	for index, roleID := range member.RoleIDs {
		roleIDs[index] = uint64(roleID)
	}
	return GuildMemberInfo{
		RoleIDs:     roleIDs,
		Permissions: memberPermissions(guildSnowflake, guild.Roles, member.RoleIDs),
		Owner:       guild.OwnerID == userSnowflake,
	}, nil
}

func (service *GatewayService) OutboundStats() QueueStats { return service.outbound.Stats() }

func (service *GatewayService) SubmitAlert(ctx context.Context, alert domain.Alert) error {
	priority := PriorityAlert
	if alert.Priority == domain.AlertEmergency {
		priority = PriorityEmergency
	}
	return service.outbound.Enqueue(ctx, OutboundJob{
		Key: alert.ConditionFingerprint + ":" + alert.AircraftICAO, Priority: priority, Retryable: true,
		Run: func(jobContext context.Context) error { return service.sendAlert(jobContext, alert) },
	})
}

func (service *GatewayService) Run(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return nil
	}
	intents := gateway.IntentsNone
	if service.router.assistant != nil {
		intents = gateway.IntentGuildMessages
	}
	closed := make(chan struct{}, 1)
	client, err := disgo.New(service.config.Token.Reveal(),
		bot.WithLogger(service.logger.With("component", "discord")),
		bot.WithGatewayConfigOpts(gateway.WithIntents(intents),
			gateway.WithCloseHandler(func(gateway.Gateway, error, bool) {
				select {
				case closed <- struct{}{}:
				default:
				}
			})),
		bot.WithEventListenerFunc(service.commandEvent),
		bot.WithEventListenerFunc(service.assistantMentionEvent),
		bot.WithEventListenerFunc(service.componentEvent),
		bot.WithEventListenerFunc(service.autocompleteEvent),
		bot.WithEventListenerFunc(service.modalEvent),
		bot.WithEventListenerFunc(func(event *events.HeartbeatAck) {
			at := event.NewHeartbeat.UTC()
			service.heartbeat.Store(&at)
		}),
	)
	if err != nil {
		return fmt.Errorf("create Discord client: %w", err)
	}
	service.client.Store(client)
	defer func() {
		service.client.Store(nil)
		service.setGatewayState("disconnected")
		shutdownContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		client.Close(shutdownContext)
	}()
	if configured := snowflake.ID(service.config.ApplicationID); client.ApplicationID != configured {
		return fmt.Errorf("discord token application ID %s does not match configured application ID %s", client.ApplicationID, configured)
	}
	var stats RegistrationStats
	if service.config.GlobalCommands {
		stats, err = SyncGlobalCommands(ctx, client.Rest, client.ApplicationID, configuredCommands(service.config))
		if err != nil {
			return err
		}
		if service.config.GuildID != 0 {
			purgeStats, purgeErr := PurgeOwnedGuildCommands(ctx, client.Rest, client.ApplicationID, snowflake.ID(service.config.GuildID))
			if purgeErr != nil {
				service.logger.Warn("guild command purge failed", "component", "discord", "event", "guild_command_purge_failure", "error", purgeErr)
			} else if purgeStats.Deleted > 0 {
				service.logger.Info("removed guild-scoped commands superseded by global registration", "component", "discord", "event", "guild_command_purge", "deleted", purgeStats.Deleted, "ignored", purgeStats.Ignored)
			}
		}
	} else {
		stats, err = SyncGuildCommands(ctx, client.Rest, client.ApplicationID, snowflake.ID(service.config.GuildID), configuredCommands(service.config))
		if err != nil {
			return err
		}
	}
	scope := "guild"
	if service.config.GlobalCommands {
		scope = "global"
	}
	service.logger.Info("Discord commands synchronized", "component", "discord", "event", "commands_sync", "scope", scope, "created", stats.Created, "updated", stats.Updated, "deleted", stats.Deleted, "kept", stats.Kept, "ignored", stats.Ignored, "schema_version", CommandSchemaVersion)
	if err := client.OpenGateway(ctx); err != nil {
		return fmt.Errorf("open Discord Gateway: %w", err)
	}
	workersCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var workers sync.WaitGroup
	workers.Go(func() { _ = service.outbound.Run(workersCtx) })
	for _, run := range []func(context.Context){service.runDashboard, service.runReportScheduler, service.runFlightLeaders, service.runAdminDigestScheduler, service.runModerationMaintenance} {
		workers.Go(func() { run(workersCtx) })
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	err = service.monitorGateway(ctx, client.Gateway.Status, ticker.C, closed)
	cancel()
	workers.Wait()
	return err
}

func (service *GatewayService) runFlightLeaders(ctx context.Context) {
	if service.flightLeadersInterval <= 0 || service.repository == nil || service.router == nil || service.router.snapshots == nil {
		<-ctx.Done()
		return
	}
	ticker := time.NewTicker(service.flightLeadersInterval)
	defer ticker.Stop()
	service.enqueueFlightLeaders()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			service.enqueueFlightLeaders()
		}
	}
}

func (service *GatewayService) enqueueFlightLeaders() {
	if err := service.outbound.Enqueue(context.Background(), OutboundJob{
		Key: "flight-leaders", Priority: PriorityReport, Retryable: true, Run: service.updateFlightLeaders,
	}); err != nil {
		service.logger.Warn("flight leaders refresh was coalesced or dropped", "component", "discord", "event", "flight_leaders_enqueue", "error", err)
	}
}

func (service *GatewayService) updateFlightLeaders(ctx context.Context) error {
	client := service.client.Load()
	if client == nil || service.repository == nil {
		return errors.New("discord flight leaders delivery is not ready")
	}
	return service.updateFlightLeadersWithREST(ctx, client.Rest)
}

type flightLeadersREST interface {
	UpdateMessage(snowflake.ID, snowflake.ID, disgocord.MessageUpdate, ...rest.RequestOpt) (*disgocord.Message, error)
	CreateMessage(snowflake.ID, disgocord.MessageCreate, ...rest.RequestOpt) (*disgocord.Message, error)
}

func (service *GatewayService) updateFlightLeadersWithREST(ctx context.Context, discordREST flightLeadersREST) error {
	if service.repository == nil || service.router == nil || service.router.snapshots == nil {
		return errors.New("discord flight leaders delivery is not ready")
	}
	bindings, err := service.repository.ChannelBindings(ctx, service.config.GuildID)
	if err != nil {
		return err
	}
	var channelID uint64
	for _, binding := range bindings {
		if binding.Purpose == "reports" {
			channelID = binding.ChannelID
			break
		}
	}
	if channelID == 0 {
		return nil
	}
	snapshot := service.router.snapshots.Current()
	if provider, ok := service.router.snapshots.(FeederSnapshotProvider); ok {
		snapshot = provider.Aggregate()
	}
	now := time.Now().UTC()
	units := domain.DefaultUnitSystem
	if settings, settingsErr := service.repository.GuildSettings(ctx, service.config.GuildID); settingsErr == nil {
		units = domain.NormalizeUnitSystem(settings.Units)
	}
	message := boardControls(render.SafeMessage(render.FlightLeaders(snapshot, report.SelectLiveLeaders(snapshot, now), units, now), false), "flight-leaders")
	binding, found, err := service.repository.MessageBinding(ctx, service.config.GuildID, "flight-leaders")
	if err != nil {
		return err
	}
	if found && binding.ChannelID == channelID {
		if _, updateErr := discordREST.UpdateMessage(snowflake.ID(channelID), snowflake.ID(binding.MessageID), messageUpdate(message), rest.WithCtx(ctx)); updateErr == nil {
			return nil
		} else if !isUnknownDiscordMessage(updateErr) {
			return updateErr
		}
	}
	message = message.WithNonce(boundedNonce(fmt.Sprintf("skyfeed-flight-leaders-%d", service.config.GuildID))).WithEnforceNonce(true)
	created, err := discordREST.CreateMessage(snowflake.ID(channelID), message, rest.WithCtx(ctx))
	if err != nil {
		return err
	}
	return service.repository.UpsertMessageBinding(ctx, storage.MessageBinding{
		GuildID: service.config.GuildID, Purpose: "flight-leaders", ChannelID: channelID, MessageID: uint64(created.ID),
	})
}

func (service *GatewayService) runModerationMaintenance(ctx context.Context) {
	if service.repository == nil {
		<-ctx.Done()
		return
	}
	deliveryTicker := time.NewTicker(5 * time.Second)
	retentionTicker := time.NewTicker(6 * time.Hour)
	defer deliveryTicker.Stop()
	defer retentionTicker.Stop()
	service.deliverModerationLogs(time.Now().UTC())
	service.purgeModerationCases(time.Now().UTC())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-deliveryTicker.C:
			service.deliverModerationLogs(now.UTC())
		case now := <-retentionTicker.C:
			service.purgeModerationCases(now.UTC())
		}
	}
}

func (service *GatewayService) deliverModerationLogs(now time.Time) {
	client := service.client.Load()
	if client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	logs, err := service.repository.PendingModerationLogs(ctx, now, 20)
	if err != nil {
		service.logger.Error("moderation log outbox could not be loaded", "component", "discord", "event", "moderation_outbox_load", "error", err)
		return
	}
	if len(logs) == 0 {
		return
	}
	channels := make(map[uint64]uint64)
	for _, pending := range logs {
		channelID, known := channels[pending.Case.GuildID]
		if !known {
			bindings, bindingErr := service.repository.ChannelBindings(ctx, pending.Case.GuildID)
			if bindingErr != nil {
				service.deferModerationLog(ctx, pending, bindingErr, now.Add(moderationLogBackoff(pending.Attempts)))
				continue
			}
			for _, binding := range bindings {
				if binding.Purpose == "moderation" {
					channelID = binding.ChannelID
					break
				}
			}
			channels[pending.Case.GuildID] = channelID
		}
		if channelID == 0 {
			service.deferModerationLog(ctx, pending, errors.New("moderation log channel is not configured"), now.Add(5*time.Minute))
			continue
		}
		message := render.SafeMessage(render.ModerationCase(pending.Case), false).
			WithNonce(boundedNonce(fmt.Sprintf("skyfeed-moderation-%d", pending.Case.ID))).WithEnforceNonce(true)
		if _, err := client.Rest.CreateMessage(snowflake.ID(channelID), message, rest.WithCtx(ctx)); err != nil {
			service.deferModerationLog(ctx, pending, err, now.Add(moderationLogBackoff(pending.Attempts)))
			continue
		}
		if err := service.repository.MarkModerationLogDelivered(ctx, pending.ID, now); err != nil {
			service.logger.Error("moderation log delivery could not be recorded", "component", "storage", "event", "moderation_outbox_complete", "case_id", pending.Case.ID, "error", err)
		}
	}
}

func (service *GatewayService) deferModerationLog(ctx context.Context, pending storage.ModerationLog, deliveryErr error, next time.Time) {
	if err := service.repository.MarkModerationLogFailed(ctx, pending.ID, deliveryErr.Error(), next); err != nil {
		service.logger.Error("moderation log retry could not be recorded", "component", "storage", "event", "moderation_outbox_retry", "case_id", pending.Case.ID, "error", err)
	}
}

func moderationLogBackoff(attempts int) time.Duration {
	attempts = min(max(attempts, 0), 9)
	return min(5*time.Second*time.Duration(1<<attempts), 30*time.Minute)
}

func (service *GatewayService) purgeModerationCases(now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	removed, err := service.repository.PurgeModerationCases(ctx, now.AddDate(-1, 0, 0), 500)
	if err != nil {
		service.logger.Error("moderation retention purge failed", "component", "storage", "event", "moderation_retention_failure", "error", err)
		return
	}
	if removed > 0 {
		service.logger.Info("expired moderation cases purged", "component", "storage", "event", "moderation_retention", "count", removed)
	}
}

func (service *GatewayService) runDashboard(ctx context.Context) {
	if service.dashboardInterval <= 0 || service.repository == nil {
		<-ctx.Done()
		return
	}
	ticker := time.NewTicker(service.dashboardInterval)
	defer ticker.Stop()
	service.enqueueDashboard()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			service.enqueueDashboard()
		}
	}
}

func (service *GatewayService) EnqueueDashboard() {
	service.enqueueDashboard()
}

func (service *GatewayService) enqueueDashboard() {
	if err := service.outbound.Enqueue(context.Background(), OutboundJob{Key: "dashboard", Priority: PriorityDashboard, Retryable: true, Run: service.updateDashboard}); err != nil {
		service.logger.Warn("dashboard refresh coalesced or dropped", "component", "discord", "event", "dashboard_enqueue", "error", err)
	}
}

func (service *GatewayService) runReportScheduler(ctx context.Context) {
	if service.reportInterval <= 0 || service.repository == nil {
		<-ctx.Done()
		return
	}
	ticker := time.NewTicker(service.reportInterval)
	defer ticker.Stop()
	service.enqueueDueReports(time.Now().UTC())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			service.enqueueDueReports(now.UTC())
		}
	}
}

func (service *GatewayService) runAdminDigestScheduler(ctx context.Context) {
	if service.adminDigestInterval <= 0 || service.repository == nil || service.router == nil {
		<-ctx.Done()
		return
	}
	checkEvery := time.Minute
	if service.adminDigestInterval < time.Hour {
		checkEvery = service.adminDigestInterval / 4
		if checkEvery < 15*time.Second {
			checkEvery = 15 * time.Second
		}
	}
	ticker := time.NewTicker(checkEvery)
	defer ticker.Stop()
	service.enqueueDueAdminDigest(time.Now().UTC())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			service.enqueueDueAdminDigest(now.UTC())
		}
	}
}

func (service *GatewayService) enqueueDueAdminDigest(now time.Time) {
	if service.adminDigestInterval <= 0 || service.config.GuildID == 0 {
		return
	}
	periodStart := adminDigestPeriodStart(now, service.adminDigestInterval)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	lastRun, err := service.repository.AdminDigestLastRun(ctx, service.config.GuildID)
	cancel()
	if err != nil {
		service.logger.Error("admin digest last run could not be loaded", "component", "discord", "event", "admin_digest_load_failure", "error", err)
		return
	}
	if !lastRun.IsZero() && !lastRun.Before(periodStart) {
		return
	}
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	bindings, err := service.repository.ChannelBindings(ctx, service.config.GuildID)
	cancel()
	if err != nil {
		service.logger.Error("admin digest bindings could not be loaded", "component", "discord", "event", "admin_digest_bindings_failure", "error", err)
		return
	}
	var destination uint64
	for _, binding := range bindings {
		if binding.Purpose == "admin" {
			destination = binding.ChannelID
			break
		}
	}
	if destination == 0 {
		return
	}
	period := periodStart
	dest := destination
	if err := service.outbound.Enqueue(context.Background(), OutboundJob{
		Key:      fmt.Sprintf("admin-digest:%d:%d", service.config.GuildID, period.Unix()),
		Priority: PriorityReport, Retryable: true,
		Run: func(jobContext context.Context) error {
			return service.sendAdminDigest(jobContext, dest, period, now)
		},
	}); err != nil {
		service.logger.Warn("admin digest was coalesced or dropped", "component", "discord", "event", "admin_digest_enqueue", "error", err)
	}
}

func adminDigestPeriodStart(now time.Time, interval time.Duration) time.Time {
	now = now.UTC()
	if interval <= 0 {
		return now
	}
	unix := now.Unix()
	seconds := int64(interval / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return time.Unix((unix/seconds)*seconds, 0).UTC()
}

func (service *GatewayService) sendAdminDigest(ctx context.Context, channelID uint64, periodStart, now time.Time) error {
	client := service.client.Load()
	if client == nil || service.router == nil || service.repository == nil {
		return errors.New("discord admin digest delivery is not ready")
	}
	audit, err := service.router.buildSystemAudit(ctx, service.config.GuildID)
	if err != nil {
		return err
	}
	message := render.SafeMessage(render.AdminDigest(audit, service.adminDigestInterval), false).
		WithNonce(boundedNonce(fmt.Sprintf("skyfeed-admin-digest-%d-%d", service.config.GuildID, periodStart.Unix()))).
		WithEnforceNonce(true)
	if _, err := client.Rest.CreateMessage(snowflake.ID(channelID), message, rest.WithCtx(ctx)); err != nil {
		return err
	}
	return service.repository.MarkAdminDigestRun(ctx, service.config.GuildID, now.UTC())
}

func (service *GatewayService) enqueueDueReports(now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	schedules, err := service.repository.ReportSchedules(ctx, service.config.GuildID)
	cancel()
	if err != nil {
		service.logger.Error("report schedules could not be loaded", "component", "discord", "event", "report_schedule_load_failure", "error", err)
		return
	}
	for _, schedule := range schedules {
		if !schedule.Enabled || !reportDue(schedule, now) {
			continue
		}
		schedule := schedule
		if err := service.outbound.Enqueue(context.Background(), OutboundJob{
			Key:      fmt.Sprintf("report:%d:%d", schedule.ID, reportPeriodStart(schedule.Cadence, now).Unix()),
			Priority: PriorityReport, Retryable: true,
			Run: func(jobContext context.Context) error { return service.sendScheduledReport(jobContext, schedule, now) },
		}); err != nil {
			service.logger.Warn("scheduled report was coalesced or dropped", "component", "discord", "event", "report_enqueue", "schedule_id", schedule.ID, "error", err)
		}
	}
}

func reportDue(schedule storage.ReportSchedule, now time.Time) bool {
	now = now.UTC()
	start := reportPeriodStart(schedule.Cadence, now)
	return !start.IsZero() && schedule.LastRun.Before(start)
}

func reportPeriodStart(cadence string, now time.Time) time.Time {
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	switch cadence {
	case "daily":
		return day
	case "weekly":
		daysSinceMonday := (int(day.Weekday()) + 6) % 7
		return day.AddDate(0, 0, -daysSinceMonday)
	default:
		return time.Time{}
	}
}

func completedReportPeriod(cadence string, now time.Time) (time.Time, time.Time) {
	to := reportPeriodStart(cadence, now)
	switch cadence {
	case "daily":
		return to.AddDate(0, 0, -1), to
	case "weekly":
		return to.AddDate(0, 0, -7), to
	default:
		return time.Time{}, time.Time{}
	}
}

func (service *GatewayService) sendScheduledReport(ctx context.Context, schedule storage.ReportSchedule, now time.Time) error {
	client := service.client.Load()
	if client == nil {
		return errors.New("discord report delivery is not ready")
	}
	from, to := completedReportPeriod(schedule.Cadence, now)
	if from.IsZero() || to.IsZero() {
		return fmt.Errorf("unsupported report cadence %q", schedule.Cadence)
	}
	summary, err := service.repository.ReportSummary(ctx, schedule.GuildID, from, to)
	if err != nil {
		return err
	}
	units := domain.DefaultUnitSystem
	if settings, settingsErr := service.repository.GuildSettings(ctx, schedule.GuildID); settingsErr == nil {
		units = domain.NormalizeUnitSystem(settings.Units)
	}
	message := render.SafeMessage(render.ReportWithUnits(summary, units), false).
		WithNonce(boundedNonce(fmt.Sprintf("skyfeed-report-%d-%d", schedule.ID, reportPeriodStart(schedule.Cadence, now).Unix()))).
		WithEnforceNonce(true)
	// A report can be disabled or removed after being queued. Recheck the
	// exact schedule immediately before delivery, including on retries.
	current, found, err := service.repository.ReportByID(ctx, schedule.GuildID, schedule.ID)
	if err != nil {
		return err
	}
	if !found || !current.Enabled || current.Cadence != schedule.Cadence || current.Destination != schedule.Destination || !reportDue(current, now) {
		return nil
	}
	if _, err := client.Rest.CreateMessage(snowflake.ID(schedule.Destination), message, rest.WithCtx(ctx)); err != nil {
		return err
	}
	return service.repository.MarkReportScheduleRun(ctx, schedule.ID, schedule.GuildID, now)
}

func (service *GatewayService) updateDashboard(ctx context.Context) error {
	client := service.client.Load()
	if client == nil {
		return errors.New("discord dashboard is not ready")
	}
	guildID := service.config.GuildID
	bindings, err := service.repository.ChannelBindings(ctx, guildID)
	if err != nil {
		return err
	}
	var channel uint64
	for _, binding := range bindings {
		if binding.Purpose == "live" {
			channel = binding.ChannelID
			break
		}
	}
	if channel == 0 {
		return nil
	}
	compact := false
	units := domain.DefaultUnitSystem
	if settings, settingsErr := service.repository.GuildSettings(ctx, guildID); settingsErr == nil {
		units = domain.NormalizeUnitSystem(settings.Units)
		compact = settings.LiveLayout == "compact"
	}
	now := time.Now()
	snapshot := service.router.snapshots.Current()
	airport := service.router.referenceAirport(domain.FeederLocal)
	var weather render.WeatherView
	var activity domain.AirportActivity
	if airport.ICAO != "" {
		weather = service.router.lookupWeatherViewAt(airport.ICAO, service.router.weatherStation(domain.FeederLocal, airport.ICAO))
		if service.router.activity != nil && (snapshot == nil || len(snapshot.Feeders) <= 1) {
			activity = service.router.activity.Activity()
			if scoped, ok := service.router.activity.(FeederAirportActivityProvider); ok {
				activity = scoped.ActivityFor(domain.FeederLocal)
			}
		}
	}
	embed := render.LiveBoard(snapshot, airport, weather, activity, units, now)
	if compact {
		embed = render.CompactLiveBoard(embed)
	}
	if !compact && snapshot != nil && snapshot.FeederID == domain.FeederAll && len(snapshot.Feeders) > 1 {
		if scoped, ok := service.router.activity.(FeederAirportActivityProvider); ok {
			views := make([]render.CommunityActivityView, 0, len(snapshot.Feeders))
			for _, feeder := range snapshot.Feeders {
				if !feeder.Enabled {
					continue
				}
				views = append(views, render.CommunityActivityView{Area: feeder.PublicArea, Airport: feeder.AirportICAO, Activity: scoped.ActivityFor(feeder.ID)})
			}
			embed = render.WithCommunityActivity(embed, views, now)
		}
	}
	message := boardControls(render.SafeMessage(embed, false), "dashboard")
	binding, found, err := service.repository.MessageBinding(ctx, guildID, "dashboard")
	if err != nil {
		return err
	}
	if found && binding.ChannelID == channel {
		_, err = client.Rest.UpdateMessage(snowflake.ID(channel), snowflake.ID(binding.MessageID), messageUpdate(message), rest.WithCtx(ctx))
		if err == nil {
			return nil
		}
		if !isUnknownDiscordMessage(err) {
			return err
		}
	}
	nonceKey := fmt.Sprintf("skyfeed-dashboard-%d", guildID)
	if found {
		nonceKey = fmt.Sprintf("%s-%d", nonceKey, binding.MessageID)
	}
	message = message.WithNonce(boundedNonce(nonceKey)).WithEnforceNonce(true)
	created, err := client.Rest.CreateMessage(snowflake.ID(channel), message, rest.WithCtx(ctx))
	if err != nil {
		return err
	}
	return service.repository.UpsertMessageBinding(ctx, storage.MessageBinding{GuildID: guildID, Purpose: "dashboard", ChannelID: channel, MessageID: uint64(created.ID)})
}

func isUnknownDiscordMessage(err error) bool {
	var discordError *rest.Error
	return errors.As(err, &discordError) && discordError.Code == rest.JSONErrorCodeUnknownMessage
}

func (service *GatewayService) sendAlert(ctx context.Context, alert domain.Alert) error {
	client := service.client.Load()
	if client == nil || service.repository == nil {
		return errors.New("discord alert delivery is not ready")
	}
	if alert.Priority != domain.AlertEmergency && alert.RuleID > 0 {
		rule, found, err := service.repository.VisibleWatchRule(ctx, alert.GuildID, alert.UserID, alert.RuleID)
		if err != nil {
			return err
		}
		if !found || !rules.CurrentWatchAlert(rule, alert) {
			return errSuppressed
		}
	}
	policy, err := resolveAlertPolicy(ctx, service.repository, alert)
	if err != nil {
		return err
	}
	if policy.suppressed() {
		return errSuppressed
	}
	if policy.destination == 0 {
		return fmt.Errorf("no %s channel is configured", policy.purpose)
	}
	cooldownKey := policy.category + ":" + alert.ConditionFingerprint + ":" + alert.AircraftICAO
	if policy.cooldown > 0 && service.inCooldown(cooldownKey, alert.ObservedAt, policy.cooldown) {
		return errSuppressed
	}
	if service.router != nil && service.router.routes != nil && alert.RouteSummary == "" {
		callsign := strings.ToUpper(strings.TrimSpace(alert.Callsign))
		if callsign != "" {
			if route, found, routeErr := service.router.routes.CachedRoute(callsign); routeErr == nil && found {
				alert.RouteSummary = routeSummary(route)
			}
		}
	}
	units := policy.units
	message := render.SafeMessage(render.AlertWithUnits(alert, units), false)
	if alert.Type == domain.RuleInteresting {
		message = render.InterestingAlertMessageWithUnits(alert, units, false)
	}
	message = message.WithNonce(boundedNonce(alert.ID)).WithEnforceNonce(true)
	_, err = client.Rest.CreateMessage(snowflake.ID(policy.destination), message, rest.WithCtx(ctx))
	if err == nil && policy.cooldown > 0 {
		service.markDelivered(cooldownKey, alert.ObservedAt)
	}
	return err
}

func boundAlertDestination(bindings []storage.ChannelBinding, purpose string) (uint64, string) {
	for _, binding := range bindings {
		if binding.Purpose == purpose {
			return binding.ChannelID, purpose
		}
	}
	if purpose == "high-interest" {
		for _, binding := range bindings {
			if binding.Purpose == "interesting" {
				return binding.ChannelID, "interesting"
			}
		}
	}
	return 0, purpose
}

func alertDestination(alert domain.Alert) (purpose, category string) {
	purpose, category = "alerts", "watch"
	if alert.Priority == domain.AlertEmergency {
		return "emergencies", "emergency"
	}
	if alert.Type == domain.RuleInteresting {
		if alert.InterestingPriority {
			return "high-interest", "high-interest"
		}
		return "interesting", "interesting"
	}
	if alert.Type == domain.RuleTakeoff || alert.Type == domain.RuleLanding || alert.Type == domain.RuleApproach {
		return purpose, "movements"
	}
	if alert.Type == domain.RuleFeeder {
		return purpose, "feeder"
	}
	return purpose, category
}

func boundedNonce(value string) string {
	digest := sha256.Sum256([]byte(value))
	return fmt.Sprintf("%x", digest[:12])
}

func (service *GatewayService) inCooldown(key string, now time.Time, cooldown time.Duration) bool {
	service.cooldownMu.Lock()
	defer service.cooldownMu.Unlock()
	last := service.lastDelivered[key]
	return !last.IsZero() && now.Sub(last) < cooldown
}

func (service *GatewayService) markDelivered(key string, now time.Time) {
	service.cooldownMu.Lock()
	service.lastDelivered[key] = now
	if len(service.lastDelivered) > 10_000 {
		cutoff := now.Add(-24 * time.Hour)
		for candidate, delivered := range service.lastDelivered {
			if delivered.Before(cutoff) {
				delete(service.lastDelivered, candidate)
			}
		}
		if len(service.lastDelivered) > 10_000 {
			oldestKey := ""
			oldestAt := now
			for candidate, delivered := range service.lastDelivered {
				if oldestKey == "" || delivered.Before(oldestAt) {
					oldestKey, oldestAt = candidate, delivered
				}
			}
			delete(service.lastDelivered, oldestKey)
		}
	}
	service.cooldownMu.Unlock()
}

func (service *GatewayService) commandEvent(event *events.ApplicationCommandInteractionCreate) {
	started := time.Now()
	request, commandName := service.applicationCommandRequest(event)
	if (request.Name == "ask" || request.Name == "diagnose") && service.router.assistantLimits.duplicate("interaction:"+event.ID().String(), started) {
		return
	}
	responseOnce := &sync.Once{}
	beforeResponse := func() { responseOnce.Do(func() { service.observeInteractionHandler(started) }) }
	responder := eventResponder{create: event.CreateMessage, modal: event.Modal, beforeResponse: beforeResponse}
	observed := false
	defer func() {
		if !observed {
			service.observeInteraction(started)
		}
	}()
	if shouldDeferCommand(request) {
		beforeResponse()
		if err := event.DeferCreateMessage(deferredEphemeral(request)); err != nil {
			service.logInteractionError("command_defer", commandName, err)
			return
		}
		service.observeInteraction(started)
		observed = true
		updateResponse := deferredEditor(event.Client().Rest, event.ApplicationID(), event.Token())
		responder.create = func(message disgocord.MessageCreate, opts ...rest.RequestOpt) error {
			return updateResponse(messageUpdate(message), opts...)
		}
		responder.update = updateResponse
	}
	if err := service.router.HandleCommand(request, responder); err != nil {
		service.logInteractionError("command", commandName, err)
	}
}

func (service *GatewayService) applicationCommandRequest(event *events.ApplicationCommandInteractionCreate) (CommandRequest, string) {
	if event.Data.Type() == disgocord.ApplicationCommandTypeMessage {
		data := event.MessageCommandInteractionData()
		request := baseCommandRequest(event.ApplicationCommandInteraction, data.CommandName())
		if data.CommandName() == LookupAircraftCommand {
			request.Name = "aircraft"
			request.Strings["query"] = extractAircraftQuery(data.TargetMessage())
		} else if data.CommandName() == DeleteMessageCommand {
			target := data.TargetMessage()
			request.Name = "delete-message-context"
			request.IDs["message"] = uint64(target.ID)
			request.IDs["channel"] = uint64(target.ChannelID)
			request.IDs["author"] = uint64(target.Author.ID)
		}
		return request, data.CommandName()
	}
	data := event.SlashCommandInteractionData()
	return commandRequest(event.ApplicationCommandInteraction, data), data.CommandName()
}

type componentResponseMode uint8

const (
	respondDirectly componentResponseMode = iota
	deferPrivateReply
	deferComponentEdit
)

func (router *Router) componentResponse(request ComponentRequest) componentResponseMode {
	id, action, err := ParseCustomID(request.CustomID)
	if err != nil {
		return respondDirectly
	}
	if action == "control-confirm" || action == "control-cancel" {
		return deferPrivateReply
	}
	// Opening a modal must be the first response, including in admin DMs.
	if action == "find-airport" || (action == "airport" && len(request.Values) == 1 && request.Values[0] == "search") {
		return respondDirectly
	}
	if action == "watch" || (action == "aircraft-actions" && len(request.Values) == 1 && request.Values[0] == "watch") {
		return respondDirectly
	}
	if opensPrivateView(action) || action == "set-units" || action == "airport" || action == "route" || action == "track" || action == "aircraft-actions" {
		return deferPrivateReply
	}
	// Only the owner may edit the original response. Leave the actual
	// permission check (including the DM admin check) in HandleComponent.
	session, err := router.sessions.Get(id, request.UserID, router.resolveGuildID(request.GuildID), request.ChannelID)
	if err != nil {
		if request.GuildID == 0 {
			return deferPrivateReply
		}
		return respondDirectly
	}
	if request.GuildID == 0 {
		return deferComponentEdit
	}
	switch action {
	case "moderate-confirm", "delete-confirm", "watch-confirm":
		return deferComponentEdit
	case "zoom-in", "zoom-out", "traffic-filter":
		if session.View == "radar" {
			return deferComponentEdit
		}
	case "refresh", "airport-actions", "overview", "details", "weather-details", "airport-activity":
		if session.View == "airport" || session.View == "aircraft" || session.View == "radar" {
			return deferComponentEdit
		}
	}
	return respondDirectly
}

func (service *GatewayService) componentEvent(event *events.ComponentInteractionCreate) {
	started := time.Now()
	responseOnce := &sync.Once{}
	beforeResponse := func() { responseOnce.Do(func() { service.observeInteractionHandler(started) }) }
	request := ComponentRequest{MessageID: uint64(event.Message.ID), CustomID: event.Data.CustomID(), UserID: uint64(event.User().ID), GuildID: guildID(event.GuildID()), ChannelID: channelID(event.Channel())}
	if member := event.Member(); member != nil {
		request.Permissions = member.Permissions
		request.Administrator = member.Permissions.Has(disgocord.PermissionAdministrator)
		request.RoleIDs = make([]uint64, len(member.RoleIDs))
		for index, roleID := range member.RoleIDs {
			request.RoleIDs[index] = uint64(roleID)
		}
	}
	if data, ok := event.Data.(disgocord.StringSelectMenuInteractionData); ok {
		request.Values = append([]string(nil), data.Values...)
	}
	responder := eventResponder{create: event.CreateMessage, update: event.UpdateMessage, modal: event.Modal, beforeResponse: beforeResponse}
	switch service.router.componentResponse(request) {
	case deferComponentEdit:
		beforeResponse()
		if err := event.DeferUpdateMessage(); err != nil {
			service.logInteractionError("component_defer", request.CustomID, err)
			service.observeInteraction(started)
			return
		}
		service.observeInteraction(started)
		responder.update = deferredEditor(event.Client().Rest, event.ApplicationID(), event.Token())
		// A session can expire or be consumed after the initial ownership
		// check. In that case a rejection must not overwrite the shared card.
		responder.create = func(message disgocord.MessageCreate, opts ...rest.RequestOpt) error {
			_, err := event.Client().Rest.CreateFollowupMessage(event.ApplicationID(), event.Token(), message.WithEphemeral(true), opts...)
			return err
		}
	case deferPrivateReply:
		beforeResponse()
		if err := event.DeferCreateMessage(true); err != nil {
			service.logInteractionError("component_defer", request.CustomID, err)
			service.observeInteraction(started)
			return
		}
		service.observeInteraction(started)
		updateResponse := deferredEditor(event.Client().Rest, event.ApplicationID(), event.Token())
		responder.update = updateResponse
		responder.create = func(message disgocord.MessageCreate, opts ...rest.RequestOpt) error {
			return updateResponse(messageUpdate(message), opts...)
		}
	default:
		defer service.observeInteraction(started)
	}
	if err := service.router.HandleComponent(request, responder); err != nil {
		service.logInteractionError("component", request.CustomID, err)
	}
}

func (service *GatewayService) autocompleteEvent(event *events.AutocompleteInteractionCreate) {
	started := time.Now()
	defer service.observeInteraction(started)
	query := ""
	option := ""
	if focused := event.Data.Focused(); focused.Type == disgocord.ApplicationCommandOptionTypeString {
		query = focused.String()
		option = focused.Name
	}
	responder := eventResponder{autocomplete: event.AutocompleteResult, beforeResponse: func() { service.observeInteractionHandler(started) }}
	request := AutocompleteRequest{Feeder: event.Data.String("feeder"), Name: event.Data.CommandName, Option: option, Query: query, UserID: uint64(event.User().ID), GuildID: guildID(event.GuildID())}
	if event.Data.SubCommandName != nil {
		request.Subcommand = *event.Data.SubCommandName
	}
	if err := service.router.HandleAutocomplete(request, responder); err != nil {
		service.logInteractionError("autocomplete", event.Data.CommandName, err)
	}
}

func (service *GatewayService) modalEvent(event *events.ModalSubmitInteractionCreate) {
	started := time.Now()
	service.observeInteractionHandler(started)
	if err := event.DeferCreateMessage(true); err != nil {
		service.logInteractionError("modal_defer", event.Data.CustomID, err)
		return
	}
	service.observeInteraction(started)
	request := ModalRequest{
		CustomID: event.Data.CustomID, UserID: uint64(event.User().ID), GuildID: guildID(event.GuildID()), ChannelID: channelID(event.Channel()),
		Values: map[string]string{"label": event.Data.Text("label"), "cooldown": event.Data.Text("cooldown"), "reason": event.Data.Text("reason"), "airport": event.Data.Text("airport")},
	}
	edit := deferredEditor(event.Client().Rest, event.ApplicationID(), event.Token())
	responder := eventResponder{create: func(message disgocord.MessageCreate, opts ...rest.RequestOpt) error {
		return edit(messageUpdate(message), opts...)
	}, update: edit}
	if err := service.router.HandleModal(request, responder); err != nil {
		service.logInteractionError("modal", request.CustomID, err)
	}
}

func shouldDeferCommand(request CommandRequest) bool {
	return deferCommand(request) || request.GuildID == 0
}

func deferCommand(request CommandRequest) bool {
	switch request.Name {
	case "feeders":
		return request.Subcommand == "reliability"
	case "ask", "diagnose", "radar", "help", "dashboard", "preferences", "watch", "alerts", "settings", "reports", "audit", "moderation", "route", "airport", "aircraft", "airline":
		return true
	default:
		return false
	}
}

func deferredEphemeral(request CommandRequest) bool {
	switch request.Name {
	case "airport":
		return strings.TrimSpace(request.Strings["code"]) == ""
	case "diagnose", "radar", "help", "privacy", "dashboard", "preferences", "watch", "alerts", "settings", "moderation", "audit", "feeders":
		return true
	case "reports":
		return request.Subcommand != "generate"
	default:
		return false
	}
}

func (service *GatewayService) observeInteraction(started time.Time) {
	if service.interactionMetric != nil {
		service.interactionMetric(time.Since(started))
	}
}

func (service *GatewayService) observeInteractionHandler(started time.Time) {
	if service.interactionHandlerMetric != nil {
		service.interactionHandlerMetric(time.Since(started))
	}
}

func (service *GatewayService) logInteractionError(kind, name string, err error) {
	// Raw REST errors can include interaction tokens. A component ID may
	// identify a pending private approval.
	if strings.HasPrefix(kind, "component") || strings.HasPrefix(kind, "modal") {
		name = "private"
	}
	service.logger.Error("Discord interaction failed", "component", "discord", "event", "interaction_error", "kind", kind, "name", name, "error_type", fmt.Sprintf("%T", err))
}

func baseCommandRequest(interaction disgocord.ApplicationCommandInteraction, name string) CommandRequest {
	request := CommandRequest{
		Name: name, UserID: uint64(interaction.User().ID), GuildID: guildID(interaction.GuildID()), ChannelID: channelID(interaction.Channel()),
		Strings: map[string]string{}, Ints: map[string]int{}, Floats: map[string]float64{}, Bools: map[string]bool{}, IDs: map[string]uint64{},
	}
	if member := interaction.Member(); member != nil {
		request.Permissions = member.Permissions
		request.Administrator = member.Permissions.Has(disgocord.PermissionAdministrator)
		request.ManageGuild = member.Permissions.Has(disgocord.PermissionManageGuild) || request.Administrator
		request.RoleIDs = make([]uint64, len(member.RoleIDs))
		for index, roleID := range member.RoleIDs {
			request.RoleIDs[index] = uint64(roleID)
		}
	}
	return request
}

func commandRequest(interaction disgocord.ApplicationCommandInteraction, data disgocord.SlashCommandInteractionData) CommandRequest {
	request := baseCommandRequest(interaction, data.CommandName())
	if data.SubCommandName != nil {
		request.Subcommand = *data.SubCommandName
	}
	if data.SubCommandGroupName != nil {
		request.Group = *data.SubCommandGroupName
	}
	// disgo has already flattened the selected subcommand. Decode by type
	// so new options cannot silently disappear from the gateway request.
	for key, option := range data.Options {
		switch option.Type {
		case disgocord.ApplicationCommandOptionTypeString:
			request.Strings[key] = option.String()
		case disgocord.ApplicationCommandOptionTypeInt:
			request.Ints[key] = option.Int()
		case disgocord.ApplicationCommandOptionTypeFloat:
			request.Floats[key] = option.Float()
		case disgocord.ApplicationCommandOptionTypeBool:
			request.Bools[key] = option.Bool()
		case disgocord.ApplicationCommandOptionTypeChannel:
			request.IDs[key] = uint64(option.Snowflake())
		case disgocord.ApplicationCommandOptionTypeUser:
			if value, ok := data.OptUser(key); ok {
				request.IDs[key] = uint64(value.ID)
			}
		case disgocord.ApplicationCommandOptionTypeRole:
			if value, ok := data.OptRole(key); ok {
				request.IDs[key] = uint64(value.ID)
			}
		}
	}
	return request
}

// Use the same original interaction response for the fallback. A rejected
// attachment must not strand the user on a loading indicator or a stale plot.
// Ambiguous failures, e.g. a timeout, are never retried here.
func deferredEditor(api rest.Interactions, applicationID snowflake.ID, token string) func(disgocord.MessageUpdate, ...rest.RequestOpt) error {
	return func(update disgocord.MessageUpdate, opts ...rest.RequestOpt) error {
		_, err := api.UpdateInteractionResponse(applicationID, token, update, opts...)
		var apiErr *rest.Error
		if err == nil || len(update.Files) == 0 || update.Embeds == nil || !errors.As(err, &apiErr) {
			return err
		}
		switch apiErr.Code {
		case rest.JSONErrorCodeLackPermissionsToPerformAction, rest.JSONErrorCodeRequestEntityTooLarge, rest.JSONErrorCodeFileUploadedExceedsMaximumSize:
		default:
			return err
		}
		embeds := append([]disgocord.Embed(nil), (*update.Embeds)...)
		changed := false
		for i, card := range embeds {
			if card.Image == nil || !strings.HasPrefix(card.Image.URL, "attachment://") {
				continue
			}
			hint := "The image couldn’t be attached here."
			if card.Image.URL == "attachment://radar.png" {
				hint += " Open **Traffic list** for the same flights."
			}
			card.Image = nil
			card.Description += "\n" + hint
			embeds[i] = render.BoundEmbed(card)
			changed = true
		}
		if !changed {
			return err
		}
		// disgo may have populated the attachment list during multipart encoding.
		update.Attachments = &[]disgocord.AttachmentUpdate{}
		_, err = api.UpdateInteractionResponse(applicationID, token, update.ClearFiles().WithEmbeds(embeds...), opts...)
		return err
	}
}

type eventResponder struct {
	create         func(disgocord.MessageCreate, ...rest.RequestOpt) error
	update         func(disgocord.MessageUpdate, ...rest.RequestOpt) error
	modal          func(disgocord.ModalCreate, ...rest.RequestOpt) error
	autocomplete   func([]disgocord.AutocompleteChoice, ...rest.RequestOpt) error
	beforeResponse func()
}

func (responder eventResponder) CreateMessage(message disgocord.MessageCreate) error {
	if responder.create == nil {
		return errors.New("message response is unavailable for this interaction")
	}
	if responder.beforeResponse != nil {
		responder.beforeResponse()
	}
	return responder.create(message)
}

func (responder eventResponder) UpdateMessage(message disgocord.MessageUpdate) error {
	if responder.update == nil {
		return errors.New("message update is unavailable for this interaction")
	}
	if responder.beforeResponse != nil {
		responder.beforeResponse()
	}
	return responder.update(message)
}

func (responder eventResponder) ShowModal(modal disgocord.ModalCreate) error {
	if responder.modal == nil {
		return errors.New("modal response is unavailable for this interaction")
	}
	if responder.beforeResponse != nil {
		responder.beforeResponse()
	}
	return responder.modal(modal)
}

func (responder eventResponder) Autocomplete(choices []disgocord.AutocompleteChoice) error {
	if responder.autocomplete == nil {
		return errors.New("autocomplete response is unavailable for this interaction")
	}
	if responder.beforeResponse != nil {
		responder.beforeResponse()
	}
	return responder.autocomplete(choices)
}

func guildID(id *snowflake.ID) uint64 {
	if id == nil {
		return 0
	}
	return uint64(*id)
}

func channelID(channel disgocord.InteractionChannel) uint64 {
	if channel.MessageChannel == nil {
		return 0
	}
	return uint64(channel.ID())
}
