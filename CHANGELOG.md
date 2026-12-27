# Changelog

Notable user-facing changes are recorded here. SkyFeed follows semantic
versioning after the first public preview.

## 0.2.1 - 2026-12-27

### Fixed

- The container's revision label now identifies the promoted release commit.
  Both executables report the image creation timestamp. The release workflow
  checks those values against the published digest before signing.
- The bot and agent behave as in v0.2.0. No additional migrations are needed.

## 0.2.0 - 2026-12-27

### Added

- [Private ADSB-NIX administration](docs/administration.md) with linked
  Discord accounts, read-only inspection, command access checks and
  separate write grants for each settings section.
- Reviewed channel routing, emergency safeguards, in-place report and
  shared watch edits, default units, feeder and live message layout.
- Native support for the optional ADSB-NIX assistant and a private
  `/diagnose` command with live authorization.
- Automatic airport selection from local readsb metadata, offline city and
  airport search from the help menu, and nearby airport switching.
- A private `/radar` map with zoom and flight-phase filters. Public boards
  and private help menus link to airport, traffic and aircraft cards.
- `make preview` builds an offline card gallery using sample observations.
- Private personal dashboards, watch previews, daily quiet hours and recent
  feeder handoffs in aircraft cards.
- A private feeder reliability view and traffic comparisons for completed UTC
  hours, days and weeks with explicit sample coverage.
- Read-only `skyfeed doctor` diagnostics and `skyfeed backup verify` for
  isolated restore and migration checks.

### Changed

- Flight leaders group repeated rankings. Aircraft ages now account for
  older observations when several feeders report at different times.
- SkyFeed now uses Discord command schema 22 and SQLite schema 19.
  Before the first upgrade or restart, record `/settings roles list` and
  make a verified backup. Older report rows have unknown minute coverage.
- Nonzero startup role IDs are locked in both Discord and the station.
  A reviewed handoff can move them into SkyFeed after two verified starts.
- Updated Go, container, Nix and dependency pins. The existing CI workflow now
  verifies fresh data volumes, offline recovery and new commit attribution.
- Reduced per-sample copying in bounded aircraft history and added a
  reproducible 100-feeder exercise.

### Fixed

- Queued reports and watch matches are rechecked before delivery. Server
  edits share one revision and retry receipts across both interfaces.
- Agent recovery, single-use confirmations, local file handling, feeder
  capacity enforcement and command option delivery.
- Fresh non-root Compose installations now initialize private state paths.
  A Linux helper prepares access for file-mounted credentials.

See [release readiness](docs/release-readiness.md) for remaining validation.

## 0.1.3 - 2026-09-09

### Changed

- Reduced repeated text in movement and interesting-aircraft alerts. Movement
  evidence and uncertainty now share one explanation, and community categories
  use readable names such as Military and Government.
- Added explicit observation rows, shorter aircraft overviews, consistently
  spaced leader records, grouped altitude numbers, and Open reference buttons.
- Limited shared fact lines to two values and added reviewed JSON card fixtures.
- Updated compression, SQLite, the Go container builder, and QEMU setup action,
  including the matching Nix dependency hash.

## 0.1.2 - 2026-08-29

### Changed

- Hardened administrator-approved feeder names for local and invited receivers,
  including Unicode-aware validation, immediate live refresh, and restart-safe
  persistence. A server can select any approved feeder as its default view.
- Added separate Imperial, Aviation, and Metric display choices. New and
  existing server defaults move to U.S. Imperial measurements while explicit
  member preferences remain unchanged.
- Applied the selected units consistently to weather, aircraft, movement and
  high-interest alerts, tracks, reports, flight leaders, privacy disclosures,
  feeder diagnostics, dashboards, and administrator audits.
- Added secure Admin-only message deletion by message link, ID, or Discord
  context action, with native Manage Messages enforcement, private confirmation,
  durable moderation audit records, and no stored message content.
- Added one persistent live flight-leaders card in the configured reports
  channel, refreshed in place with fastest, slowest, highest, and lowest fresh
  airborne aircraft from the deduplicated all-feeder view.
- Reduced community aggregate allocation volume while preserving immutable
  snapshots and deterministic feeder attribution.
- Partitioned watch-rule indexes and state by feeder, keeping emergency
  deduplication independently protected across the community view.
- Moved enrichment discovery and route prefetch to the deduplicated aggregate,
  with bounded tracking, rotating scans, and once-per-second telemetry.
- Made track sampling skip off-cycle aggregate updates and use bounded LRU
  eviction without temporary visibility maps or eviction sorts.
- Reused agent compression state, separated Discord emergency and interaction
  workers, and classified transient versus permanent SQLite writer failures.

### Performance

- Added realistic 1,000-aircraft readsb, agent codec/ingress, concurrent-rule,
  track-store, and full 100-feeder pipeline benchmarks.
- Recorded statistically significant improvements in aggregate, ingest,
  replay, and heterogeneous rule workloads in `docs/performance.md`.

## 0.1.1 - 2026-08-28

### Changed

- Added a protected `dev` integration branch and a version-gated `dev` to
  `main` promotion workflow.
- Successful `main` CI now publishes the checked-in version once, including
  AMD64/ARM64 images, SBOM, provenance, vulnerability scanning, signing, and
  an immutable GitHub prerelease.
- Removed the hosted Nix cache upload that delayed completed checks; Nix still
  runs the full flake validation on every development and promotion build.
- Updated `github.com/klauspost/compress` from 1.18.4 to 1.19.2.

## 0.1.0 - 2026-08-27

### Added

- Local readsb ingestion, immutable snapshots, receiver health, rules, alerts,
  reports, emergency squawk handling, and a responsive Discord interface.
- Weather summaries, inferred approach/landing/departure trends, memory-only
  tracks, route and airport enrichment, and provider-aware attribution.
- Role-based administration and moderation with confirmation, audit history,
  durable delivery, and Discord hierarchy enforcement.
- Invited community feeders using outbound agents, Ed25519 identity, replay
  protection, privacy stripping, and bounded aggregate views.
- Interesting-aircraft and independently configurable high-interest metadata
  alerts. Community classifications are explicitly labeled as leads to verify.
- Docker Compose, signed multi-architecture release automation, Nix/NixOS
  packaging, health endpoints, metrics, backups, and recovery documentation.

### Security and privacy

- Discord tokens are file-mounted and excluded from source and images.
- Containers run non-root with a read-only root filesystem and no Linux
  capabilities.
- Receiver coordinates, private URLs, and high-cardinality identifiers are
  excluded from public presentation and telemetry.
- External clients use bounded bodies, strict redirects, timeouts, rate limits,
  and bounded caches or queues.

### Preview limitations

- The required 24-hour ARM64 soak is not yet complete.
- Community ingress remains disabled until an administrator configures a
  private mesh or authenticated HTTPS endpoint and creates an invitation.
- SkyFeed is informational and must not be used for navigation, flight safety,
  or authoritative claims about an aircraft's activity.
