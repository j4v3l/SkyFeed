package discord

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

// A plan is a short-lived evaluation of the current state. Only the typed
// input and a value-only review are retained between requests. Rebuild the
// plan under the revision lock before applying it.
type settingPlan struct {
	review      ControlReview
	write       func(storage.SettingsTx) (int64, error)
	testChannel uint64
	watch       *domain.WatchRule
}

func (p *settingPlan) diff(field, before, after string) {
	p.review.Changes = append(p.review.Changes, ControlDiff{Field: field, Before: before, After: after})
}
func (p *settingPlan) note(text string) {
	if text != "" {
		p.review.Notes = append(p.review.Notes, text)
	}
}

func (v settingsView) plan(ctx context.Context, r storage.SettingsReader, c ControlChange) (settingPlan, error) {
	var p settingPlan
	if c.Kind != "pause" && c.Kind != "mutes" && !v.allowed(changeContracts[c.Kind].section) {
		return p, errForbidden
	}
	switch c.Kind {
	case "channel", "test":
		return v.routePlan(ctx, c)
	case "role", "migration", "cancelMigration", "confirmMigration":
		return v.rolePlan(ctx, c)
	case "units", "layout", "feeder", "pause", "mutes":
		return v.defaultPlan(ctx, c)
	case "alert":
		return v.alertPlan(ctx, c)
	case "schedule", "editSchedule", "scheduleState", "removeSchedule":
		return v.reportPlan(ctx, c)
	case "watch", "editWatch", "watchState", "removeWatch":
		return v.watchPlan(ctx, r, c)
	default:
		return p, errBadRequest
	}
}

func (v settingsView) routePlan(ctx context.Context, c ControlChange) (settingPlan, error) {
	var p settingPlan
	a := v.access
	id, err := parseID(c.ChannelID, c.Kind == "channel")
	if err != nil || !slices.Contains(channelPurposes, c.Purpose) {
		return p, errBadRequest
	}
	if id != 0 {
		if err = a.destination(id, c.Purpose); err != nil {
			return p, err
		}
	}
	old := v.channelID(c.Purpose)
	if old == 0 && id == 0 {
		return p, errBadRequest
	}
	if c.Kind == "test" {
		if id != old || !slices.Contains(testPurposes, c.Purpose) {
			return p, errDestination
		}
		p.review.Title = "Send one test to " + a.channelLabel(id)
		p.review.Test = true
		p.testChannel = id
		p.diff(settingNames[c.Purpose], "No test", "One message · "+a.channelLabel(id))
		p.note("This sends a real embed with mentions disabled. If delivery is uncertain, check Discord before starting another test.")
		return p, nil
	}
	p.review.Title = settingNames[c.Purpose] + " channel"
	p.diff("Channel", a.channelLabel(old), a.channelLabel(id))
	next := v
	next.channels = slices.DeleteFunc(slices.Clone(v.channels), func(b storage.ChannelBinding) bool { return b.Purpose == c.Purpose })
	if id == 0 {
		p.review.Title = "Clear " + settingNames[c.Purpose] + " channel"
		p.review.Deletion = true
		p.note("This removes only the binding. Existing Discord posts stay in place.")
		p.write = func(tx storage.SettingsTx) (int64, error) {
			return 0, tx.DeleteChannelBinding(ctx, a.GuildID, c.Purpose)
		}
	} else {
		p.note("SkyFeed can view the channel, send messages and embed links.")
		updated := storage.ChannelBinding{GuildID: a.GuildID, ChannelID: id, Purpose: c.Purpose}
		next.channels = append(next.channels, updated)
		p.write = func(tx storage.SettingsTx) (int64, error) { return 0, tx.UpsertChannelBinding(ctx, updated) }
	}
	// Explain fallbacks and overrides explicitly, even when a new binding
	// leaves actual delivery unchanged.
	showFallback := false
	for _, category := range alertCategories {
		cfg := v.alert(category)
		oldID, oldVia := v.effective(cfg)
		newID, newVia := next.effective(cfg)
		if cfg.Enabled && oldID != 0 && newID == 0 {
			p.note(settingNames[category] + " will have no destination and delivery will stop.")
		}
		if cfg.Enabled && (oldID != newID || oldVia != newVia) && (categoryPurpose(category) != c.Purpose || oldVia != newVia) {
			if oldID != newID && newID != 0 && a.destination(newID, categoryPurpose(category)) != nil {
				return p, errDestination
			}
			showFallback = true
			p.diff(settingNames[category]+" fallback", a.channelLabel(oldID), a.channelLabel(newID))
		}
	}
	p.note(next.routeSummary(c.Purpose, !showFallback))
	if c.Purpose == "emergencies" && id != old {
		p.review.Emergency = true
		p.note("This changes the emergency channel. Check the effective destination and any category override.")
	}
	return p, nil
}

