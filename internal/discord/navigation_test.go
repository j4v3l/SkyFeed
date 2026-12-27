package discord

import (
	"context"
	"image/png"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	d "github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/privacy"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
	"github.com/j4v3l/SkyFeed/internal/weather/aviationweather"
)

func testBoard(t *testing.T) (*Router, *domain.Snapshot, *sqlite.Store) {
	t.Helper()
	ctx := t.Context()
	now := time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)
	snap := testSnapshot(now)
	center := catalogAirport("KOKC")
	for i := range snap.Aircraft {
		a := &snap.Aircraft[i]
		a.HasPosition = true
		a.Latitude, a.Longitude = center.Latitude+.1*float64(i+1), center.Longitude
	}
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "preview.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.EnsureGuild(ctx, 42); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(snapshotStub{snap}, NewSessionManager(1000, 900, time.Minute), 42, now.Add(-time.Hour))
	router.SetRepository(db)
	router.now = func() time.Time { return now }
	router.SetPrivacyDisclosure(privacy.NewDisclosure([]string{"readsb"}, "KOKC", 50, nil, nil))
	return router, snap, db
}

func commandCard(t *testing.T, r *Router, req CommandRequest) d.MessageCreate {
	t.Helper()
	req.UserID, req.GuildID, req.ChannelID = 7, 42, 99
	recorder := &responseRecorder{}
	if err := r.HandleCommand(req, recorder); err != nil {
		t.Fatal(err)
	}
	if len(recorder.created) != 1 || len(recorder.created[0].Embeds) != 1 {
		t.Fatalf("expected one card from %s", req.Name)
	}
	return recorder.created[0]
}

func clickCard(t *testing.T, r *Router, request ComponentRequest) *responseRecorder {
	t.Helper()
	request.GuildID = 42
	if request.ChannelID == 0 {
		request.ChannelID = 99
	}
	if request.UserID == 0 {
		request.UserID = 7
	}
	recorder := &responseRecorder{}
	if err := r.HandleComponent(request, recorder); err != nil {
		t.Fatal(err)
	}
	return recorder
}

func idForButton(t *testing.T, msg d.MessageCreate, label string) string {
	t.Helper()
	button, ok := buttonByLabel(msg, label)
	if !ok {
		t.Fatalf("missing %s", label)
	}
	return button.CustomID
}

func TestBoardOnlyOpensPrivateResponsesFromBoundPost(t *testing.T) {
	r, _, db := testBoard(t)
	for _, tc := range [][2]string{{"dashboard", "live"}, {"flight-leaders", "reports"}} {
		ctx := context.Background()
		if err := db.UpsertChannelBinding(ctx, storage.ChannelBinding{GuildID: 42, ChannelID: 99, Purpose: tc[1], UpdatedAt: r.now()}); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertMessageBinding(ctx, storage.MessageBinding{GuildID: 42, ChannelID: 99, MessageID: 100, Purpose: tc[0]}); err != nil {
			t.Fatal(err)
		}
		msg := boardControls(d.NewMessageCreate(), tc[0])
		for _, label := range []string{"Radar", "Flights", "Airport", "Help"} {
			req := ComponentRequest{MessageID: 100, CustomID: idForButton(t, msg, label)}
			got := clickCard(t, r, req)
			if len(got.created) != 1 || len(got.updated) != 0 || got.created[0].Flags&d.MessageFlagEphemeral == 0 || strings.Contains(got.created[0].Embeds[0].Title, "Error") {
				t.Fatalf("%s %s did not open a private view", tc[0], label)
			}
			req.MessageID = 101
			rejected := clickCard(t, r, req)
			assertPrivateRejection(t, rejected)
			if !strings.Contains(rejected.created[0].Embeds[0].Description, "no longer active") {
				t.Fatal("old post accepted")
			}
		}
		if err := db.UpsertChannelBinding(ctx, storage.ChannelBinding{GuildID: 42, ChannelID: 1001, Purpose: tc[1], UpdatedAt: r.now()}); err != nil {
			t.Fatal(err)
		}
		if got := clickCard(t, r, ComponentRequest{MessageID: 100, CustomID: idForButton(t, msg, "Flights")}); !strings.Contains(got.created[0].Embeds[0].Description, "no longer active") {
			t.Fatal("previous channel accepted")
		}
	}
}

