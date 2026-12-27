package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/health"
	"github.com/j4v3l/SkyFeed/internal/source"
	"github.com/j4v3l/SkyFeed/internal/source/readsb"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

// doctor emits only known labels, configuration key names and fixed advice.
// Never print raw configuration errors, HTTP responses or source metadata.
func (cli CLI) doctor(ctx context.Context, jsonMode bool) int {
	keys := map[string]bool{}
	cfg, err := config.LoadWith(func(key string) (string, bool) {
		keys[key] = true
		return cli.LookupEnv(key)
	}, cli.ReadFile)
	if err != nil {
		if jsonMode {
			return cli.writeCheck("configuration", "invalid_configuration", ExitUsage)
		}
		label := "configuration"
		if first := strings.Fields(err.Error()); len(first) > 0 {
			key := strings.TrimSuffix(first[0], ":")
			if keys[key] {
				label = key
			}
		}
		fmt.Fprintln(cli.Stderr, "FAIL", label, "— check the setting and mounted token with skyfeed config check locally.")
		return ExitUsage
	}
	var report diagnosticReport
	status := ExitSuccess
	check := func(name, label, code, action string) {
		if code != "ok" {
			status = ExitRuntime
		}
		if jsonMode {
			report.add(name, code)
			return
		}
		if action == "" {
			fmt.Fprintln(cli.Stdout, "PASS", label)
			return
		}
		fmt.Fprintln(cli.Stderr, "FAIL", label, "—", action)
	}
	check("configuration", "configuration and token file", "ok", "")
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	receiver := readsb.NewClient(cfg.ADSB.BaseURL, readsbTimeout)
	frame, err := receiver.FetchAircraft(ctx)
	code, action := sourceAdvice(err)
	if err == nil {
		freshness, _ := state.SourceFreshness(frame.FetchedAt, frame.Value.GeneratedAt, cfg.ADSB.AircraftPoll)
		if freshness != domain.HealthHealthy {
			code, action = "stale", "Check receiver time synchronization and whether aircraft.json is updating."
		}
	}
	check("aircraft", "aircraft.json", code, action)
	_, err = receiver.FetchReceiver(ctx)
	code, action = sourceAdvice(err)
	check("receiver", "receiver.json", code, action)
	_, err = receiver.FetchStats(ctx)
	code, action = sourceAdvice(err)
	check("stats", "stats.json", code, action)
	probe, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	live, ready, healthy, err := health.Inspect(probe, cfg.HealthAddr)
	switch {
	case err != nil:
		check("service", "service", "unreachable", "Check that SkyFeed is running in this network namespace and SKYFEED_HEALTH_ADDR serves /healthz.")
	case !live:
		check("service", "service", "offline", "SkyFeed is stopping or offline. Check the service supervisor.")
	case !ready:
		check("service", "service", "not_ready", "SkyFeed is starting. Check initialization and source connectivity if this persists.")
	case !healthy:
		check("service", "service", "degraded", "Inspect the local /healthz component states for degraded services.")
	default:
		check("service", "service live, ready and healthy", "ok", "")
	}
	if jsonMode {
		return cli.writeReport(report, status)
	}
	return status
}

func sourceAdvice(err error) (string, string) {
	if err == nil {
		return "ok", ""
	}
	switch source.ClassifyError(err) {
	case source.ErrorStatus:
		return "http_status", "Check the /data path and receiver HTTP access."
	case source.ErrorPayload:
		return "invalid_payload", "Check readsb JSON format and response size."
	default:
		return "unreachable", "Check SKYFEED_ADSB_BASE_URL, local DNS and receiver connectivity."
	}
}

func (cli CLI) verifyBackup(ctx context.Context, path, workDir string) int {
	if err := sqlite.VerifyBackup(ctx, path, workDir); err != nil {
		fmt.Fprintln(cli.Stderr, "Backup verification failed. Check the standalone file, schema and available working space.")
		return ExitRuntime
	}
	fmt.Fprintln(cli.Stdout, "Backup verified. Isolated restore, migrations, integrity checks and sample reads passed.")
	return ExitSuccess
}