func (v settingsView) defaultPlan(ctx context.Context, c ControlChange) (settingPlan, error) {
	var p settingPlan
	if !v.allowed("defaults") {
		return p, errForbidden
	}
	s := v.guild
	s.UpdatedAt = time.Time{}
	p.review.Title = settingNames[c.Kind]
	switch c.Kind {
	case "units":
		u, ok := domain.ParseUnitSystem(c.Value)
		if !ok {
			return p, errBadRequest
		}
		p.diff("Unit system", s.Units, string(u))
		p.note("Members with personal units keep their choices.")
		s.Units = string(u)
	case "layout":
		if !slices.Contains(managementLimits().Layouts, c.Value) {
			return p, errBadRequest
		}
		p.diff("Shared live message", s.LiveLayout, c.Value)
		p.note("The next refresh keeps emergency signals visible. Personal dashboards stay unchanged.")
		s.LiveLayout = c.Value
	case "feeder":
		id := domain.FeederID(c.Value)
		label, ok := v.feeder(id)
		if !ok {
			return p, errBadRequest
		}
		old, _ := v.feeder(s.DefaultFeederID)
		p.review.Title = "Default feeder"
		p.diff("Feeder", old+" ("+string(s.DefaultFeederID)+")", label+" ("+string(id)+")")
		s.DefaultFeederID = id
	case "pause":
		p.diff("Pause routine alerts", onOff(s.AlertsPaused), onOff(c.Enabled))
		p.note("Emergency alerts that are enabled still fire. Scheduled reports continue.")
		s.AlertsPaused = c.Enabled
	case "mutes":
		if len(c.Value) > 20480 {
			return p, errBadRequest
		}
		for _, code := range strings.Split(c.Value, ",") {
			if c.Value != "" && !squawkPattern.MatchString(strings.TrimSpace(code)) {
				return p, errBadRequest
			}
		}
		value := strings.Join(splitMutedSquawks(c.Value), ",")
		p.diff("Routine squawk watches", orNone(s.MutedSquawks), orNone(value))
		p.note("Emergency delivery ignores these mutes.")
		s.MutedSquawks = value
	default:
		return p, errBadRequest
	}
	p.write = func(tx storage.SettingsTx) (int64, error) { return 0, tx.UpsertGuildSettings(ctx, s) }
	return p, nil
}

func (v settingsView) alertPlan(ctx context.Context, c ControlChange) (settingPlan, error) {
	var p settingPlan
	limits := managementLimits()
	id, err := parseID(c.ChannelID, true)
	if err != nil || !slices.Contains(alertCategories, c.Category) || c.Cooldown < limits.CooldownMin || c.Cooldown > limits.CooldownMax {
		return p, errBadRequest
	}
	a := v.access
	before := v.alert(c.Category)
	after := storage.AlertConfig{GuildID: a.GuildID, Category: c.Category, Enabled: c.Enabled, Destination: id, Cooldown: time.Duration(c.Cooldown) * time.Minute}
	if c.Category == "emergency" {
		// Preserve the stored value for downgrade compatibility. Emergency
		// delivery does not use a category cooldown, so it is never editable.
		after.Cooldown = before.Cooldown
		p.review.Emergency = true
		p.note("Emergency signals bypass routine pauses and mutes. Disabling this category stops emergency notifications.")
	}
	was, via := v.effective(before)
	now, route := v.effective(after)
	if id != 0 && id != before.Destination || c.Enabled && now != 0 {
		if err = a.destination(now, categoryPurpose(c.Category)); err != nil {
			return p, err
		}
	}
	if now == 0 {
		if c.Enabled && (before.Destination != 0 || c.Category == "emergency") {
			return p, errDestination
		}
		p.note("No destination has been configured. Nothing will be delivered until a channel is selected.")
	}
	p.review.Title = settingNames[c.Category]
	if before.Enabled != after.Enabled || before.Cooldown != after.Cooldown {
		p.diff("Delivery", alertDescription(before), alertDescription(after))
	} else {
		p.note("Delivery stays " + strings.ToLower(alertDescription(after)) + ".")
	}
	p.diff("Destination", a.channelLabel(was)+" · "+via, a.channelLabel(now)+" · "+route)
	if v.guild.AlertsPaused && c.Category != "emergency" {
		p.note("Routine delivery is currently paused.")
	}
	p.write = func(tx storage.SettingsTx) (int64, error) { return 0, tx.UpsertAlertConfig(ctx, after) }
	return p, nil
}