func TestFlightPickerUsesOfferedPageAndExactICAO(t *testing.T) {
	r, s, _ := testBoard(t)
	msg := commandCard(t, r, CommandRequest{Name: "nearby", Ints: map[string]int{"limit": 1}})
	menu, ok := selectMenuWithOption(msg, "ABC123")
	if !ok || len(menu.Options) != 1 {
		t.Fatal("flight picker not scoped to page")
	}
	pick := func(user uint64, value string) *responseRecorder {
		return clickCard(t, r, ComponentRequest{CustomID: menu.CustomID, UserID: user, Values: []string{value}})
	}
	for _, bad := range []*responseRecorder{pick(8, "ABC123"), pick(7, "DEF456"), pick(7, "")} {
		assertPrivateRejection(t, bad)
		if !strings.Contains(bad.created[0].Embeds[0].Title, "Error") {
			t.Fatal("unauthorized selection accepted")
		}
	}
	if got := pick(7, "ABC123"); len(got.updated) != 0 || got.created[0].Flags&d.MessageFlagEphemeral == 0 || !strings.Contains(got.created[0].Embeds[0].Title, "SKY123") {
		t.Fatal("flight did not open privately")
	}
	if got := clickCard(t, r, ComponentRequest{CustomID: idForButton(t, msg, "Next")}); len(got.updated) != 1 {
		t.Fatal("no next page")
	}
	if got := pick(7, "ABC123"); !strings.Contains(got.created[0].Embeds[0].Description, "current page") {
		t.Fatal("prior option accepted")
	}
	delete(s.ByICAO, "DEF456")
	s.Aircraft[0].Callsign = "DEF456"
	if got := pick(7, "DEF456"); !strings.Contains(got.created[0].Embeds[0].Description, "left coverage") {
		t.Fatal("matched callsign instead of selected ICAO")
	}
}

func TestGuideAuthorizationAndPersonalControls(t *testing.T) {
	r, _, _ := testBoard(t)
	msg := commandCard(t, r, CommandRequest{Name: "help", ManageGuild: true})
	if msg.Flags&d.MessageFlagEphemeral == 0 || !deferredEphemeral(CommandRequest{Name: "help"}) {
		t.Fatal("guide was public")
	}
	menu, ok := selectMenuWithOption(msg, "admin")
	if !ok {
		t.Fatal("missing admin guide")
	}
	lost := clickCard(t, r, ComponentRequest{CustomID: menu.CustomID, Values: []string{"admin"}})
	assertPrivateRejection(t, lost)
	if len(lost.updated) != 0 {
		t.Fatal("privilege loss ignored")
	}
	personal := clickCard(t, r, ComponentRequest{CustomID: menu.CustomID, Values: []string{"personal"}})
	if len(personal.updated) != 1 || personal.updated[0].Components == nil {
		t.Fatal("no guide response")
	}
	updated := d.NewMessageCreate().WithComponents((*personal.updated[0].Components)...)
	if _, ok := selectMenuWithOption(updated, "admin"); ok {
		t.Fatal("stale admin option")
	}
	units, ok := selectMenuWithOption(updated, "metric")
	if !ok {
		t.Fatal("no units menu")
	}
	for _, user := range []uint64{9, 7} {
		clickCard(t, r, ComponentRequest{CustomID: units.CustomID, UserID: user, Values: []string{"metric"}})
	}
	if r.effectiveUnits(42, 7) != domain.UnitsMetric || r.effectiveUnits(42, 9) == domain.UnitsMetric {
		t.Fatal("wrong preference scope")
	}
}

