package discord

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	d "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

var settingNames = map[string]string{
	"admin": "Administration", "operator": "Operator", "moderator": "Moderator", "live": "Live message",
	"alerts": "General alerts", "emergencies": "Emergencies", "interesting": "Interesting aircraft",
	"high-interest": "High-interest aircraft", "reports": "Reports", "moderation": "Moderation log",
	"watch": "Watch matches", "emergency": "Emergency signals", "feeder": "Feeder health", "movements": "Airport movements",
	"pause": "Routine pause", "mutes": "Muted squawks", "units": "Default units", "layout": "Live message layout",
	"daily": "Daily", "weekly": "Weekly",
}

func managementLimits() *ControlLimits {
	return &ControlLimits{PageSize: controlPageSize, CooldownMin: 0, CooldownMax: 1440, WatchLength: 64,
		Units: []string{"imperial", "aviation", "metric"}, Layouts: []string{"standard", "compact"},
		Cadences: []string{"daily", "weekly"},
		Editable: []string{"reports", "watches"},
		Rules:    []string{string(domain.RuleICAO), string(domain.RuleRegistration), string(domain.RuleCallsign), string(domain.RuleCallsignPrefix), string(domain.RuleSquawk), string(domain.RuleOperator), string(domain.RuleOwner), string(domain.RuleAircraftType)}}
}

type settingsView struct {
	access    GuildAccess
	owner     storage.RoleOwnership
	guild     storage.GuildSettings
	roles     []storage.RoleBinding
	state     storage.RoleTransition
	channels  []storage.ChannelBinding
	alerts    []storage.AlertConfig
	feeders   []storage.Feeder
	schedules []storage.ReportSchedule
}

// All reads in this view share one SQLite snapshot. Authorization precedes
// loading section details. No personal preferences or raw database rows cross
// the protocol boundary.
func loadSettings(ctx context.Context, r storage.SettingsReader, a GuildAccess, owner storage.RoleOwnership, section string) (settingsView, error) {
	v := settingsView{access: a, owner: owner}
	var err error
	if v.roles, err = r.RoleBindings(ctx, a.GuildID); err != nil {
		return v, err
	}
	if len(v.allowedSections()) == 0 || section != "" && !v.allowed(section) {
		return v, errForbidden
	}
	if v.guild, err = r.GuildSettings(ctx, a.GuildID); err != nil {
		return v, err
	}
	switch section {
	case "roles":
		v.state, err = r.RoleTransition(ctx, a.GuildID)
	case "channels", "alerts":
		v.channels, err = r.ChannelBindings(ctx, a.GuildID)
		if err == nil {
			v.alerts, err = r.AlertConfigs(ctx, a.GuildID)
		}
	case "defaults", "watches":
		v.feeders, err = r.Feeders(ctx, a.GuildID, domain.MaxCommunityFeeders+2)
	case "reports":
		v.schedules, err = r.ReportPage(ctx, a.GuildID, 100, 0)
	}
	return v, err
}

func (v settingsView) allowed(section string) bool {
	switch section {
	case "roles", "channels", "defaults":
		return v.access.allowed(v.roles, "admin")
	case "alerts", "watches", "reports":
		return v.access.allowed(v.roles, "operator")
	default:
		return false
	}
}
func (v settingsView) allowedSections() []string {
	var sections []string
	for _, name := range controlSections {
		if v.allowed(name) {
			sections = append(sections, name)
		}
	}
	return sections
}

func (v settingsView) canManageRoles() bool {
	return v.allowed("roles") && v.access.permissions().Has(d.PermissionManageRoles)
}

func (v settingsView) canMigrate() bool {
	return v.canManageRoles() && !v.owner.Managed && v.owner.BackupID != "" && v.state.Phase == "" && v.owner.Pins != (storage.RoleSet{})
}

func (v settingsView) canConfirm() bool {
	return v.owner.Managed && v.canManageRoles() && v.state.Phase == "trial" && v.state.Starts == 2 && v.access.recovery() &&
		v.owner.BackupID != "" && v.owner.BackupID == v.state.Review.BackupID && storage.Roles(v.roles) == v.state.Review.Target
}

