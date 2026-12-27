# SkyFeed operations

For ADSB-NIX, follow the [private administration and recovery guide](administration.md).
Before the first upgrade, record `/settings roles list` and use the
currently installed binary to make a consistent backup. A NixOS rollback
can reapply role pins and cannot revert SQLite writes.

## Read-only diagnostics

Run `skyfeed doctor` on the same host or inside the running service container
(`docker compose exec skyfeed /skyfeed doctor` with your normal Compose flags).
It validates the configuration and mounted token locally, checks the three
readsb JSON endpoints and aircraft timestamps, then checks liveness, readiness
and overall status from `/healthz`. The checks have an eight-second network
budget. An empty aircraft list is valid.

The report uses fixed descriptions and setting names. It omits paths, secrets,
response bodies, IDs and network addresses. The command skips Discord,
optional providers and SQLite. Use `source check` for the configured fallback.
An exit code of 0 means all checks passed, 1 means a runtime check failed,
and 2 means usage or configuration needs attention. Fix configuration first
when the network checks are skipped.

For automation, each of these commands writes one JSON object to stdout and
keeps the same exit codes.

```sh
skyfeed config check --json
skyfeed source check --json
skyfeed doctor --json
```

A successful configuration check returns
`{"api_version":1,"checks":[{"name":"configuration","severity":"ok","code":"ok"}]}`.
A failed check uses severity `error` and a fixed code such as `invalid_configuration`,
`stale`, `unreachable` or `not_ready`. Receiver metadata and raw errors stay
out of the JSON. Run the text command locally for troubleshooting advice.

### Monitoring on the private health listener

```sh
curl --fail http://127.0.0.1:9090/api/v1/status
```

Use the configured health port. Keep this listener private. The versioned
endpoint returns HTTP 200 even during startup or degraded operation. Check
`ready` or use `/readyz` for an HTTP readiness probe. The response includes
`api_version`, `version`, `commit`, `status`, `live`, `ready`, and `uptime_seconds`.
It omits free-form component messages, deployment IDs and location details.

| Field | Meaning |
| --- | --- |
| `source.provider`, `source.age_seconds` | Active provider and age of the local aircraft snapshot. Age is null until the first fetch. |
| `discord.gateway`, `discord.last_heartbeat_at` | Connection state and last acknowledged heartbeat in UTC. The timestamp is null until the first acknowledgment. |
| `discord.queue_depth`, `discord.dropped` | Pending jobs and cumulative drops across the alert and Discord queues. |
| `discord.alerts` | Successful alert sends, policy suppressions and final failures since process start, plus `last_delivery_at` in UTC or null before the first delivery. |

The gateway is sampled every second. A disconnect clears readiness while
automatic reconnection runs. A resumed session restores the Discord portion
of readiness. A terminal gateway failure stops the service with an error so
the process supervisor can restart it. During deployment allow time for
Discord command synchronization before the first ready check.

### Checking delivery in Discord

Use the private `/audit` response for gateway, queue, alert and watch counts.
An alert suppressed by a server pause, routine squawk mute, disabled category
or category cooldown does not count as delivered. Quiet hours and watch
cooldowns act before queuing. They do not increment the outbound suppression
count. A category cooldown of zero disables that cooldown. Omitting the
option sets it to 15 minutes. The dedicated emergency stream bypasses routine
pauses, mutes and cooldowns. Its own category setting still applies.

`/watch preview` checks the current personal schedule and server routing.
The destination is shown only after Discord confirms the requester's access
to a text or announcement channel. SkyFeed also checks its own posting and
embed permissions. A preview does not reserve capacity or send a test alert.
For databases with more than 500 enabled watches, the engine evaluates the
first 500 enabled IDs in order. The others remain stored. Use `/watch list`
and disable or remove unneeded rules to bring the count within the limit.

## Linux Compose permissions

The v0.2.0 image prepares `/var/lib/skyfeed` and `/var/lib/skyfeed-agent` with
mode `0700` for container UID 65532. New named volumes inherit those
permissions. Existing populated volumes keep their previous ownership.
Back them up before making changes. Avoid deleting a volume to fix permissions.

A read-only bind mount preserves the host file's access rules. A token owned
by your login with mode `0600` can be unreadable to the container. With a
local Docker daemon and a filesystem that supports POSIX ACLs, run
`sh deploy/compose-access.sh discord skyfeed:local` from the repository root
for a new bot credential. Use `agent` for a new enrollment file. Supply your
trusted, locally available image name as the second argument if it differs.
The helper requires Linux `setfacl` and `stat` and a private `secrets` directory
owned by the caller with mode `0700`.