func TestRadarPrivateZoomRefreshAndClose(t *testing.T) {
	r, s, _ := testBoard(t)
	req := CommandRequest{Name: "radar", Strings: map[string]string{"airport": "okc"}}
	msg := commandCard(t, r, req)
	if !deferCommand(req) || !deferredEphemeral(req) || msg.Flags&d.MessageFlagEphemeral == 0 || len(msg.Files) != 1 || msg.Embeds[0].Image == nil || msg.Embeds[0].Image.URL != "attachment://radar.png" {
		t.Fatal("invalid private map")
	}
	deferred := messageUpdate(msg)
	if len(deferred.Files) != 1 {
		t.Fatal("lost file during interaction deferral")
	}
	im, err := png.Decode(deferred.Files[0].Reader)
	if err != nil || im.Bounds().Dx() < 640 {
		t.Fatalf("bad map %v", err)
	}
	if s.Aircraft[0].DistanceNM != 3.2 {
		t.Fatal("radar mutated original distance")
	}
	zoom := idForButton(t, msg, "Zoom in")
	got := clickCard(t, r, ComponentRequest{CustomID: zoom})
	if len(got.updated) != 1 || len(got.updated[0].Files) != 1 || !strings.Contains((*got.updated[0].Embeds)[0].Description, "17.3 mi") {
		t.Fatal("zoom did not replace radius and image")
	}
	if _, err := got.updated[0].ToBody(); err != nil {
		t.Fatal(err)
	}
	s.Health.Aircraft.Status = domain.HealthOffline
	refresh := clickCard(t, r, ComponentRequest{CustomID: idForButton(t, msg, "Refresh")}).updated[0]
	if len(refresh.Files) != 0 || refresh.Attachments == nil || len(*refresh.Attachments) > 0 || (*refresh.Embeds)[0].Image != nil {
		t.Fatal("offline response left an obsolete map")
	}
	closed := clickCard(t, r, ComponentRequest{CustomID: idForButton(t, msg, "Close")}).updated[0]
	if closed.Attachments == nil || len(*closed.Attachments) > 0 || r.sessions.Len() != 0 {
		t.Fatal("map not removed")
	}
	assertPrivateRejection(t, clickCard(t, r, ComponentRequest{CustomID: zoom}))
}

func TestRadarFreshnessAndRange(t *testing.T) {
	r, s, _ := testBoard(t)
	center := r.referenceAirport(domain.FeederLocal)
	s.Aircraft[0].SeenPosition = 29 * time.Second
	s.Aircraft[1].Seen = time.Minute
	if aircraft, ok := radarAircraft(s, center, 25, r.now().Add(time.Second)); !ok || len(aircraft) != 1 {
		t.Fatal("incorrect position boundary")
	}
	if aircraft, ok := radarAircraft(s, center, 25, r.now().Add(2*time.Second)); !ok || len(aircraft) != 0 {
		t.Fatal("stale position")
	}
	if _, ok := radarAircraft(s, center, 25, r.now().Add(time.Minute)); ok {
		t.Fatal("stale snapshot")
	}
	for _, n := range []float64{-1, 0, 251, math.NaN(), math.Inf(1)} {
		msg := commandCard(t, r, CommandRequest{Name: "radar", Floats: map[string]float64{"radius-nm": n}})
		if !strings.Contains(msg.Embeds[0].Title, "Error") {
			t.Fatal("invalid radius allowed")
		}
	}
	if zoomRadius(1, "zoom-in") != 1 || zoomRadius(250, "zoom-out") != 250 || zoomRadius(26, "zoom-in") != 25 {
		t.Fatal("bad zoom stop")
	}
}

func TestAirportShortcutsRespectScope(t *testing.T) {
	r, _, _ := testBoard(t)
	for _, name := range []string{"airport", "traffic", "radar"} {
		msg := commandCard(t, r, CommandRequest{Name: name})
		if !strings.Contains(msg.Embeds[0].Title, "KOKC") {
			t.Fatalf("%s did not use local airport", name)
		}
	}
	r.SetRoutes(catalogRouteStub{})
	route := commandCard(t, r, CommandRequest{Name: "route", Strings: map[string]string{"flight": "ABC123"}})
	picker, ok := selectMenuWithOption(route, "KJFK")
	if !ok || len(picker.Options) != 2 {
		t.Fatal("missing route endpoints")
	}
	open := func(menu d.StringSelectMenuComponent, code string) d.MessageCreate {
		got := clickCard(t, r, ComponentRequest{CustomID: menu.CustomID, Values: []string{code}})
		if len(got.updated) != 0 || len(got.created) != 1 || got.created[0].Flags&d.MessageFlagEphemeral == 0 {
			t.Fatal("switching airports must open a separate private card")
		}
		return got.created[0]
	}
	if !strings.Contains(open(picker, "KOKC").Embeds[0].Title, "Error") {
		t.Fatal("accepted a code that was not on the route")
	}
	away := open(picker, "KJFK")
	if !strings.Contains(away.Embeds[0].Title, "KJFK") {
		t.Fatal("airport selection ignored")
	}
	for _, label := range []string{"Radar", "Traffic"} {
		view := clickCard(t, r, ComponentRequest{CustomID: idForButton(t, away, label)})
		if len(view.created) != 1 || !strings.Contains(view.created[0].Embeds[0].Title, "KJFK") || view.created[0].Flags&d.MessageFlagEphemeral == 0 {
			t.Fatalf("%s shortcut lost its airport or privacy", label)
		}
	}
	menu, ok := selectMenuWithOption(away, "KOKC")
	if !ok || !strings.Contains(open(menu, "KOKC").Embeds[0].Title, "KOKC") {
		t.Fatal("missing return to local airport")
	}
}

