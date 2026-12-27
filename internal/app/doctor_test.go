package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDoctorRedactsAndIsolatesDiagnostics(t *testing.T) {
	for _, scenario := range []string{"healthy", "bad config", "stale", "invalid JSON", "not ready", "degraded", "redirect", "not SkyFeed", "oversized"} {
		t.Run(scenario, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
					t.Error("unexpected request")
				}
				switch r.URL.Path {
				case "/data/aircraft.json":
					generated := time.Now()
					if scenario == "stale" {
						generated = generated.Add(-time.Hour)
					}
					fmt.Fprintf(w, `{"now":%d,"aircraft":[]}`, generated.Unix())
				case "/data/receiver.json":
					if scenario == "invalid JSON" {
						fmt.Fprint(w, "private receiver information")
						return
					}
					fmt.Fprint(w, `{"version":"private receiver information","refresh":1000,"lat":40.5678,"lon":-70.5678}`)
				case "/data/stats.json":
					fmt.Fprint(w, `{"latest":{"start":1787414370,"end":1787414400,"messages":10}}`)
				case "/healthz":
					switch scenario {
					case "not ready", "degraded":
						w.WriteHeader(http.StatusServiceUnavailable)
						fmt.Fprintf(w, `{"status":"private status","live":true,"ready":%t}`, scenario != "not ready")
					case "redirect":
						http.Redirect(w, r, "/private", http.StatusFound)
					case "not SkyFeed":
						fmt.Fprint(w, "private service")
					case "oversized":
						fmt.Fprint(w, strings.Repeat(" ", 20<<10))
					default:
						fmt.Fprint(w, `{"status":"healthy","live":true,"ready":true,"components":{"private":"private"}}`)
					}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer server.Close()
			dir := t.TempDir()
			db := filepath.Join(dir, "private.db")
			env := map[string]string{
				"SKYFEED_DISCORD_TOKEN_FILE":     filepath.Join(dir, "private.token"),
				"SKYFEED_DISCORD_APPLICATION_ID": "1", "SKYFEED_DISCORD_GUILD_ID": "123456789",
				"SKYFEED_ADSB_BASE_URL": server.URL + "/data", "SKYFEED_HEALTH_ADDR": strings.TrimPrefix(server.URL, "http://"),
				"SKYFEED_DATABASE_PATH": db,
			}
			if scenario == "bad config" {
				env["SKYFEED_DISCORD_GUILD_ID"] = "private.invalid"
			}
			var out bytes.Buffer
			cli := NewCLI(&out, &out)
			cli.LookupEnv = func(k string) (string, bool) { v, ok := env[k]; return v, ok }
			cli.ReadFile = func(string) ([]byte, error) { return []byte("private.token"), nil }
			code := cli.Execute(t.Context(), []string{"doctor"})
			want := ExitRuntime
			expected := int32(4)
			if scenario == "healthy" {
				want = ExitSuccess
			}
			if scenario == "bad config" {
				want = ExitUsage
				expected = 0
				if !strings.Contains(out.String(), "SKYFEED_DISCORD_GUILD_ID") {
					t.Fatal("missing setting name")
				}
			}
			if code != want || calls.Load() != expected {
				t.Fatalf("exit=%d calls=%d output=%s", code, calls.Load(), out.String())
			}
			if _, err := os.Stat(db); !os.IsNotExist(err) {
				t.Fatal("doctor touched database")
			}
			for _, value := range []string{"private", "40.5678", dir, "123456789", "127.0.0.1"} {
				if strings.Contains(out.String(), value) {
					t.Fatalf("diagnostics leaked %s", value)
				}
			}
		})
	}
}

func TestVerifyBackupDoesNotRequireRuntimeSettings(t *testing.T) {
	var out bytes.Buffer
	cli := CLI{Stdout: &out, Stderr: &out}
	for _, args := range [][]string{{"doctor", "extra"}, {"backup", "verify"}, {"backup", "verify", "/a", "/b", "extra"}} {
		if code := cli.Execute(context.Background(), args); code != ExitUsage {
			t.Fatalf("bad arguments accepted: %v", args)
		}
	}
	out.Reset()
	if code := cli.Execute(t.Context(), []string{"backup", "verify", filepath.Join(t.TempDir(), "private-backup.db")}); code != ExitRuntime || strings.Contains(out.String(), "private") {
		t.Fatalf("verification failure: %d %s", code, out.String())
	}
}

