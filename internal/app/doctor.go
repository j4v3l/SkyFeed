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
func (cli CLI) doctor(ctx context.Context) int {
	keys := map[string]bool{}
	cfg, err := config.LoadWith(func(key string) (string, bool) {
		keys[key] = true
		return cli.LookupEnv(key)
	}, cli.ReadFile)
	if err != nil {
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
	fmt.Fprintln(cli.Stdout, "PASS configuration and token file")
	status := ExitSuccess
	check := func(label, action string) {
		if action == "" {
			fmt.Fprintln(cli.Stdout, "PASS", label)
			return
		}
		fmt.Fprintln(cli.Stderr, "FAIL", label, "—", action)
		status = ExitRuntime
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	receiver := readsb.NewClient(cfg.ADSB.BaseURL, readsbTimeout)
	frame, err := receiver.FetchAircraft(ctx)
	action := sourceAdvice(err)
	if err == nil {
		freshness, _ := state.SourceFreshness(frame.FetchedAt, frame.Value.GeneratedAt, cfg.ADSB.AircraftPoll)
		if freshness != domain.HealthHealthy {
			action = "Check receiver time synchronization and whether aircraft.json is updating."
		}
	}
	check("aircraft.json", action)
	_, err = receiver.FetchReceiver(ctx)
	check("receiver.json", sourceAdvice(err))
	_, err = receiver.FetchStats(ctx)
	check("stats.json", sourceAdvice(err))
	probe, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	live, ready, healthy, err := health.Inspect(probe, cfg.HealthAddr)
	switch {
	case err != nil:
		check("service", "Check that SkyFeed is running in this network namespace and SKYFEED_HEALTH_ADDR serves /healthz.")
	case !live:
		check("service", "SkyFeed is stopping or offline. Check the service supervisor.")
	case !ready:
		check("service", "SkyFeed is starting. Check initialization and source connectivity if this persists.")
	case !healthy:
		check("service", "Inspect the local /healthz component states for degraded services.")
	default:
		check("service live, ready and healthy", "")
	}
	return status
}

func sourceAdvice(err error) string {
	if err == nil {
		return ""
	}
	switch source.ClassifyError(err) {
	case source.ErrorStatus:
		return "Check the /data path and receiver HTTP access."
	case source.ErrorPayload:
		return "Check readsb JSON format and response size."
	default:
		return "Check SKYFEED_ADSB_BASE_URL, local DNS and receiver connectivity."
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