func TestAirportSuggestionsFollowFeederAndStation(t *testing.T) {
	r, snapshot, _ := testBoard(t)
	manager := state.NewFeederManager(time.Second)
	for _, descriptor := range []domain.FeederDescriptor{
		{ID: domain.FeederLocal, DisplayName: "Home", Enabled: true},
		{ID: "east", DisplayName: "East", AirportICAO: "EGLL", WeatherStationICAO: "EGKK", Enabled: true, SourceKind: domain.FeederSourceAgent},
	} {
		if err := manager.Register(descriptor); err != nil || !manager.Publish(descriptor.ID, snapshot) {
			t.Fatalf("register %s: %v", descriptor.ID, err)
		}
	}
	r.snapshots = manager
	r.privacy.AutomaticAirport = true
	manager.SetLocalAirport(catalogAirport("KOKC"))
	choices := func(command, feeder, query string) []d.AutocompleteChoice {
		rec := &responseRecorder{}
		if err := r.HandleAutocomplete(AutocompleteRequest{GuildID: 42, UserID: 7, Name: command, Feeder: feeder, Query: query}, rec); err != nil {
			t.Fatal(err)
		}
		if len(rec.completions) != 1 || len(rec.completions[0]) > 25 {
			t.Fatal("invalid autocomplete response")
		}
		return rec.completions[0]
	}
	for _, command := range []string{"airport", "radar", "traffic"} {
		for _, tc := range [][3]string{{"", "", "KOKC"}, {"east", "", "EGLL"}, {"east", "okc", "KOKC"}, {"local", "Boston", "KBOS"}} {
			result := choices(command, tc[0], tc[1])
			if len(result) == 0 || result[0].(d.AutocompleteChoiceString).Value != tc[2] {
				t.Fatalf("%s %v: unexpected airport results %v", command, tc, result)
			}
		}
	}
	if r.weatherStation("east", "EGLL") != "EGKK" || r.weatherStation("east", "KOKC") != "" || r.weatherStation(domain.FeederAll, "EGLL") != "" {
		t.Fatal("weather override crossed stations")
	}
	manager.SetLocalAirport(catalogAirport("KSFO"))
	if got := r.publicDisclosure().PublicAirportCode; got != "KSFO" {
		t.Fatalf("selection did not move: %s", got)
	}
	manager.SetLocalAirport(domain.Airport{})
	if got := r.publicDisclosure().PublicAirportCode; got != "" {
		t.Fatalf("old airport still public: %s", got)
	}
	if got := r.referenceAirport("east").ICAO; got != "EGLL" {
		t.Fatalf("changed another station: %s", got)
	}
}