The helper runs a disposable offline migration with a synthetic token. It
checks the resulting host UID so user namespace mappings are respected. It
replaces access ACLs on the selected credential, granting read access only to
its owner and the mapped UID. For an agent it also grants the mapped user
search access to the dedicated enrollment directory without listing access.
The real credential is never mounted into the probe. Use `getfacl -n` to
inspect the result. A group mask in `ls -l` can reflect the named ACL entry
even when the owning group has no rights. Reapply after replacing the file or
changing Docker's UID mapping. For a secret manager or existing custom ACLs,
keep those access controls and grant equivalent read access directly.

For a fresh install pinned to v0.1.3, the published image lacks these state
directories. After building the current local image and preparing the token,
use the following command once with the same Compose project and empty volume.
It initializes ownership without opening SQLite. Then start the pinned image.

```sh
SKYFEED_IMAGE=skyfeed:local docker compose --env-file .env -f deploy/compose.yaml run --rm --no-deps skyfeed version
```

## Startup checks

1. Validate Compose rendering and `config check`.
2. Run `source check` from the final image. It must parse all three fixed JSON
   endpoints; HTTP 200 with an empty body is a failure.
3. Run `commands sync` in the development guild.
4. Start the service and require `/livez`, `/readyz`, and `/healthz` to pass.
5. Confirm `/metrics` has recent aircraft/receiver/stats success timestamps and
   that `skyfeed_aircraft_provider_active` reflects the expected provider.
6. When airplanes.live fallback is configured, confirm health JSON `privacy`
   shows the public airport code and radius only—never coordinates.
7. When adsb.lol enrichment is enabled, confirm the `adsblol` component is
   `healthy` and `skyfeed_adsblol_requests_total` advances during live traffic.

## Moving a local receiver

1. Check that readsb has the current receiver position. A moved device
   with an old static readsb setting will still select the old area.
2. For automatic selection, set `SKYFEED_AIRCRAFT_PROVIDER_ORDER=readsb`
   and `SKYFEED_PUBLIC_CENTER_AIRPORT_CODE=auto`. Remove both
   `SKYFEED_PUBLIC_CENTER_LATITUDE` and `SKYFEED_PUBLIC_CENTER_LONGITUDE`
   from every environment layer. Remove a fixed country override if the
   domestic rankings should follow the airport.
3. After applying a new configuration, check `/privacy` or the health
   response's `privacy.public_airport_code`. Only a public airport code
   should appear. An empty value can mean no usable position or no
   scheduled-service airport within 100 NM.
4. Confirm local weather with `/airport`. For a different location,
   select a city or airport code without changing the station. Automatic
   mode controls the local area and weather station. Other feeders keep
   their own settings.

Automatic selection needs v0.2.0 or later. On v0.1.3 set a fixed ICAO
code and its published airport coordinates. Do not pass `auto` to that release.

## Receiver and aircraft-source failures

The local source drives process readiness and source metrics. A community
agent that stops reporting for two minutes appears offline and drops out of
live views until a fresh delivery arrives. Agent retries retain the original
signature until the delivery expires, then resume with the latest queued sample.
After an outage, use `/feeders test` to check the last accepted delivery.
When replacing an agent key, stop the old sender, rotate its invitation and
enroll the replacement privately. Start a single sender and verify that the
newest aircraft appear under the original feeder name. Replacing credentials
discards unsent frames from the old identity. A restart reloads the persisted
sequence for the enrolled sender.

SkyFeed retains the last good snapshot, marks each source independently, and
does not replace state with empty, malformed, non-2xx, or oversized payloads.
An aircraft-source outage emits one high-priority alert; recovery requires two
healthy observations. `receiver.json` or `stats.json` failures do not stop the
aircraft pipeline.

When `airplanes-live` is configured after `readsb`, aircraft failover is
ordered and anti-flapping: readsb remains primary for receiver metadata and
statistics, while airplanes.live supplies aircraft snapshots only when readsb
aircraft polling fails. Fallback success is healthy; provider changes do not
create false message deltas. airplanes.live enforces one request per second and
rejects radii outside 1–250 NM. Treat HTTP 429 responses as operational signals
rather than ingest faults.

Route and airport enrichment failures open a circuit, serve cached values when
available, and never block ingest, emergency alerts, or snapshot publication.
Disable adsb.lol immediately with `SKYFEED_ADSBLOL_ENABLED=false`.

