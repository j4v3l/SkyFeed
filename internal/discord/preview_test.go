package discord

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	d "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/airports"
	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/report"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/track"
	"github.com/j4v3l/SkyFeed/internal/weather/aviationweather"
)

//go:embed testdata/preview.html
var previewTemplate string

type previewRoutes struct{ catalogRouteStub }

func (previewRoutes) CachedRoute(callsign string) (domain.Route, bool, error) {
	from, to := "KDEN", "KOKC"
	if strings.HasPrefix(callsign, "ALT") {
		from, to = "KOKC", "KDFW"
	}
	return domain.Route{Callsign: callsign, Origin: catalogAirport(from), Destination: catalogAirport(to), Source: domain.DataSourceADSBLOL, PlausibilityKnown: true, Plausible: true, Attribution: "Route by adsb.lol"}, true, nil
}

type previewWeather struct{ now time.Time }

func (p previewWeather) Lookup(_ context.Context, code string) (aviationweather.Observation, error) {
	return aviationweather.Observation{
		RequestedICAO: code, ReportingICAO: code,
		METAR:          code + " 201951Z 18012KT 10SM SCT055 23/10 A3004",
		TAF:            "TAF " + code + " 201740Z 2018/2118 18012KT P6SM SCT055 FM210200 17006KT P6SM FEW060",
		FlightCategory: "VFR", METARStatus: "available", TAFStatus: "available",
		ObservedAt: p.now.Add(-9 * time.Minute), FetchedAt: p.now.Add(-2 * time.Minute),
		Attribution: "AviationWeather.gov", HasWind: true, WindDirectionDegrees: 180, WindSpeedKts: 12,
		HasTemperature: true, TemperatureC: 23, HasDewpoint: true, DewpointC: 10, HasVisibility: true, VisibilitySM: 10,
		HasAltimeter: true, AltimeterInHg: 30.04, Clouds: []aviationweather.CloudLayer{{Cover: "SCT", BaseFeet: 5500, HasBase: true}},
	}, nil
}

// The track store expires samples against the wall clock. Display the same
// relative spans against the gallery's fixed (synthetic) observation time.
type previewTracks struct {
	*track.Store
	offset time.Duration
}

func (p previewTracks) Plot(code string) ([]byte, track.Summary, error) {
	data, summary, err := p.Store.Plot(code)
	summary.From = summary.From.Add(p.offset)
	summary.To = summary.To.Add(p.offset)
	return data, summary, err
}

func (p previewTracks) Coverage(code string) []track.CoverageSpan {
	spans := p.Store.Coverage(code)
	for i := range spans {
		spans[i].From = spans[i].From.Add(p.offset)
		spans[i].Through = spans[i].Through.Add(p.offset)
	}
	return spans
}