func TestRadarTrafficRoundTripPreservesFilterAndRadius(t *testing.T) {
	r, snapshot, _ := testBoard(t)
	snapshot.Aircraft[0].OnGround = true
	snapshot.Aircraft[1].HasVerticalRate = true
	snapshot.Aircraft[1].VerticalRateFPM = -750
	radar := commandCard(t, r, CommandRequest{Name: "radar", Floats: map[string]float64{"radius-nm": 15}})
	menu, ok := selectMenuWithOption(radar, "descending")
	if !ok {
		t.Fatal("missing filter")
	}
	filter := func(value string) *responseRecorder {
		return clickCard(t, r, ComponentRequest{CustomID: menu.CustomID, Values: []string{value}})
	}
	bad := filter("any")
	assertPrivateRejection(t, bad)
	if len(bad.updated) > 0 {
		t.Fatal("invalid filter edited the card")
	}
	check := func(msg d.MessageCreate) {
		t.Helper()
		if !strings.Contains(msg.Embeds[0].Title, "KOKC") || !strings.Contains(msg.Embeds[0].Description, "17.3 mi") {
			t.Fatal("radius or airport lost")
		}
		pick, ok := selectMenuWithOption(msg, "DEF456")
		if !ok || len(pick.Options) != 1 {
			t.Fatal("filter did not restrict the flight menu")
		}
		mode, ok := selectMenuWithOption(msg, "descending")
		if !ok {
			t.Fatal("missing filtered menu")
		}
		for _, o := range mode.Options {
			if o.Default != (o.Value == "descending") {
				t.Fatalf("incorrect active filter %q", o.Value)
			}
			if o.Value == "all" && !strings.HasSuffix(o.Label, "2") {
				t.Fatal("filter hid unselected aircraft from total")
			}
		}
	}
	msg := previewUpdate(t, filter("descending"), true)
	check(msg)
	for _, label := range []string{"Traffic list", "Radar"} {
		rec := clickCard(t, r, ComponentRequest{CustomID: idForButton(t, msg, label)})
		if len(rec.created) != 1 || rec.created[0].Flags&d.MessageFlagEphemeral == 0 {
			t.Fatal("view not private")
		}
		msg = rec.created[0]
		check(msg)
	}
	empty := previewUpdate(t, filter("climbing"), true)
	if len(empty.Files) > 0 || !strings.Contains(empty.Embeds[0].Description, "No flights match") {
		t.Fatal("empty filter left a stale image")
	}
	if _, ok := selectMenuWithOption(empty, "all"); !ok {
		t.Fatal("cannot clear an empty filter")
	}
	rec := clickCard(t, r, ComponentRequest{CustomID: idForButton(t, empty, "Close")})
	if len(rec.updated) != 1 {
		t.Fatal("could not close")
	}
	assertPrivateRejection(t, filter("all"))
}

func TestComponentAcknowledgementRespectsOwnerAndWatchModal(t *testing.T) {
	r, _, _ := testBoard(t)
	r.SetGuildMemberProvider(memberProviderStub{info: GuildMemberInfo{Permissions: d.PermissionAdministrator}})
	msg := commandCard(t, r, CommandRequest{Name: "aircraft", Strings: map[string]string{"query": "ABC123"}})
	watch, ok := selectMenuWithOption(msg, "watch")
	if !ok {
		t.Fatal("missing watch option")
	}
	for _, guild := range []uint64{0, 42} {
		req := ComponentRequest{CustomID: watch.CustomID, Values: []string{"watch"}, UserID: 7, GuildID: guild, ChannelID: 99}
		if r.componentResponse(req) != respondDirectly {
			t.Fatal("deferral prevents Discord from opening the modal")
		}
		rec := &responseRecorder{}
		if err := r.HandleComponent(req, rec); err != nil || len(rec.modals) != 1 {
			t.Fatalf("no watch form: %v", err)
		}
		req.Values = []string{"route"}
		if r.componentResponse(req) != deferPrivateReply {
			t.Fatal("weather lookup not private")
		}
		req.CustomID = idForButton(t, msg, "Details")
		req.Values = nil
		if r.componentResponse(req) != deferComponentEdit {
			t.Fatal("details did not edit the owned card")
		}
		req.UserID = 8
		if r.componentResponse(req) == deferComponentEdit {
			t.Fatal("another user's click could edit the card")
		}
	}
	req := ComponentRequest{CustomID: idForButton(t, msg, "Refresh"), GuildID: 42, UserID: 7, ChannelID: 99}
	if r.componentResponse(req) != deferComponentEdit {
		t.Fatal("refresh not acknowledged")
	}
	clickCard(t, r, ComponentRequest{CustomID: idForButton(t, msg, "Close")})
	got := clickCard(t, r, req)
	assertPrivateRejection(t, got)
	if len(got.updated) != 0 {
		t.Fatal("late click overwrote a closed card")
	}
}