func (v settingsView) feeder(id domain.FeederID) (string, bool) {
	if id == domain.FeederAll {
		return "All feeders", true
	}
	for _, f := range v.feeders {
		if f.GuildID == v.guild.GuildID && f.Descriptor.ID == id && f.Descriptor.Enabled &&
			(f.Descriptor.SourceKind == domain.FeederSourceLocal || len(f.PublicKey) == 32) {
			return f.Descriptor.DisplayName, true
		}
	}
	return "Feeder unavailable", false
}

func (v settingsView) channelID(purpose string) uint64 {
	for _, b := range v.channels {
		if b.Purpose == purpose {
			return b.ChannelID
		}
	}
	return 0
}

func (v settingsView) alert(category string) storage.AlertConfig {
	for _, c := range v.alerts {
		if c.Category == category {
			return c
		}
	}
	// The delivery path has no extra category cooldown until one is saved.
	return storage.AlertConfig{GuildID: v.guild.GuildID, Category: category, Enabled: true}
}

func categoryPurpose(category string) string {
	switch category {
	case "emergency":
		return "emergencies"
	case "interesting", "high-interest":
		return category
	default:
		return "alerts"
	}
}

func (v settingsView) effective(c storage.AlertConfig) (uint64, string) {
	if c.Destination != 0 {
		return c.Destination, "Category override"
	}
	id, purpose := boundAlertDestination(v.channels, categoryPurpose(c.Category))
	return id, settingNames[purpose]
}

// Routing notes describe exceptions. The binding itself is already shown
// alongside the setting, so repeat it only when it has a different effect.
func (v settingsView) routeSummary(purpose string, includeFallback bool) string {
	switch purpose {
	case "reports":
		return "Scheduled reports keep their own destinations."
	case "live":
		return "The bot refreshes this post automatically. Changing channels leaves the old post in place."
	}
	var notes, shared []string
	for _, category := range alertCategories {
		c := v.alert(category)
		fallback := category == "high-interest" && v.channelID("high-interest") == 0
		if categoryPurpose(category) != purpose && !(fallback && purpose == "interesting") {
			continue
		}
		label := settingNames[category]
		switch {
		case !c.Enabled:
			notes = append(notes, label+" alerts are off.")
		case c.Destination != 0:
			notes = append(notes, label+" override → "+v.access.channelLabel(c.Destination)+".")
		case includeFallback && fallback && purpose == "high-interest" && v.channelID("interesting") != 0:
			notes = append(notes, "Falls back to "+v.access.channelLabel(v.channelID("interesting"))+".")
		case includeFallback && fallback && purpose == "interesting":
			notes = append(notes, "Also used for high-interest aircraft unless a separate channel is set.")
		case purpose == "alerts":
			shared = append(shared, strings.ToLower(label))
		}
	}
	if len(shared) != 0 {
		notes = append([]string{"Used for " + strings.Join(shared, ", ") + "."}, notes...)
	}
	return strings.Join(notes, " ")
}

func (v settingsView) roleRows(out *ControlResponse) {
	a := v.access
	out.Migration = v.state.Phase
	if v.state.Phase == "trial" {
		out.Migration = fmt.Sprintf("trial%d", v.state.Starts)
	}
	out.CanMigrate, out.CanConfirm, out.CanManageRoles = v.canMigrate(), v.canConfirm(), v.canManageRoles()
	roles := storage.Roles(v.roles)
	for _, tier := range roleTiers {
		id, pin := roles.ID(tier), v.owner.Pins.ID(tier)
		row := ControlRow{Key: tier, Label: settingNames[tier], Value: decimal(id), Display: a.roleLabel(id), Configured: decimal(pin), Managed: pin != 0,
			Locked: v.owner.Locked(tier, v.state) || !out.CanManageRoles, Detail: roleCommands(tier)}
		if tier == "admin" {
			row.Label = "Admin"
		}
		if v.owner.BackupID != "" {
			row.Recorded = a.roleLabel(v.owner.Recorded.ID(tier))
		}
		if v.state.Phase == "trial" || v.state.Phase == "reviewed" {
			row.Proposed = a.roleLabel(v.state.Review.Target.ID(tier))
		}
		if role, ok := a.role(id); ok {
			p := memberPermissions(snowflake.ID(a.GuildID), a.Roles, []snowflake.ID{role.ID})
			if !p.Has(d.PermissionManageGuild) {
				row.Missing = append(row.Missing, "Manage Server")
			}
			if tier == "admin" && !p.Has(d.PermissionManageRoles) {
				row.Missing = append(row.Missing, "Manage Roles for bindings")
			}
			if tierRank(tier) >= 2 && !p.Has(d.PermissionModerateMembers) {
				row.Missing = append(row.Missing, "Moderate Members for timeouts")
			}
		}
		out.Items = append(out.Items, row)
	}
}

