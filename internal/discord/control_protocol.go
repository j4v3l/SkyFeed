package discord

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
)

// ControlProtocol is independent from Discord's command schema and the public
// health API. All snowflakes are decimal strings on this boundary.
const ControlProtocol = 1
const controlPageSize = 20

var (
	controlSections      = []string{"channels", "defaults", "roles", "alerts", "reports", "watches"}
	roleTiers            = []string{"admin", "operator", "moderator"}
	channelPurposes      = []string{"live", "alerts", "emergencies", "interesting", "high-interest", "reports", "admin", "moderation"}
	testPurposes         = []string{"alerts", "emergencies", "interesting", "high-interest", "reports", "admin"}
	alertCategories      = []string{"watch", "emergency", "feeder", "interesting", "high-interest", "movements"}
	controlToken         = regexp.MustCompile("^[A-Za-z0-9_-]{16,64}$")
	errBadRequest        = errors.New("invalid")
	errForbidden         = errors.New("forbidden")
	errUnavailable       = errors.New("unavailable")
	errLocked            = errors.New("managed")
	errDestination       = errors.New("destination")
	errDuplicateSchedule = errors.New("duplicateSchedule")
	errApproval          = errors.New("approval")
	errExpired           = errors.New("expired")
	errConflict          = errors.New("conflict")
)

type ControlRequest struct {
	Op        string         `json:"op"`
	Proof     string         `json:"proof,omitempty"`
	Section   string         `json:"section,omitempty"`
	List      string         `json:"list,omitempty"`
	Search    string         `json:"search,omitempty"`
	Page      int            `json:"page,omitempty"`
	ItemID    string         `json:"itemId,omitempty"`
	Revision  int64          `json:"revision,omitempty"`
	RequestID string         `json:"requestId,omitempty"`
	RoleID    string         `json:"roleId,omitempty"`
	ChannelID string         `json:"channelId,omitempty"`
	Change    *ControlChange `json:"change,omitempty"`
	Emergency bool           `json:"emergency,omitempty"`
	Deletion  bool           `json:"deletion,omitempty"`
	Confirm   bool           `json:"confirm,omitempty"`
}

// The exact field sets below distinguish explicit empty values from omitted
// ones. In particular, migration must name all three tiers, even when empty.
type ControlChange struct {
	Kind              string `json:"kind"`
	Purpose           string `json:"purpose,omitempty"`
	ChannelID         string `json:"channelId,omitempty"`
	Tier              string `json:"tier,omitempty"`
	RoleID            string `json:"roleId,omitempty"`
	Value             string `json:"value,omitempty"`
	Category          string `json:"category,omitempty"`
	Enabled           bool   `json:"enabled,omitempty"`
	Cooldown          int    `json:"cooldown,omitempty"`
	Cadence           string `json:"cadence,omitempty"`
	ID                string `json:"id,omitempty"`
	Rule              string `json:"rule,omitempty"`
	Feeder            string `json:"feeder,omitempty"`
	Admin             string `json:"admin,omitempty"`
	Operator          string `json:"operator,omitempty"`
	Moderator         string `json:"moderator,omitempty"`
	RecordedAdmin     string `json:"recordedAdmin,omitempty"`
	RecordedOperator  string `json:"recordedOperator,omitempty"`
	RecordedModerator string `json:"recordedModerator,omitempty"`
}

var changeContracts = map[string]struct{ section, fields string }{
	"channel":          {"channels", "purpose channelId"},
	"test":             {"channels", "purpose channelId"},
	"role":             {"roles", "tier roleId"},
	"migration":        {"roles", "admin operator moderator recordedAdmin recordedOperator recordedModerator"},
	"cancelMigration":  {"roles", ""},
	"confirmMigration": {"roles", ""},
	"units":            {"defaults", "value"},
	"feeder":           {"defaults", "value"},
	"layout":           {"defaults", "value"},
	"alert":            {"alerts", "category enabled cooldown channelId"},
	"pause":            {"alerts", "enabled"},
	"mutes":            {"alerts", "value"},
	"schedule":         {"reports", "cadence channelId"},
	"editSchedule":     {"reports", "id enabled cadence channelId"},
	"scheduleState":    {"reports", "id enabled"},
	"removeSchedule":   {"reports", "id"},
	"watch":            {"watches", "rule value feeder"},
	"editWatch":        {"watches", "id enabled rule value feeder"},
	"watchState":       {"watches", "id enabled"},
	"removeWatch":      {"watches", "id"},
}

type ControlRow struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Value       string   `json:"value,omitempty"`
	Display     string   `json:"display"`
	Detail      string   `json:"detail,omitempty"`
	Missing     []string `json:"missing,omitempty"`
	Locked      bool     `json:"locked,omitempty"`
	Managed     bool     `json:"managed,omitempty"`
	Configured  string   `json:"configured,omitempty"`
	Recorded    string   `json:"recorded,omitempty"`
	Proposed    string   `json:"proposed,omitempty"`
	Enabled     bool     `json:"enabled"`
	Cooldown    int      `json:"cooldown"`
	Effective   string   `json:"effective,omitempty"`
	CanTest     bool     `json:"canTest,omitempty"`
	Unavailable bool     `json:"unavailable,omitempty"`
}

type ControlChoice struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Detail   string `json:"detail,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

type PermissionFinding struct {
	Command string `json:"command"`
	Tier    string `json:"tier"`
	Member  string `json:"member"`
	Bot     string `json:"bot"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
}