## Health and metrics

Native installations default to `127.0.0.1:9090`. Set `SKYFEED_HEALTH_ADDR`
explicitly if a private monitoring network requires another address. The Compose
bridge listens on all interfaces inside the container and publishes only to host
loopback. Existing explicit environment settings take precedence.

Health JSON is returned by `/livez`, `/readyz`, and `/healthz`. Besides aggregate
status, readiness, uptime, and component messages, each response embeds the same
`privacy` object used by `/privacy` (providers, public airport code, radius,
retention, attribution). Coordinates, receiver URLs, and guild identifiers are
never included.

Component keys to monitor:

| Component | Healthy when |
| --- | --- |
| `aircraft_source` | Active aircraft provider (`readsb` or `airplanes-live`) is healthy or degraded/stale within policy |
| `receiver_source` | Local receiver metadata is healthy, or disabled when unsupported |
| `stats_source` | Local statistics are healthy, or disabled when unsupported |
| `adsbdb` | `healthy` when opt-in enrichment is enabled, otherwise `disabled` |
| `adsblol` | `healthy` when route enrichment is enabled, otherwise `disabled` |

Prometheus metrics at `/metrics` intentionally use fixed labels only. Provider
observability series:

- `skyfeed_aircraft_provider_active{provider="readsb|airplanes-live"}`
- `skyfeed_source_capability_supported`, `skyfeed_source_health`,
  `skyfeed_source_requests_total`, `skyfeed_source_errors_total`,
  `skyfeed_source_payload_bytes_total`, `skyfeed_source_request_duration_seconds`,
  and `skyfeed_source_last_success_timestamp_seconds` with
  `{provider,capability}` where `capability` is `aircraft`, `receiver`, or
  `statistics`.
- `skyfeed_adsbdb_*` when ADSBDB enrichment is enabled.
- `skyfeed_adsblol_cache_total{result="hit|miss"}`,
  `skyfeed_adsblol_requests_total`, `skyfeed_adsblol_failures_total`,
  `skyfeed_adsblol_circuit_rejects_total`, `skyfeed_adsblol_queue_drops_total`,
  `skyfeed_adsblol_batches_total`, and
  `skyfeed_adsblol_cache_entries{kind="route|airport"}` when adsb.lol enrichment
  is enabled.

Never expect ICAO, callsign, guild, channel, user, airport-code, or coordinate
labels in metrics output.

## Database

SQLite uses WAL, foreign keys, a busy timeout, forward-only migrations, and one
bounded batch writer. Report rollups are coalesced in memory and flush every 15
seconds, at hour rollover, and during graceful shutdown. A crash can therefore
lose at most the unflushed report window, not live aircraft state. Transient
busy errors retry the same retained batch within a fixed budget and degrade
database readiness. A permanent/corrupt database disables durable
administration and keeps safe live aircraft commands and ingest running; it
must be repaired before readiness recovers. A full writer queue remains an
operational fault.

Migration 010 intentionally purges the derived route catalog and sightings,
then requires `adsb-lol` source metadata. Traffic rankings rebuild from new
adsb.lol observations; ADSBDB routes never enter SQLite. Use the binary's
`backup` command while running. Choose a new filename on a filesystem that
supports hard links. SkyFeed creates new databases and backups with owner-only
access. Check existing file permissions separately.

Run `skyfeed backup verify /absolute/backup.db [WORKDIR]` after each
backup. It returns 0 only after an isolated restore, migration to the current
schema, SQLite integrity and foreign-key checks, sample reads and cleanup.
Any failure returns nonzero. Use this in the job that creates your backups.
The command does not load the service configuration, open the live database
or contact any service. Supply a trusted, standalone backup without SQLite
sidecars. By default the private temporary directory sits beside the backup.
For read-only media, pass an absolute, writable working directory with space
for the restored database and migration journal. Keep a separate recovery
drill to validate real service startup and Discord access.

Stop the application before `restore`. Use a standalone SkyFeed backup. The
restore command checks the staged copy before moving the current database and
its WAL/SHM files to a shared timestamped rollback prefix. If only orphaned
sidecars remain, preserve them for recovery before retrying.

### Test a candidate image

Use `sh test/recovery/check-image.sh skyfeed:ci` with a locally built image.
The container check in CI runs this same procedure. It checks both Compose data paths
with disposable volumes, initializes a clean database, takes a backup, verifies it from
a read-only mount with a separate work directory, restores it and reopens the
database. It uses synthetic configuration and disables network access. It
does not test your production backup. Verify that file separately and rehearse
restoring it to an isolated environment.