func (v settingsView) rows(ctx context.Context, r storage.SettingsReader, q ControlRequest, out *ControlResponse) error {
	a := v.access
	if q.Page != 0 && q.Section != "reports" && q.Section != "watches" {
		return errBadRequest
	}
	switch q.Section {
	case "roles":
		v.roleRows(out)
	case "channels":
		for _, p := range channelPurposes {
			id := v.channelID(p)
			row := ControlRow{Key: p, Label: settingNames[p], Value: a.visibleID(id), Display: a.channelLabel(id), Detail: v.routeSummary(p, true)}
			if id != 0 {
				row.Unavailable = row.Value == ""
				row.Missing = a.missing(id, p)
			}
			row.CanTest = id != 0 && len(row.Missing) == 0 && slices.Contains(testPurposes, p)
			out.Items = append(out.Items, row)
		}
	case "defaults":
		name, _ := v.feeder(v.guild.DefaultFeederID)
		out.Items = []ControlRow{
			{Key: "units", Label: "Default units", Value: v.guild.Units, Display: v.guild.Units, Detail: "Applies to shared messages and new members."},
			{Key: "feeder", Label: "Default feeder", Value: string(v.guild.DefaultFeederID), Display: name, Detail: "Only approved, active sources are available."},
			{Key: "layout", Label: "Live message layout", Value: v.guild.LiveLayout, Display: v.guild.LiveLayout, Detail: "The host sets the refresh interval. Changing that interval requires a restart."},
		}
	case "alerts":
		out.CanPause = v.allowed("defaults")
		out.Items = []ControlRow{
			{Key: "pause", Label: "Routine pause", Enabled: v.guild.AlertsPaused, Display: onOff(v.guild.AlertsPaused), Detail: "Stops watch matches, feeder alerts and routine aircraft updates.", Locked: !out.CanPause},
			{Key: "mutes", Label: "Muted squawks", Value: v.guild.MutedSquawks, Display: orNone(v.guild.MutedSquawks), Detail: "Only affects routine squawk watches.", Locked: !out.CanPause},
		}
		for _, category := range alertCategories {
			c := v.alert(category)
			id, via := v.effective(c)
			row := ControlRow{Key: category, Label: settingNames[category], Value: a.visibleID(c.Destination), Display: alertDescription(c), Detail: via,
				Enabled: c.Enabled, Cooldown: int(c.Cooldown / time.Minute), Effective: a.channelLabel(id)}
			if c.Destination != 0 && row.Value == "" {
				row.Unavailable = true
				row.Detail += " · unavailable"
			}
			if id != 0 {
				row.Missing = a.missing(id, categoryPurpose(category))
			}
			out.Items = append(out.Items, row)
		}
	case "reports":
		row := func(x storage.ReportSchedule) ControlRow {
			return ControlRow{Key: decimal(uint64(x.ID)), Value: a.visibleID(x.Destination), Label: settingNames[x.Cadence], Display: a.channelLabel(x.Destination), Enabled: x.Enabled, Missing: a.missing(x.Destination, "reports")}
		}
		for _, x := range v.schedules {
			out.Items = append(out.Items, row(x))
		}
		out.Items, out.More = controlPage(out.Items, q.Page)
		if q.ItemID != "" {
			id, err := parseID(q.ItemID, false)
			if err != nil {
				return err
			}
			x, ok, err := r.ReportByID(ctx, a.GuildID, int64(id))
			if err != nil {
				return err
			}
			out.ItemID = q.ItemID
			if ok {
				saved := row(x)
				out.Item = &saved
			}
		}
	case "watches":
		rows, err := r.ServerWatchPage(ctx, a.GuildID, controlPageSize+1, q.Page*controlPageSize)
		if err != nil {
			return err
		}
		row := func(x domain.WatchRule) ControlRow {
			name, _ := v.feeder(x.FeederScope)
			return ControlRow{Key: decimal(uint64(x.ID)), Label: string(x.Type), Display: x.Value, Value: string(x.FeederScope), Enabled: x.Enabled, Detail: name}
		}
		out.More = len(rows) > controlPageSize
		for _, x := range rows[:min(len(rows), controlPageSize)] {
			out.Items = append(out.Items, row(x))
		}
		if q.ItemID != "" {
			id, err := parseID(q.ItemID, false)
			if err != nil {
				return err
			}
			x, ok, err := r.ServerWatch(ctx, a.GuildID, int64(id))
			if err != nil {
				return err
			}
			out.ItemID = q.ItemID
			if ok {
				saved := row(x)
				out.Item = &saved
			}
		}
	default:
		return errBadRequest
	}
	return nil
}

