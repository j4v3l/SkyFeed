package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/privacy"
)

type listeningAddress chan string

func (a listeningAddress) Write(p []byte) (int, error) {
	var event struct{ Event, Address string }
	if json.Unmarshal(p, &event) == nil && event.Event == "listen" {
		select {
		case a <- event.Address:
		default:
		}
	}
	return len(p), nil
}

// Exercise readsb decoding, concurrent polling, the live feeder registry and
// the privacy endpoint together. No Discord credentials or providers are used.
func TestRunningAppFollowsLocalReceiverWithNoCoordinateDisclosure(t *testing.T) {
	var location atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/data/aircraft.json":
			fmt.Fprintf(w, `{"now":%.3f,"messages":42,"aircraft":[]}`, float64(time.Now().UnixMilli())/1e3)
		case "/data/stats.json":
			fmt.Fprint(w, `{"latest":{"start":1787414370,"end":1787414400,"messages":10}}`)
		case "/data/receiver.json":
			switch location.Load() {
			case 0:
				fmt.Fprint(w, `{"version":"demo","refresh":1000,"lat":35.396789,"lon":-97.593456}`)
			case 1:
				fmt.Fprint(w, `{"version":"demo","refresh":1000,"lat":51.478912,"lon":-0.452345}`)
			default:
				fmt.Fprint(w, `{"version":"demo","refresh":1000}`)
			}
		default:
			t.Errorf("unexpected upstream %s", req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	defer server.Close()
	source, _ := url.Parse(server.URL + "/data")
	cfg := config.Config{
		ADSB:          config.ADSB{BaseURL: source, AircraftPoll: 100 * time.Millisecond, MetadataPoll: 50 * time.Millisecond},
		AirplanesLive: config.AirplanesLive{AutoAirport: true, RadiusNM: 50},
		HealthAddr:    "127.0.0.1:0",
	}
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	listening := make(listeningAddress, 1)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, slog.New(slog.NewJSONHandler(listening, nil))) }()
	var base string
	select {
	case address := <-listening:
		base = "http://" + address
	case err := <-done:
		t.Fatalf("stopped before listening: %v", err)
	case <-ctx.Done():
		t.Fatal("health listener did not start")
	}
	check := func(path string) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"35.396789", "97.593456", "51.478912", "0.452345"} {
			if strings.Contains(string(body), secret) {
				t.Fatalf("receiver coordinate leaked on %s", path)
			}
		}
		return body
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for step, code := range []string{"KOKC", "EGLL", ""} {
		location.Store(int32(step))
		for {
			var response struct {
				Ready   bool
				Privacy privacy.Disclosure
			}
			if err := json.Unmarshal(check("/healthz"), &response); err != nil {
				t.Fatal(err)
			}
			if response.Ready && response.Privacy.AutomaticAirport && response.Privacy.PublicAirportCode == code {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("airport never changed to %s", code)
			case err := <-done:
				t.Fatalf("unexpected exit %v", err)
			case <-tick.C:
			}
		}
		check("/")
		check("/metrics")
		check("/api/v1/status")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("app did not shut down")
	}
}