func TestAircraftMenuExpiresWithSelectionAndExactFlight(t *testing.T) {
	r, s, _ := testBoard(t)
	r.SetRoutes(catalogRouteStub{})
	msg := commandCard(t, r, CommandRequest{Name: "aircraft", Strings: map[string]string{"query": "SKY123"}})
	details := previewUpdate(t, clickCard(t, r, ComponentRequest{CustomID: idForButton(t, msg, "Details")}), false)
	pick, ok := selectMenuWithOption(details, "KJFK")
	if !ok {
		t.Fatal("missing route on details")
	}
	overview := previewUpdate(t, clickCard(t, r, ComponentRequest{CustomID: idForButton(t, details, "Overview")}), false)
	expired := clickCard(t, r, ComponentRequest{CustomID: pick.CustomID, Values: []string{"KJFK"}})
	assertPrivateRejection(t, expired)
	if !strings.Contains(expired.created[0].Embeds[0].Title, "Error") {
		t.Fatal("accepted a hidden route menu")
	}
	delete(s.ByICAO, "ABC123")
	s.Aircraft[1].Callsign = "ABC123"
	got := clickCard(t, r, ComponentRequest{CustomID: idForButton(t, overview, "Refresh")})
	if len(got.updated) != 1 || got.updated[0].Content == nil || !strings.Contains(*got.updated[0].Content, "no longer visible") || r.sessions.Len() != 0 {
		t.Fatal("refresh followed a different aircraft or left the old session open")
	}
}

func TestLateEnrichmentDoesNotReopenOrReplaceDetails(t *testing.T) {
	r, s, _ := testBoard(t)
	r.enrichment = enrichmentFollowUpStub{value: domain.Enrichment{Found: true}}
	for _, closed := range []bool{false, true} {
		session, err := r.sessions.Create(7, 42, 99, "aircraft", "", "ABC123", "")
		if err != nil {
			t.Fatal(err)
		}
		if closed {
			r.sessions.Delete(session.ID)
		} else {
			details := session
			details.Action = "details"
			if err := r.sessions.Update(details); err != nil {
				t.Fatal(err)
			}
		}
		got := &responseRecorder{}
		if err := r.followUpAircraft(session, s.Aircraft[0], s, got); err != nil {
			t.Fatal(err)
		}
		if len(got.updated) != 0 {
			t.Fatal("late result replaced a newer view")
		}
	}
}

type airportWeatherRecorder struct {
	requested []string
}

func (w *airportWeatherRecorder) Lookup(_ context.Context, code string) (aviationweather.Observation, error) {
	w.requested = append(w.requested, code)
	return aviationweather.Observation{RequestedICAO: code}, nil
}