// The receiver, flight identifiers, observations and reports are synthetic.
// Neither the preview nor its tests can connect to a Discord gateway.
func previewFixture(t *testing.T) (*Router, *domain.Snapshot, domain.AirportActivity) {
	t.Helper()
	r, s, db := testBoard(t)
	now := r.now()
	if err := db.UpsertUserPreference(t.Context(), storage.UserPreference{GuildID: 42, UserID: 7, Units: "aviation"}); err != nil {
		t.Fatal(err)
	}
	r.SetRoutes(previewRoutes{})
	r.SetWeather(previewWeather{now})
	center := catalogAirport("KOKC")
	s.Aircraft = nil
	s.ByICAO = map[string]int{}
	s.ActiveProvider = domain.ProviderReadsb
	s.Statistics.MessageRate = 148.6
	s.Statistics.MaxRangeNM = 92.4
	s.FetchedAt = now.Add(-2 * time.Second)
	s.Health.Aircraft.LastSuccess = s.FetchedAt
	s.Health.Receiver.LastSuccess = now.Add(-12 * time.Second)
	s.Health.Stats.LastSuccess = now.Add(-7 * time.Second)
	s.Receiver.Refresh = time.Second
	s.Receiver.HasPosition = true
	s.Receiver.Latitude, s.Receiver.Longitude = center.Latitude, center.Longitude
	s.Receiver.Version = "readsb"
	flights := []struct {
		call, kind              string
		nm, deg, heading, speed float64
		altitude, rate          int
	}{
		{"SKY204", "A320", 4.2, 17, 184, 152, 2600, -750},
		{"ALT862", "B738", 7.6, 128, 130, 223, 5200, 1700},
		{"N72QX", "C172", 10.2, 228, 44, 114, 3900, 0},
		{"BAY417", "E175", 12.7, 309, 133, 202, 6200, -1100},
		{"FLX708", "CRJ9", 14.4, 87, 271, 258, 7600, -1250},
		{"ALT903", "B739", 16, 172, 175, 314, 12300, 1600},
		{"SKY625", "A321", 18, 35, 218, 333, 14900, -900},
		{"N40RT", "C208", 22, 268, 96, 154, 7200, 0},
		{"JET81", "GLF6", 23.5, 335, 263, 449, 39500, 0},
		{"TAX4", "C172", 1.1, 108, 182, 8, 0, 0},
	}
	for i, f := range flights {
		id := fmt.Sprintf("A1B%03X", i+1)
		rad := f.deg * math.Pi / 180
		a := domain.Aircraft{
			ICAO: id, Callsign: f.call, Registration: fmt.Sprintf("N%dSF", 321+i), AircraftType: f.kind, Provider: domain.ProviderReadsb,
			HasPosition: true, Latitude: center.Latitude + f.nm*math.Cos(rad)/60, Longitude: center.Longitude + f.nm*math.Sin(rad)/(60*math.Cos(center.Latitude*math.Pi/180)),
			HasDistance: true, DistanceNM: f.nm, BearingDegrees: f.deg, HasTrack: true, TrackDegrees: f.heading,
			HasAltitude: true, AltitudeFeet: f.altitude, HasVerticalRate: true, VerticalRateFPM: f.rate, HasGroundSpeed: true, GroundSpeedKts: f.speed,
			Seen: time.Duration(i%4) * time.Second, OnGround: f.altitude == 0, Squawk: "4252", Messages: 400 + uint64(i*31), HasRSSI: true, RSSI: -18 + float64(i),
		}
		s.Aircraft = append(s.Aircraft, a)
		s.ByICAO[id] = i
	}
	activity := domain.AirportActivity{AirportCode: center.ICAO, Configured: true, UpdatedAt: s.FetchedAt}
	for i, phase := range []domain.MovementPhase{domain.MovementApproach, domain.MovementDeparture} {
		a := s.Aircraft[i]
		activity.Movements = append(activity.Movements, domain.AirportMovement{Phase: phase, ICAO: a.ICAO, Callsign: a.Callsign, ObservedAt: s.FetchedAt, Confidence: 89, DistanceNM: a.DistanceNM, HasDistance: true, BearingDegrees: a.BearingDegrees, AltitudeFeet: a.AltitudeFeet, HasAltitude: true, VerticalRateFPM: a.VerticalRateFPM, HasVerticalRate: true, GroundSpeedKts: a.GroundSpeedKts, HasGroundSpeed: true, Evidence: "Three consecutive observations"})
	}
	r.SetAirportActivity(activityStub{activity})
	// Show the same automatic selection and feeder transitions as the app,
	// using the public airport itself as a fictional receiver.
	manager := state.NewFeederManager(time.Second)
	for _, d := range []domain.FeederDescriptor{
		{ID: domain.FeederLocal, DisplayName: "Oklahoma City", SourceKind: domain.FeederSourceLocal, Enabled: true},
		{ID: "north", DisplayName: "North station", SourceKind: domain.FeederSourceAgent, Enabled: true},
	} {
		if err := manager.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	selected, ok := airports.Nearest(s.Receiver)
	if !ok || selected.ICAO != "KOKC" {
		t.Fatal("wrong sample airport")
	}
	manager.SetLocalAirport(selected)
	if !manager.Publish(domain.FeederLocal, s) {
		t.Fatal("invalid sample traffic")
	}
	if !manager.Publish("north", &domain.Snapshot{FetchedAt: s.FetchedAt, PublishedAt: now, Health: s.Health}) {
		t.Fatal("invalid secondary station")
	}
	manager.Rebuild()
	r.snapshots = manager
	r.privacy.AutomaticAirport = true
	r.privacy.PublicAirportCode = ""
	history := track.NewStore()
	sample := time.Now().UTC()
	for n := 24; n >= 0; n-- {
		batch := append([]domain.Aircraft(nil), s.Aircraft...)
		for i, a := range batch {
			t := float64(n) / 24
			angle := a.TrackDegrees * math.Pi / 180
			batch[i].Latitude -= .23 * t * math.Cos(angle)
			batch[i].Longitude -= .23*t*math.Sin(angle) + .08*t*t
			batch[i].AltitudeFeet -= int(t * float64(a.VerticalRateFPM) * 2.5)
			batch[i].DistanceNM += t * 8
			switch {
			case n > 16:
				batch[i].SeenBy = []domain.FeederID{"north"}
			case n > 8:
				batch[i].SeenBy = []domain.FeederID{domain.FeederLocal, "north"}
			default:
				batch[i].SeenBy = []domain.FeederID{domain.FeederLocal}
			}
		}
		history.Observe(&domain.Snapshot{PublishedAt: sample.Add(-time.Duration(n) * 10 * time.Second), Aircraft: batch})
	}
	r.SetTracks(previewTracks{history, now.Sub(sample)})
	return r, s, activity
}

type previewCard struct {
	Embed   d.Embed             `json:"embed"`
	Rows    []d.LayoutComponent `json:"rows"`
	Private bool                `json:"private"`
	Image   string              `json:"image,omitempty"`
	Alt     string              `json:"alt,omitempty"`
}

func previewUpdate(t *testing.T, rec *responseRecorder, private bool) d.MessageCreate {
	t.Helper()
	if len(rec.updated) != 1 || rec.updated[0].Embeds == nil {
		t.Fatal("expected a card update")
	}
	change := rec.updated[0]
	m := d.NewMessageCreate().WithEmbeds((*change.Embeds)...).WithEphemeral(private).WithFiles(change.Files...)
	if change.Components != nil {
		m.Components = *change.Components
	}
	return m
}

// Set SKYFEED_PREVIEW_OUT to export the same offline fixtures used by this
// contract test. Files and controls come from actual bot responses.
func TestCardPreview(t *testing.T) {
	output := os.Getenv("SKYFEED_PREVIEW_OUT")
	r, s, activity := previewFixture(t)
	now := r.now()
	airport := r.referenceAirport(domain.FeederLocal)
	weather := r.lookupWeatherView(airport.ICAO)
	cards := make(map[string]previewCard)
	add := func(name string, m d.MessageCreate) {
		t.Helper()
		if len(m.Embeds) != 1 || strings.Contains(m.Embeds[0].Title, "Error") {
			t.Fatalf("unexpected card %s: %v", name, m.Embeds)
		}
		assertDiscordLimits(t, name, m)
		card := previewCard{Embed: m.Embeds[0], Rows: m.Components, Private: m.Flags&d.MessageFlagEphemeral != 0}
		if len(m.Files) != 0 {
			payload, err := io.ReadAll(m.Files[0].Reader)
			if err != nil {
				t.Fatal(err)
			}
			if len(payload) > 1<<20 {
				t.Fatalf("oversized image on %s", name)
			}
			card.Alt = m.Files[0].Description
			card.Image = "data:image/png;base64," + base64.StdEncoding.EncodeToString(payload)
		}
		cards[name] = card
	}
	public := func(embed d.Embed) d.MessageCreate { return render.SafeMessage(embed, false) }
	add("live", boardControls(public(render.LiveBoard(s, airport, weather, activity, domain.UnitsAviation, now)), "dashboard"))
	add("leaders", boardControls(public(render.FlightLeaders(s, report.SelectLiveLeaders(s, now), domain.UnitsAviation, now)), "flight-leaders"))
	add("movement", public(render.AlertWithUnits(domain.Alert{Type: domain.RuleApproach, AircraftICAO: "A1B001", Callsign: "SKY204", Description: "SKY204 appears to be approaching KOKC.", RouteSummary: "KDEN → KOKC", ObservedAt: now, Observation: domain.AlertObservation{DistanceNM: 4.2, HasDistance: true, AltitudeFeet: 2600, HasAltitude: true, GroundSpeedKts: 152, HasGroundSpeed: true}}, domain.UnitsAviation)))
	add("status", commandCard(t, r, CommandRequest{Name: "status"}))
	add("privacy", commandCard(t, r, CommandRequest{Name: "privacy"}))
	guide := commandCard(t, r, CommandRequest{Name: "help", ManageGuild: true})
	add("help", guide)
	menu, found := selectMenuWithOption(guide, "home")
	if !found {
		t.Fatal("missing guide menu")
	}
	for _, topic := range render.GuideTopics(true)[1:] {
		res := clickCard(t, r, ComponentRequest{CustomID: menu.CustomID, Permissions: d.PermissionManageGuild, Values: []string{topic.ID}})
		add("help/"+topic.ID, previewUpdate(t, res, true))
	}
	codes := []string{"KOKC", "KDEN", "KDFW", "KJFK", "KBOS", "EGLL", "EGKK", "LFPG", "SBGR", "CYUL", "RJTT", "YSSY", "OMDB", "EHAM", "KSFO"}
	for _, opt := range r.airportOptions(Session{Query: "KOKC", FeederID: domain.FeederLocal}) {
		codes = append(codes, opt.Value)
	}
	for _, code := range codes {
		if _, ok := cards["airport/"+code]; ok {
			continue
		}
		msg := commandCard(t, r, CommandRequest{Name: "airport", Strings: map[string]string{"code": code}})
		add("airport/"+code, msg)
		for _, key := range []string{"weather-details", "activity"} {
			if action, ok := selectMenuWithOption(msg, key); ok {
				res := clickCard(t, r, ComponentRequest{CustomID: action.CustomID, Values: []string{key}})
				add("airport/"+code+"/"+key, previewUpdate(t, res, false))
			}
		}
	}
	radii := []int{25}
	if output != "" {
		radii = []int{1, 2, 5, 10, 15, 25, 50, 100, 150, 250}
	}
	for _, radius := range radii {
		for _, mode := range trafficModes {
			suffix := fmt.Sprint(radius)
			if mode.id != "all" {
				suffix += "-" + mode.id
			}
			req := CommandRequest{Name: "radar", Strings: map[string]string{"filter": mode.id}, Floats: map[string]float64{"radius-nm": float64(radius)}}
			add("radar/"+suffix, commandCard(t, r, req))
			req.Name = "traffic"
			traffic := commandCard(t, r, req)
			add("traffic/"+suffix, traffic)
			if next, ok := buttonByLabel(traffic, "Next"); ok {
				add("traffic/"+suffix+"/2", previewUpdate(t, clickCard(t, r, ComponentRequest{CustomID: next.CustomID}), false))
			}
		}
	}
	for _, view := range []string{"nearby", "dashboard"} {
		for _, order := range []string{"distance", "altitude", "callsign", "speed", "messages", "signal"} {
			msg := commandCard(t, r, CommandRequest{Name: view, Subcommand: "show"})
			if sort, ok := selectMenuWithOption(msg, order); ok {
				msg = previewUpdate(t, clickCard(t, r, ComponentRequest{CustomID: sort.CustomID, Values: []string{order}}), view == "dashboard")
			}
			add(view+"/"+order, msg)
			if next, ok := buttonByLabel(msg, "Next"); ok {
				add(view+"/"+order+"/2", previewUpdate(t, clickCard(t, r, ComponentRequest{CustomID: next.CustomID}), view == "dashboard"))
			}
		}
	}
	for _, a := range s.Aircraft {
		msg := commandCard(t, r, CommandRequest{Name: "aircraft", Strings: map[string]string{"query": a.ICAO}})
		add("flight/"+a.ICAO, msg)
		add("detail/"+a.ICAO, previewUpdate(t, clickCard(t, r, ComponentRequest{CustomID: idForButton(t, msg, "Details")}), false))
		actions, ok := selectMenuWithOption(msg, "route")
		if !ok {
			t.Fatal("missing route action")
		}
		for _, key := range []string{"route", "track", "handoffs"} {
			result := clickCard(t, r, ComponentRequest{CustomID: actions.CustomID, Values: []string{key}})
			if len(result.created) != 1 {
				t.Fatal("missing aircraft action response")
			}
			if key == "handoffs" && len(result.created[0].Embeds[0].Fields) != 3 {
				t.Fatal("missing sample handoff history")
			}
			add(key+"/"+a.ICAO, result.created[0])
		}
	}
	if output == "" {
		return
	}
	data, err := json.Marshal(cards)
	if err != nil {
		t.Fatal(err)
	}
	html := strings.Replace(previewTemplate, "__SKYFEED_CARDS__", string(data), 1)
	html = strings.ReplaceAll(html, "__SKYFEED_TIME__", fmt.Sprint(now.Unix()))
	if err = os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(output, []byte(html), 0644); err != nil {
		t.Fatal(err)
	}
	t.Logf("Wrote %d sample card states to %s", len(cards), output)
}

func assertDiscordLimits(t *testing.T, label string, m d.MessageCreate) {
	t.Helper()
	length := func(s string) int { return len([]rune(s)) }
	if len(m.Components) > 5 {
		t.Fatalf("too many rows on %s", label)
	}
	seen := map[string]bool{}
	for _, layout := range m.Components {
		row := layout.(d.ActionRowComponent)
		if len(row.Components) < 1 || len(row.Components) > 5 {
			t.Fatalf("invalid row on %s", label)
		}
		for _, child := range row.Components {
			var id string
			switch item := child.(type) {
			case d.ButtonComponent:
				if length(item.Label) > 80 {
					t.Fatal(label, "long button")
				}
				if item.URL != "" {
					continue
				}
				id = item.CustomID
			case d.StringSelectMenuComponent:
				id = item.CustomID
				if len(row.Components) != 1 || len(item.Options) < 1 || len(item.Options) > 25 || length(item.Placeholder) > 150 {
					t.Fatal(label, "invalid select")
				}
				used := map[string]bool{}
				for _, o := range item.Options {
					if length(o.Label) < 1 || length(o.Label) > 100 || length(o.Value) < 1 || length(o.Value) > 100 || length(o.Description) > 100 || used[o.Value] {
						t.Fatalf("%s invalid option %q", label, o.Label)
					}
					used[o.Value] = true
				}
			default:
				t.Fatalf("unrecognized component in %s", label)
			}
			if _, _, err := ParseCustomID(id); err != nil || seen[id] {
				t.Fatal(label, "bad control ID")
			}
			seen[id] = true
		}
	}
	for _, e := range m.Embeds {
		count := length(e.Title) + length(e.Description)
		if e.Footer != nil {
			count += length(e.Footer.Text)
		}
		for _, field := range e.Fields {
			if field.Name == "" || field.Value == "" || length(field.Name) > 256 || length(field.Value) > 1024 {
				t.Fatalf("%s invalid field %q", label, field.Name)
			}
			count += length(field.Name) + length(field.Value)
		}
		if count > 6000 || len(e.Fields) > 25 || length(e.Title) > 256 || length(e.Description) > 4096 {
			t.Fatal(label, "oversize embed")
		}
	}
}
