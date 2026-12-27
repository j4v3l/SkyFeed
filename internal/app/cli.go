package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/j4v3l/SkyFeed/internal/config"
	skydiscord "github.com/j4v3l/SkyFeed/internal/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/health"
	"github.com/j4v3l/SkyFeed/internal/source"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
	"github.com/j4v3l/SkyFeed/internal/telemetry"
)

const (
	ExitSuccess = 0
	ExitRuntime = 1
	ExitUsage   = 2
)

type CLI struct {
	Stdout    io.Writer
	Stderr    io.Writer
	LookupEnv config.LookupEnv
	ReadFile  config.ReadFile
}

func NewCLI(stdout, stderr io.Writer) CLI {
	return CLI{
		Stdout:    stdout,
		Stderr:    stderr,
		LookupEnv: os.LookupEnv,
		ReadFile:  config.ReadTokenFile,
	}
}

func (cli CLI) Execute(ctx context.Context, args []string) int {
	if len(args) == 0 {
		cli.usage()
		return ExitUsage
	}

	jsonMode := (args[0] == "doctor" || args[0] == "config" || args[0] == "source") && args[len(args)-1] == "--json"
	if jsonMode {
		args = args[:len(args)-1]
	}
	switch args[0] {
	case "run":
		if len(args) != 1 {
			cli.usage()
			return ExitUsage
		}
		return cli.run(ctx)
	case "doctor":
		if len(args) != 1 {
			cli.usage()
			return ExitUsage
		}
		return cli.doctor(ctx, jsonMode)
	case "healthcheck":
		if len(args) != 1 {
			cli.usage()
			return ExitUsage
		}
		return cli.healthcheck(ctx)
	case "version":
		if len(args) != 1 {
			cli.usage()
			return ExitUsage
		}
		_, _ = fmt.Fprintln(cli.Stdout, CurrentBuild().String())
		return ExitSuccess
	case "config":
		if len(args) != 2 || args[1] != "check" {
			cli.usage()
			return ExitUsage
		}
		return cli.configCheck(jsonMode)
	case "migrate":
		if len(args) != 1 {
			cli.usage()
			return ExitUsage
		}
		return cli.migrate(ctx)
	case "backup":
		if len(args) > 1 && args[1] == "verify" {
			if len(args) < 3 || len(args) > 4 {
				cli.usage()
				return ExitUsage
			}
			workDir := ""
			if len(args) == 4 {
				workDir = args[3]
			}
			return cli.verifyBackup(ctx, args[2], workDir)
		}
		if len(args) != 2 {
			cli.usage()
			return ExitUsage
		}
		return cli.backup(ctx, args[1])
	case "restore":
		if len(args) != 2 {
			cli.usage()
			return ExitUsage
		}
		return cli.restore(ctx, args[1])
	case "source":
		if len(args) != 2 || args[1] != "check" {
			cli.usage()
			return ExitUsage
		}
		return cli.sourceCheck(ctx, jsonMode)
	case "commands":
		if len(args) != 2 || args[1] != "sync" {
			cli.usage()
			return ExitUsage
		}
		return cli.commandsSync(ctx)
	default:
		cli.usage()
		return ExitUsage
	}
}

func (cli CLI) sourceCheck(ctx context.Context, jsonMode bool) int {
	cfg, err := config.LoadWith(cli.LookupEnv, cli.ReadFile)
	if err != nil {
		if jsonMode {
			return cli.writeCheck("configuration", "invalid_configuration", ExitUsage)
		}
		_, _ = fmt.Fprintf(cli.Stderr, "configuration error: %v\n", err)
		return ExitUsage
	}
	checkContext, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	upstreams, err := configureSources(cfg)
	if err != nil {
		if jsonMode {
			return cli.writeCheck("source", "invalid_source_configuration", ExitUsage)
		}
		_, _ = fmt.Fprintf(cli.Stderr, "source configuration error: %v\n", err)
		return ExitUsage
	}

	result, err := checkConfiguredSources(
		checkContext,
		upstreams.AircraftChecks,
		upstreams.Set.Receiver,
		upstreams.Set.Stats,
		upstreams.Readsb.ProviderID(),
	)
	if err != nil {
		if jsonMode {
			return cli.writeCheck("source", "source_unavailable", ExitRuntime)
		}
		_, _ = fmt.Fprintf(cli.Stderr, "source check failed: %v\n", err)
		return ExitRuntime
	}
	if jsonMode {
		return cli.writeCheck("source", "ok", ExitSuccess)
	}
	_, _ = fmt.Fprintf(cli.Stdout, "source valid: aircraft=%d receiver_version=%s messages=%d", result.ReadsbAircraft, result.ReceiverVersion, result.Messages)
	if len(result.AircraftCounts) > 1 {
		_, _ = fmt.Fprintf(cli.Stdout, " providers=%s", strings.Join(result.AircraftCounts, ","))
	}
	_, _ = fmt.Fprintln(cli.Stdout)
	return ExitSuccess
}

type sourceCheckResult struct {
	ReadsbAircraft  int
	ReceiverVersion string
	Messages        uint64
	AircraftCounts  []string
}