func alertDescription(c storage.AlertConfig) string {
	if c.Category == "emergency" {
		return onOff(c.Enabled) + " · bypasses pauses and cooldowns"
	}
	if c.Cooldown == 0 {
		return onOff(c.Enabled) + " · no category cooldown"
	}
	return fmt.Sprintf("%s · %d min cooldown", onOff(c.Enabled), int(c.Cooldown/time.Minute))
}

func onOff(b bool) string {
	if b {
		return "On"
	}
	return "Off"
}
func orNone(s string) string {
	if s == "" {
		return "None"
	}
	return s
}

func controlPage[T any](items []T, page int) ([]T, bool) {
	start := min(page*controlPageSize, len(items))
	end := min(start+controlPageSize, len(items))
	return items[start:end], end < len(items)
}

func (v settingsView) choices(q ControlRequest, out *ControlResponse) error {
	a := v.access
	search := strings.ToLower(strings.TrimSpace(q.Search))
	labels := make(map[string]int)
	add := func(c ControlChoice) {
		labels[c.Label]++
		if search == "" || strings.Contains(strings.ToLower(c.Label), search) || strings.Contains(c.ID, search) {
			out.Choices = append(out.Choices, c)
		}
	}
	switch q.List {
	case "roles", "bindings":
		if q.Section != "roles" {
			return errForbidden
		}
		for _, role := range a.Roles {
			id := uint64(role.ID)
			if id == 0 || id == a.GuildID || q.List == "bindings" && !a.bindable(id) {
				continue
			}
			add(ControlChoice{ID: decimal(id), Label: "@" + role.Name})
		}
	case "channels", "live", "reports":
		if !slices.Contains([]string{"channels", "alerts", "reports", "roles"}, q.Section) {
			return errForbidden
		}
		purpose := q.List
		if q.Section == "reports" {
			purpose = "reports"
		}
		for _, ch := range a.Channels {
			if ch == nil {
				continue
			}
			id := uint64(ch.ID())
			if _, visible := a.channel(id); !visible {
				continue
			}
			missing := a.missing(id, purpose)
			choice := ControlChoice{ID: decimal(id), Label: "#" + ch.Name(), Detail: "Can post embeds"}
			if len(missing) > 0 {
				choice.Detail = "Missing " + strings.Join(missing, ", ")
				choice.Disabled = q.Section != "roles"
			}
			add(choice)
		}
	case "feeders":
		if q.Section != "defaults" && q.Section != "watches" {
			return errForbidden
		}
		add(ControlChoice{ID: "all", Label: "All feeders"})
		for _, f := range v.feeders {
			id := f.Descriptor.ID
			if name, ok := v.feeder(id); ok {
				add(ControlChoice{ID: string(id), Label: name})
			}
		}
	default:
		return errBadRequest
	}
	slices.SortFunc(out.Choices, func(a, b ControlChoice) int {
		if a.Label == b.Label {
			return strings.Compare(a.ID, b.ID)
		}
		return strings.Compare(a.Label, b.Label)
	})
	out.Choices, out.More = controlPage(out.Choices, q.Page)
	// Discord permits duplicate names. Count before search and paging so
	// disambiguation stays stable even when a match is on the next page.
	for i := range out.Choices {
		c := &out.Choices[i]
		if labels[c.Label] > 1 {
			c.Label += " · " + c.ID
		}
	}
	return nil
}
