package health

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/privacy"
)

func TestHealthEndpointsTrackReadiness(t *testing.T) {
	state := NewState(time.Now())
	server := NewServer("127.0.0.1:0", state, slog.New(slog.NewTextHandler(io.Discard, nil)))

	assertStatus(t, server.Handler(), "/livez", http.StatusOK)
	assertStatus(t, server.Handler(), "/readyz", http.StatusServiceUnavailable)
	assertStatus(t, server.Handler(), "/healthz", http.StatusServiceUnavailable)

	state.SetReady(true)
	state.SetComponent("bootstrap", "healthy", "ready")
	assertStatus(t, server.Handler(), "/readyz", http.StatusOK)
	assertStatus(t, server.Handler(), "/healthz", http.StatusOK)
}

func TestHealthEndpointReflectsComponentFailures(t *testing.T) {
	state := NewState(time.Now())
	state.SetReady(true)
	state.SetComponent("aircraft_source", "healthy", "")
	state.SetComponent("receiver_source", "healthy", "")
	state.SetComponent("stats_source", "degraded", "timeout")
	server := NewServer("127.0.0.1:0", state, slog.New(slog.NewTextHandler(io.Discard, nil)))

	assertStatus(t, server.Handler(), "/readyz", http.StatusOK)
	assertStatus(t, server.Handler(), "/healthz", http.StatusServiceUnavailable)

	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if !strings.Contains(response.Body.String(), `"status":"degraded"`) {
		t.Fatalf("health body = %q", response.Body.String())
	}

	state.SetComponent("stats_source", "offline", "repeated timeout")
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if !strings.Contains(response.Body.String(), `"status":"offline"`) {
		t.Fatalf("health body = %q", response.Body.String())
	}
}

func TestHealthDiagnosticsExposeSharedPrivacyDisclosure(t *testing.T) {
	state := NewState(time.Now())
	state.SetPrivacyDisclosure(privacy.NewDisclosure(
		[]string{"readsb", "airplanes.live"},
		"KPBI",
		50,
		[]privacy.Retention{{Category: "snapshots", Period: "memory only"}},
		[]privacy.Attribution{{Provider: "airplanes.live", Notice: "airplanes.live"}},
	))
	server := NewServer("127.0.0.1:0", state, slog.New(slog.NewTextHandler(io.Discard, nil)))
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/livez", nil))
	body := response.Body.String()
	for _, expected := range []string{`"privacy":`, `"public_airport_code":"KPBI"`, `"radius_nm":50`, `"providers":["readsb","airplanes.live"]`} {
		if !strings.Contains(body, expected) {
			t.Fatalf("health body missing %q: %s", expected, body)
		}
	}
	for _, forbidden := range []string{"latitude", "longitude", "coordinate"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Fatalf("health body exposed %q: %s", forbidden, body)
		}
	}
}

func TestCheck(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/healthz" {
			t.Fatalf("path = %q", request.URL.Path)
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	address := strings.TrimPrefix(upstream.URL, "http://")
	if err := Check(context.Background(), address); err != nil {
		t.Fatalf("check healthy server: %v", err)
	}
}

func TestMetricsHandlerIsOptional(t *testing.T) {
	state := NewState(time.Now())
	server := NewServer("127.0.0.1:0", state, slog.New(slog.NewTextHandler(io.Discard, nil)))
	server.SetMetrics(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { _, _ = writer.Write([]byte("metric 1\n")) }))
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "metric 1\n" {
		t.Fatalf("response=%d %q", response.Code, response.Body.String())
	}
}

func TestRootPrivacyPageOmitsCoordinates(t *testing.T) {
	state := NewState(time.Now())
	state.SetReady(true)
	state.SetPrivacyDisclosure(privacy.NewDisclosure(
		[]string{"readsb", "airplanes.live", "aviationweather.gov"},
		"KPBI",
		50,
		nil,
		nil,
	))
	server := NewServer("127.0.0.1:0", state, slog.New(slog.NewTextHandler(io.Discard, nil)))
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
	if contentType := response.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("content type = %q", contentType)
	}
	body := response.Body.String()
	for _, expected := range []string{"SkyFeed", "KPBI", "within 50 NM", "aviationweather.gov", "/healthz"} {
		if !strings.Contains(body, expected) {
			t.Fatalf("body missing %q: %s", expected, body)
		}
	}
	for _, forbidden := range []string{"latitude", "longitude", "26.6832", "-80.0956"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Fatalf("body exposed %q: %s", forbidden, body)
		}
	}
}

func assertStatus(t *testing.T, handler http.Handler, path string, want int) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s status = %d, want %d", path, response.Code, want)
	}
	if contentType := response.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("%s content type = %q", path, contentType)
	}
}

func TestStatusIsReadOnlyAndAllowlisted(t *testing.T) {
	now := time.Now().UTC()
	state := NewState(now)
	state.SetComponent("secret component", "degraded", "private token and URL")
	state.SetPrivacyDisclosure(privacy.Disclosure{PublicAirportCode: "HIDE"})
	state.SetSource("private provider", time.Time{})
	state.SetDiscordStatusProvider(func() DiscordStatus {
		return DiscordStatus{Gateway: "secret", QueueDepth: 3, Alerts: AlertStatus{Delivered: 9}}
	})
	handler := NewServer("127.0.0.1:0", state, slog.Default()).Handler()
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest("GET", "/api/v1/status", nil))
	if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || res.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status metadata: %v", res)
	}
	body := res.Body.String()
	for _, word := range []string{"secret", "private", "HIDE", "components", "privacy", "127.0.0.1"} {
		if strings.Contains(body, word) {
			t.Fatalf("leaked %q", word)
		}
	}
	var report StatusV1
	if err := json.Unmarshal(res.Body.Bytes(), &report); err != nil || report.APIVersion != 1 || report.Ready || report.Status != "not_ready" || report.Source.AgeSeconds != nil || report.Discord.Alerts.Delivered != 9 || report.Discord.Alerts.LastDeliveryAt != nil || report.Discord.LastHeartbeatAt != nil {
		t.Fatalf("invalid status %v %s", err, body)
	}
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest("POST", "/api/v1/status", nil))
	if res.Code != http.StatusMethodNotAllowed {
		t.Fatalf("write method: %d", res.Code)
	}
	state.SetSource("readsb", now)
	for _, delta := range []int64{-1, 0, 13} {
		src := state.Status(now.Add(time.Duration(delta) * time.Second)).Source
		if src.Provider != "readsb" || src.AgeSeconds == nil || *src.AgeSeconds != max(delta, 0) {
			t.Fatalf("age at %d: %+v", delta, src)
		}
	}
}