func checkConfiguredSources(
	ctx context.Context,
	aircraftSources []source.AircraftSource,
	receiverSource source.ReceiverSource,
	statsSource source.StatisticsSource,
	readsbProvider domain.ProviderID,
) (sourceCheckResult, error) {
	result := sourceCheckResult{AircraftCounts: make([]string, 0, len(aircraftSources))}
	var fetchErrors []error
	for _, provider := range aircraftSources {
		frame, fetchErr := provider.FetchAircraft(ctx)
		if fetchErr != nil {
			fetchErrors = append(fetchErrors, fmt.Errorf("%s aircraft: %w", provider.ProviderID(), fetchErr))
			continue
		}
		count := len(frame.Value.Aircraft)
		if provider.ProviderID() == readsbProvider {
			result.ReadsbAircraft = count
		}
		result.AircraftCounts = append(result.AircraftCounts, fmt.Sprintf("%s:%d", provider.ProviderID(), count))
	}
	receiver, receiverErr := receiverSource.FetchReceiver(ctx)
	stats, statsErr := statsSource.FetchStats(ctx)
	fetchErrors = append(fetchErrors, receiverErr, statsErr)
	if err := errors.Join(fetchErrors...); err != nil {
		return sourceCheckResult{}, err
	}
	result.ReceiverVersion = receiver.Value.Version
	result.Messages = stats.Value.Messages
	return result, nil
}

func (cli CLI) commandsSync(ctx context.Context) int {
	cfg, err := config.LoadWith(cli.LookupEnv, cli.ReadFile)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "configuration error: %v\n", err)
		return ExitUsage
	}
	logger, err := telemetry.NewLogger(cli.Stderr, cfg.LogFormat, cfg.LogLevel)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "logging error: %v\n", err)
		return ExitUsage
	}
	stats, err := skydiscord.RegisterCommands(ctx, cfg.Discord, logger)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "command sync failed: %v\n", err)
		return ExitRuntime
	}
	_, _ = fmt.Fprintf(cli.Stdout, "commands synchronized: created=%d updated=%d deleted=%d kept=%d ignored=%d\n", stats.Created, stats.Updated, stats.Deleted, stats.Kept, stats.Ignored)
	return ExitSuccess
}

func (cli CLI) backup(ctx context.Context, destination string) int {
	cfg, err := config.LoadWith(cli.LookupEnv, cli.ReadFile)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "configuration error: %v\n", err)
		return ExitUsage
	}
	store, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "backup open failed: %v\n", err)
		return ExitRuntime
	}
	defer store.Close()
	if err := store.Backup(ctx, destination); err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "backup failed: %v\n", err)
		return ExitRuntime
	}
	_, _ = fmt.Fprintf(cli.Stdout, "backup created: %s\n", destination)
	return ExitSuccess
}

func (cli CLI) restore(ctx context.Context, source string) int {
	cfg, err := config.LoadWith(cli.LookupEnv, cli.ReadFile)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "configuration error: %v\n", err)
		return ExitUsage
	}
	preserved, err := sqlite.Restore(ctx, source, cfg.DatabasePath)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "restore failed: %v\n", err)
		return ExitRuntime
	}
	_, _ = fmt.Fprintf(cli.Stdout, "restore complete; previous database: %s\n", preserved)
	return ExitSuccess
}

func (cli CLI) migrate(ctx context.Context) int {
	cfg, err := config.LoadWith(cli.LookupEnv, cli.ReadFile)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "configuration error: %v\n", err)
		return ExitUsage
	}
	store, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "migration failed: %v\n", err)
		return ExitRuntime
	}
	if err := store.Close(); err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "migration close failed: %v\n", err)
		return ExitRuntime
	}
	_, _ = fmt.Fprintln(cli.Stdout, "migrations applied")
	return ExitSuccess
}

func (cli CLI) run(ctx context.Context) int {
	cfg, err := config.LoadWith(cli.LookupEnv, cli.ReadFile)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "configuration error: %v\n", err)
		return ExitUsage
	}
	logger, err := telemetry.NewLogger(cli.Stderr, cfg.LogFormat, cfg.LogLevel)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "logging error: %v\n", err)
		return ExitUsage
	}
	if err := Run(ctx, cfg, logger); err != nil {
		logger.Error("SkyFeed stopped with an error", "component", "app", "event", "stop_error", "error", err)
		return ExitRuntime
	}
	return ExitSuccess
}

func (cli CLI) configCheck(jsonMode bool) int {
	if _, err := config.LoadWith(cli.LookupEnv, cli.ReadFile); err != nil {
		if jsonMode {
			return cli.writeCheck("configuration", "invalid_configuration", ExitUsage)
		}
		_, _ = fmt.Fprintf(cli.Stderr, "configuration error: %v\n", err)
		return ExitUsage
	}
	if jsonMode {
		return cli.writeCheck("configuration", "ok", ExitSuccess)
	}
	_, _ = fmt.Fprintln(cli.Stdout, "configuration valid")
	return ExitSuccess
}

func (cli CLI) healthcheck(ctx context.Context) int {
	address, err := config.HealthAddress(cli.LookupEnv)
	if err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "healthcheck configuration error: %v\n", err)
		return ExitUsage
	}
	checkContext, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := health.Check(checkContext, address); err != nil {
		_, _ = fmt.Fprintf(cli.Stderr, "healthcheck failed: %v\n", err)
		return ExitRuntime
	}
	return ExitSuccess
}

func (cli CLI) usage() {
	_, _ = fmt.Fprintln(cli.Stderr, "usage: skyfeed <run|doctor [--json]|healthcheck|migrate|backup PATH|backup verify PATH [WORKDIR]|restore PATH|source check [--json]|commands sync|version|config check [--json]>")
}