func (v settingsView) reportPlan(ctx context.Context, c ControlChange) (settingPlan, error) {
	var p settingPlan
	a := v.access
	var schedule storage.ReportSchedule
	if c.Kind == "schedule" {
		id, err := parseID(c.ChannelID, false)
		if err != nil || !slices.Contains(managementLimits().Cadences, c.Cadence) {
			return p, errBadRequest
		}
		schedule = storage.ReportSchedule{GuildID: a.GuildID, Cadence: c.Cadence, Destination: id, Enabled: true}
		for _, x := range v.schedules {
			if x.Cadence == c.Cadence && x.Destination == id {
				schedule = x
				break
			}
		}
		if schedule.ID == 0 && len(v.schedules) >= 100 {
			return p, errBadRequest
		}
		c.Enabled = true
	} else {
		id, err := parseID(c.ID, false)
		if err != nil {
			return p, err
		}
		for _, x := range v.schedules {
			if uint64(x.ID) == id {
				schedule = x
				break
			}
		}
		if schedule.ID == 0 {
			return p, errBadRequest
		}
	}
	p.review.Title = settingNames[schedule.Cadence] + " report"
	dest := a.channelLabel(schedule.Destination)
	if c.Kind == "removeSchedule" {
		p.review.Deletion = true
		p.diff("Schedule", dest+" · "+onOff(schedule.Enabled), "Removed")
		p.write = func(tx storage.SettingsTx) (int64, error) {
			return schedule.ID, tx.DeleteReport(ctx, a.GuildID, schedule.ID)
		}
		return p, nil
	}
	if c.Kind == "editSchedule" {
		id, err := parseID(c.ChannelID, false)
		if err != nil || !slices.Contains(managementLimits().Cadences, c.Cadence) {
			return p, errBadRequest
		}
		if (c.Enabled || id != schedule.Destination) && a.destination(id, "reports") != nil {
			return p, errDestination
		}
		for _, x := range v.schedules {
			if x.ID != schedule.ID && x.Cadence == c.Cadence && x.Destination == id {
				return p, errDuplicateSchedule
			}
		}
		p.review.Title = "Report schedule"
		p.diff("Frequency and destination", settingNames[schedule.Cadence]+" · "+dest, settingNames[c.Cadence]+" · "+a.channelLabel(id))
		if schedule.Enabled != c.Enabled {
			p.diff("Delivery", onOff(schedule.Enabled), onOff(c.Enabled))
		}
		if schedule.Cadence != c.Cadence {
			p.note("The new frequency starts at the next UTC report boundary. This change sends no report.")
		} else {
			p.note("The last delivery time is preserved. This change sends no report.")
		}
		schedule.Cadence, schedule.Destination, schedule.Enabled = c.Cadence, id, c.Enabled
		p.write = func(tx storage.SettingsTx) (int64, error) { return schedule.ID, tx.UpdateReportSchedule(ctx, schedule) }
		return p, nil
	}
	if c.Enabled && a.destination(schedule.Destination, "reports") != nil {
		return p, errDestination
	}
	before := onOff(schedule.Enabled)
	if schedule.ID == 0 {
		before = "Not scheduled"
	}
	p.diff(dest, before, onOff(c.Enabled))
	schedule.Enabled = c.Enabled
	schedule.UpdatedAt = time.Time{}
	p.note("Delivery uses the bot’s UTC report schedule. This review sends no report.")
	p.write = func(tx storage.SettingsTx) (int64, error) {
		saved, err := tx.UpsertReportSchedule(ctx, schedule)
		return saved.ID, err
	}
	return p, nil
}