type ControlDiff struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type ControlReview struct {
	Title     string        `json:"title"`
	Changes   []ControlDiff `json:"changes"`
	Notes     []string      `json:"notes,omitempty"`
	Emergency bool          `json:"emergency,omitempty"`
	Deletion  bool          `json:"deletion,omitempty"`
	Discord   bool          `json:"discord,omitempty"`
	Test      bool          `json:"test,omitempty"`
	ExpiresAt string        `json:"expiresAt,omitempty"`
}

type ControlLimits struct {
	PageSize    int      `json:"pageSize"`
	CooldownMin int      `json:"cooldownMin"`
	CooldownMax int      `json:"cooldownMax"`
	WatchLength int      `json:"watchLength"`
	Units       []string `json:"units"`
	Layouts     []string `json:"layouts"`
	Cadences    []string `json:"cadences"`
	Rules       []string `json:"rules"`
	Editable    []string `json:"editable,omitempty"`
}

type ControlResponse struct {
	Version        int                 `json:"version"`
	Status         string              `json:"status"`
	Error          string              `json:"error,omitempty"`
	Ready          bool                `json:"ready"`
	Station        string              `json:"station,omitempty"`
	Proof          string              `json:"proof,omitempty"`
	Challenge      string              `json:"challenge,omitempty"`
	RequestID      string              `json:"requestId,omitempty"`
	ExpiresAt      string              `json:"expiresAt,omitempty"`
	ReadAt         string              `json:"readAt,omitempty"`
	Server         string              `json:"server,omitempty"`
	GuildID        string              `json:"guildId,omitempty"`
	Account        string              `json:"account,omitempty"`
	MemberID       string              `json:"memberId,omitempty"`
	Revision       int64               `json:"revision,omitempty"`
	Sections       []string            `json:"sections,omitempty"`
	Writes         []string            `json:"writes,omitempty"`
	Ownership      map[string]string   `json:"ownership,omitempty"`
	Limits         *ControlLimits      `json:"limits,omitempty"`
	Items          []ControlRow        `json:"items,omitempty"`
	ItemID         string              `json:"itemId,omitempty"`
	Item           *ControlRow         `json:"item,omitempty"`
	Choices        []ControlChoice     `json:"choices,omitempty"`
	Findings       []PermissionFinding `json:"findings,omitempty"`
	More           bool                `json:"more,omitempty"`
	Review         *ControlReview      `json:"review,omitempty"`
	Migration      string              `json:"migration,omitempty"`
	CanMigrate     bool                `json:"canMigrate,omitempty"`
	CanConfirm     bool                `json:"canConfirm,omitempty"`
	CanManageRoles bool                `json:"canManageRoles,omitempty"`
	CanPause       bool                `json:"canPause,omitempty"`
}

// Reject unknown keys, duplicate names, nulls and case aliases. json.Unmarshal
// alone accepts all four. The web process independently validates its input.
func exactObject(data []byte, required, optional string) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, errBadRequest
	}
	fields := make(map[string]json.RawMessage)
	allowed := strings.Fields(required + " " + optional)
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		if err != nil || !ok || fields[name] != nil || !slices.Contains(allowed, name) {
			return nil, errBadRequest
		}
		var v json.RawMessage
		if d.Decode(&v) != nil || string(v) == "null" {
			return nil, errBadRequest
		}
		fields[name] = v
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return nil, errBadRequest
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errBadRequest
	}
	for _, key := range strings.Fields(required) {
		if fields[key] == nil {
			return nil, errBadRequest
		}
	}
	return fields, nil
}

func DecodeControlRequest(data []byte) (ControlRequest, error) {
	var r ControlRequest
	if len(data) > 8192 || json.Unmarshal(data, &r) != nil {
		return r, errBadRequest
	}
	fields, optional := "op proof", ""
	switch r.Op {
	case "capabilities", "link":
		fields = "op"
	case "unlink", "linkStatus":
	case "settings":
		fields += " section"
		optional = "page itemId"
	case "choices":
		fields += " section list"
		optional = "page search"
	case "permissions":
		fields += " roleId channelId"
	case "preview":
		fields += " revision change"
	case "apply":
		fields += " revision requestId"
		optional = "emergency deletion"
	case "sendTest":
		fields += " revision requestId confirm"
	case "result", "cancel":
		fields += " requestId"
	default:
		return r, errBadRequest
	}
	raw, err := exactObject(data, fields, optional)
	if err != nil {
		return r, err
	}
	if raw["proof"] != nil && !controlToken.MatchString(r.Proof) || raw["requestId"] != nil && !controlToken.MatchString(r.RequestID) ||
		raw["section"] != nil && !slices.Contains(controlSections, r.Section) || raw["revision"] != nil && r.Revision < 1 ||
		r.Page < 0 || r.Page > 5000 || len(r.Search) > 128 {
		return r, errBadRequest
	}
	if raw["itemId"] != nil {
		if _, err = parseID(r.ItemID, false); err != nil || (r.Section != "watches" && r.Section != "reports") {
			return r, errBadRequest
		}
	}
	if r.Change != nil {
		c, ok := changeContracts[r.Change.Kind]
		if !ok {
			return r, errBadRequest
		}
		if _, err = exactObject(raw["change"], "kind "+c.fields, ""); err != nil {
			return r, err
		}
	}
	return r, nil
}