func TestPrivateAirportSearch(t *testing.T) {
	r, _, _ := testBoard(t)
	weather := &airportWeatherRecorder{}
	r.SetWeather(weather)
	help := commandCard(t, r, CommandRequest{Name: "help"})
	searchID := idForButton(t, help, "Find airport")
	form := func(customID string, values ...string) string {
		t.Helper()
		req := ComponentRequest{CustomID: customID, Values: values, UserID: 7, GuildID: 42, ChannelID: 99}
		if r.componentResponse(req) != respondDirectly {
			t.Fatal("cannot defer the search form")
		}
		rec := clickCard(t, r, req)
		if len(rec.modals) != 1 {
			t.Fatal("missing search dialog")
		}
		return rec.modals[0].CustomID
	}
	submit := func(formID string, user uint64, query string) d.MessageCreate {
		t.Helper()
		got := &responseRecorder{}
		req := ModalRequest{UserID: user, GuildID: 42, ChannelID: 99, CustomID: formID, Values: map[string]string{"airport": query}}
		if err := r.HandleModal(req, got); err != nil {
			t.Fatal(err)
		}
		assertPrivateRejection(t, got)
		if len(got.updated) > 0 {
			t.Fatal("private search edited an existing card")
		}
		assertDiscordLimits(t, "search", got.created[0])
		return got.created[0]
	}
	dialog := form(searchID)
	for _, req := range []struct {
		user  uint64
		query string
	}{{8, "EGLL"}, {7, " "}, {7, "x"}, {7, strings.Repeat("a", 65)}} {
		if !strings.Contains(submit(dialog, req.user, req.query).Embeds[0].Title, "Error") {
			t.Fatal("invalid submission accepted")
		}
	}
	noMatch := submit(dialog, 7, "unlisted town test")
	if !strings.Contains(noMatch.Embeds[0].Description, "No matches") {
		t.Fatal("missing retry prompt")
	}
	retry := form(idForButton(t, noMatch, "Search again"))
	results := submit(retry, 7, "  sao   PAULO ")
	menu, ok := selectMenuWithOption(results, "SBGR")
	if !ok || len(menu.Options) > 6 {
		t.Fatal("missing unaccented matches")
	}
	forged := clickCard(t, r, ComponentRequest{CustomID: menu.CustomID, Values: []string{"EGLL"}})
	if len(forged.created) != 1 || !strings.Contains(forged.created[0].Embeds[0].Title, "Error") {
		t.Fatal("unoffered result allowed")
	}
	if len(weather.requested) != 0 {
		t.Fatal("leaked search terms to the weather provider")
	}
	picked := clickCard(t, r, ComponentRequest{CustomID: menu.CustomID, Values: []string{"SBGR"}})
	assertPrivateRejection(t, picked)
	if !strings.Contains(picked.created[0].Embeds[0].Title, "SBGR") || len(weather.requested) != 1 || weather.requested[0] != "SBGR" {
		t.Fatal("selected airport was not resolved")
	}
	other, ok := selectMenuWithOption(picked.created[0], "search")
	if !ok {
		t.Fatal("no way to change city from airport card")
	}
	res := submit(form(other.CustomID, "search"), 7, "lhr")
	if !strings.Contains(res.Embeds[0].Title, "EGLL") || len(weather.requested) != 2 || weather.requested[1] != "EGLL" {
		t.Fatal("IATA lookup failed")
	}
	if r.referenceAirport(domain.FeederLocal).ICAO != "KOKC" {
		t.Fatal("private selection changed the shared airport")
	}
	clickCard(t, r, ComponentRequest{CustomID: idForButton(t, help, "Close")})
	if !strings.Contains(submit(dialog, 7, "EGLL").Embeds[0].Title, "Error") {
		t.Fatal("expired form was accepted")
	}
}

func TestMissingLocationOffersSearch(t *testing.T) {
	r, _, _ := testBoard(t)
	if !deferredEphemeral(CommandRequest{Name: "airport"}) || deferredEphemeral(CommandRequest{Name: "airport", Strings: map[string]string{"code": "KOKC"}}) {
		t.Fatal("local airport prompt must defer privately while explicit lookups remain shareable")
	}
	r.SetPrivacyDisclosure(privacy.Disclosure{AutomaticAirport: true})
	for _, name := range []string{"radar", "traffic", "airport"} {
		m := commandCard(t, r, CommandRequest{Name: name})
		if !strings.Contains(m.Embeds[0].Description, "No local airport") || m.Flags&d.MessageFlagEphemeral == 0 {
			t.Fatalf("%s missing location did not offer search", name)
		}
		opened := clickCard(t, r, ComponentRequest{CustomID: idForButton(t, m, "Find airport")})
		if len(opened.modals) != 1 {
			t.Fatal("missing dialog")
		}
	}
}

func TestEmergencyPanelRejectsStaleFlagsAndLostFeed(t *testing.T) {
	r, s, _ := testBoard(t)
	s.Aircraft[0].Squawk, s.Aircraft[1].Squawk = "7700", "7600"
	s.Aircraft[0].Seen = domain.LiveObservationMaxAge
	s.Aircraft[1].Seen = domain.LiveObservationMaxAge - time.Second
	s.FetchedAt = r.now().Add(-time.Second)
	card := commandCard(t, r, CommandRequest{Name: "emergency"})
	menu, ok := selectMenuWithOption(card, "DEF456")
	if !ok || len(menu.Options) != 1 || len(card.Embeds[0].Fields) != 1 {
		t.Fatal("stale flag or missing current flag")
	}
	s.Health.Aircraft.Status = domain.HealthOffline
	offline := previewUpdate(t, clickCard(t, r, ComponentRequest{CustomID: idForButton(t, card, "Refresh")}), false)
	if len(offline.Embeds[0].Fields) != 0 || !strings.Contains(offline.Embeds[0].Description, "unavailable") {
		t.Fatal("offline emergency status was definitive")
	}
	if _, ok := selectMenuWithOption(offline, "DEF456"); ok {
		t.Fatal("stale emergency picker")
	}
}