func watchCondition(rule domain.WatchRule) string {
	name := map[domain.RuleType]string{
		domain.RuleICAO: "ICAO address", domain.RuleRegistration: "Registration", domain.RuleCallsign: "Callsign",
		domain.RuleCallsignPrefix: "Callsign prefix", domain.RuleSquawk: "Squawk code", domain.RuleOperator: "Operator",
		domain.RuleOwner: "Owner", domain.RuleAircraftType: "Aircraft type",
	}[rule.Type]
	if name == "" {
		name = string(rule.Type)
	}
	return name + " · " + rule.Value
}

func (v settingsView) watchPlan(ctx context.Context, r storage.SettingsReader, c ControlChange) (settingPlan, error) {
	var p settingPlan
	a := v.access
	if c.Kind == "watch" || c.Kind == "editWatch" {
		name, ok := v.feeder(domain.FeederID(c.Feeder))
		if !ok || strings.IndexFunc(c.Value, unicode.IsControl) >= 0 {
			return p, errBadRequest
		}
		rule, err := watchDraft(CommandRequest{GuildID: a.GuildID, UserID: a.actor(), Strings: map[string]string{"kind": c.Rule, "value": c.Value, "feeder": c.Feeder}, Bools: map[string]bool{"server": true}})
		if err != nil {
			return p, errBadRequest
		}
		if c.Kind == "editWatch" {
			id, err := parseID(c.ID, false)
			if err != nil {
				return p, err
			}
			old, found, err := r.ServerWatch(ctx, a.GuildID, int64(id))
			if err != nil {
				return p, err
			}
			if !found || !old.ServerScope || !validRuleType(old.Type) {
				return p, errBadRequest
			}
			// Keep the author, ID, cooldown and history. Recompute the
			// observation requirement when switching the kind of match.
			rule.ID, rule.UserID, rule.Cooldown, rule.Enabled = old.ID, old.UserID, old.Cooldown, c.Enabled
			if rule.Type == old.Type {
				rule.MinimumObservations, rule.BestEffortEnrichment = old.MinimumObservations, old.BestEffortEnrichment
			}
			oldName, _ := v.feeder(old.FeederScope)
			p.review.Title = "Server watch #" + c.ID
			p.diff("Match", watchCondition(old), watchCondition(rule))
			if rule.FeederScope != old.FeederScope {
				p.diff("Feeder", oldName, name)
			}
			if old.Enabled != c.Enabled {
				p.diff("Watch", onOff(old.Enabled), onOff(c.Enabled))
			}
			p.note("This updates the existing server watch. The preview sends no alert.")
			p.watch = &rule
			p.write = func(tx storage.SettingsTx) (int64, error) { return rule.ID, tx.UpdateWatchRule(ctx, rule) }
			return p, nil
		}
		p.review.Title = "New server watch"
		p.diff(name, "No rule", watchCondition(rule))
		p.note("Server-wide · 15 min watch cooldown. No alert is sent by this preview.")
		p.watch = &rule
		p.write = func(tx storage.SettingsTx) (int64, error) {
			saved, err := tx.CreateWatchRule(ctx, rule)
			return saved.ID, err
		}
		return p, nil
	}
	id, err := parseID(c.ID, false)
	if err != nil {
		return p, err
	}
	rule, found, err := r.ServerWatch(ctx, a.GuildID, int64(id))
	if err != nil {
		return p, err
	}
	if !found || !rule.ServerScope {
		return p, errBadRequest
	}
	p.review.Title = "Server watch #" + c.ID
	label := watchCondition(rule)
	if c.Kind == "removeWatch" {
		p.review.Deletion = true
		p.diff(label, onOff(rule.Enabled), "Removed")
		p.note("Removing this rule also clears its alert history. You can disable it instead.")
		p.write = func(tx storage.SettingsTx) (int64, error) {
			return rule.ID, tx.DeleteWatchRule(ctx, rule.ID, a.GuildID)
		}
		return p, nil
	}
	if _, ok := v.feeder(rule.FeederScope); c.Enabled && !ok {
		return p, errBadRequest
	}
	p.diff(label, onOff(rule.Enabled), onOff(c.Enabled))
	rule.Enabled = c.Enabled
	p.write = func(tx storage.SettingsTx) (int64, error) { return rule.ID, tx.UpdateWatchRule(ctx, rule) }
	return p, nil
}