func TestCLIBackupVerificationRoundTrip(t *testing.T) {
	dir := t.TempDir()
	db, backup := filepath.Join(dir, "live.db"), filepath.Join(dir, "backup.db")
	env := map[string]string{
		"SKYFEED_DISCORD_TOKEN_FILE":     filepath.Join(dir, "token"),
		"SKYFEED_DISCORD_APPLICATION_ID": "1", "SKYFEED_DISCORD_GUILD_ID": "2",
		"SKYFEED_ADSB_BASE_URL": "http://receiver.invalid/data", "SKYFEED_DATABASE_PATH": db,
	}
	var out bytes.Buffer
	cli := NewCLI(&out, &out)
	cli.LookupEnv = func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	cli.ReadFile = func(string) ([]byte, error) { return []byte("synthetic.token"), nil }
	if code := cli.Execute(t.Context(), []string{"backup", backup}); code != ExitSuccess {
		t.Fatal(out.String())
	}
	original, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	cli.LookupEnv = nil
	cli.ReadFile = nil
	if code := cli.Execute(t.Context(), []string{"backup", "verify", backup}); code != ExitSuccess || !strings.Contains(out.String(), "Backup verified") || strings.Contains(out.String(), dir) {
		t.Fatal(out.String())
	}
	current, err := os.Stat(db)
	if err != nil || !os.SameFile(original, current) || !current.ModTime().Equal(original.ModTime()) {
		t.Fatal("verification modified live database")
	}
}

func TestJSONDiagnostics(t *testing.T) {
	var broken atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			http.Error(w, "sensitive upstream", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/data/aircraft.json":
			fmt.Fprintf(w, `{"now":%d,"aircraft":[]}`, time.Now().Unix())
		case "/data/receiver.json":
			fmt.Fprint(w, `{"version":"sensitive","refresh":1000,"lat":45.234,"lon":-82.34}`)
		case "/data/stats.json":
			fmt.Fprint(w, `{"latest":{"start":1787414370,"end":1787414400,"messages":10}}`)
		case "/healthz":
			fmt.Fprint(w, `{"live":true,"ready":true,"status":"healthy"}`)
		default:
			t.Error("unexpected endpoint")
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	env := map[string]string{
		"SKYFEED_DISCORD_TOKEN_FILE": filepath.Join(dir, "sensitive.token"), "SKYFEED_DISCORD_APPLICATION_ID": "1", "SKYFEED_DISCORD_GUILD_ID": "123456789",
		"SKYFEED_ADSB_BASE_URL": server.URL + "/data", "SKYFEED_HEALTH_ADDR": strings.TrimPrefix(server.URL, "http://"), "SKYFEED_DATABASE_PATH": filepath.Join(dir, "sensitive.db"),
	}
	for _, cmd := range []string{"config check", "source check", "doctor"} {
		for _, want := range []int{ExitSuccess, ExitRuntime, ExitUsage} {
			if cmd == "config check" && want == ExitRuntime {
				continue
			}
			broken.Store(want == ExitRuntime)
			env["SKYFEED_DISCORD_GUILD_ID"] = "123456789"
			if want == ExitUsage {
				env["SKYFEED_DISCORD_GUILD_ID"] = "sensitive"
			}
			var out, diagnostics bytes.Buffer
			cli := NewCLI(&out, &diagnostics)
			cli.LookupEnv = func(k string) (string, bool) { v, ok := env[k]; return v, ok }
			cli.ReadFile = func(string) ([]byte, error) { return []byte("sensitive"), nil }
			code := cli.Execute(t.Context(), strings.Fields(cmd+" --json"))
			var report diagnosticReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || code != want || report.APIVersion != 1 || len(report.Checks) == 0 || diagnostics.Len() != 0 {
				t.Fatalf("%s want %d got %d: %v %s %s", cmd, want, code, err, out.String(), diagnostics.String())
			}
			failed := false
			for _, check := range report.Checks {
				if check.Name == "" || check.Code == "" || check.Severity == "" {
					t.Fatal(check)
				}
				failed = failed || check.Severity == "error"
			}
			if failed != (want != ExitSuccess) {
				t.Fatal(report)
			}
			for _, key := range []string{"sensitive", "127.0.0.1", "45.234", "123456789", dir} {
				if strings.Contains(out.String(), key) {
					t.Fatalf("%s leaked %s", cmd, key)
				}
			}
		}
	}
	if _, err := os.Stat(env["SKYFEED_DATABASE_PATH"]); !os.IsNotExist(err) {
		t.Fatal("opened database")
	}
}