## Upgrade and rollback

Back up SQLite, record the current immutable image tag/digest, pull the target
tag, recreate the service, and confirm health plus command schema. Roll back by
restoring the prior immutable image. Restore the database only if the forward
migration is incompatible with the prior binary; migrations themselves never
run backward.

## Fault isolation

- ADSBDB failures open a circuit and never block ingest or emergency state.
- adsb.lol route/airport failures open a separate circuit and never block ingest
  or emergency state.
- airplanes.live fallback is cancellation-safe and never logs URLs or center
  coordinates on errors.
- Discord disconnects leave ingest/rules active while fixed critical, alert,
  and background lanes prevent report/dashboard retries from delaying
  emergencies and coalesce dashboards and normal duplicate alerts.
- Recent tracks are sampled at most every five seconds, kept only in bounded
  memory for 15 minutes, and rendered locally on demand. A restart clears them.
- pprof is disabled unless `SKYFEED_PPROF_ADDR` is explicitly set to loopback.
- Metrics never label ICAO, callsign, guild, channel, user IDs, airport codes,
  or coordinates.

## Role and moderation recovery

A Discord Administrator can bootstrap or repair `/settings roles` bindings.
SkyFeed uses existing roles only; it never creates roles and does not need
Manage Roles on the bot. Keep the bot role above members it may moderate and grant the bot
only Moderate Members, Kick Members, and Ban Members in addition to its normal
message permissions.

On startup, SkyFeed can auto-bind access tiers when these env vars are set:
`SKYFEED_DISCORD_ADMIN_ROLE_ID`, `SKYFEED_DISCORD_OPERATOR_ROLE_ID`, and
`SKYFEED_DISCORD_MODERATOR_ROLE_ID`. The `@SkyFeed Admin` Discord role should
include **Manage Roles** so admins can assign Operator and Moderator roles to
members. Set channel permissions in Discord using the table below, then post
the server rules to `#server-guide`.

### Channel access by role

| Channel group | Who can view | Who can post |
| --- | --- | --- |
| Bot feeds (`#live-radar`, `#flight-alerts`, `#emergency-squawks`, `#flight-reports`, `#interesting-aircraft`) | Everyone | SkyFeed bot only |
| Staff (`#operations-log`, `#moderation-log`) | Admin, Operator, Moderator | Staff roles + bot |
| Rules (`#welcome`, `#server-guide`) | Everyone | Admin + bot |
| `#announcements` | Everyone | Admin + bot |
| Community (chat, spotting, `#bot-commands`) | Everyone | Everyone |

Viewer slash commands work in any channel without Send Messages permission.

Configure a `moderation` channel binding before enabling staff workflows.
Completed actions are not rolled back when log delivery fails: the durable
outbox retries across restarts with bounded backoff. Inspect `/moderation case`
or `/moderation history` privately to reconcile an action. Cases older than 365
days are deleted in bounded batches. A missing or inaccessible moderation-log
channel should be treated as an operational fault.

## Interesting aircraft channel

SkyFeed posts first sightings of plane-alert-db matches (Mil, Gov, Pol, Civ) to
the `interesting` channel binding. Matching is **feeder-only**: aircraft must
come from the local `readsb` provider; airplanes.live fallback sightings never
trigger interesting alerts.

Configure the binding before expecting delivery:

```text
/settings channels purpose:Interesting aircraft channel:#interesting-aircraft
/settings test purpose:Interesting aircraft
```

Verify health component `planealert` is `healthy` and logs show
`plane-alert-db reference updated` with a non-zero record count. Confirm
`interesting_aircraft_seen` grows only on first ICAO sightings (restarts restore
the seen set from SQLite).

Use `/alerts configure category:Interesting aircraft` to disable delivery or
override cooldown/destination. Pause/resume via `/settings pause-alerts` and
`/settings resume-alerts` applies to interesting alerts as well.

Before granting staff access, test a hierarchy rejection and a harmless warning
against a consenting test account. Never test kick or ban against an unrelated
user.

## Disaster recovery drill

Quarterly: create a backup, stop the service, restore into a disposable volume,
run migrations and repository tests, start against a fake receiver, verify
rules/cooldowns, then remove the disposable environment. Record elapsed time,
image digest, backup size, and any manual correction.
