---
layout: default
title: Roadmap
---

# Roadmap

SkyFeed [v0.1.3](releases/v0.1.3.md) is the current public preview. See
[project status](project-status.md) for features available today.

## Proposed features

These ideas are ranked by the problems they solve for spotters and operators,
the work involved, and their privacy impact. They are proposals for future
releases. The validation work below takes priority for v1.0.

| Rank | Proposal | What it would do | Effort |
| --- | --- | --- | --- |
| 1 | Feeder reliability dashboard | Show admins delivery gaps, uptime and recovery times by approved feeder name. Keep hostnames and coordinates private. | Medium |
| 2 | `skyfeed doctor` | Combine configuration, source and health checks in one read-only diagnostic. Give operators a redacted action list without contacting Discord. | Small |
| 3 | Watch preview | Show matching aircraft on the selected feeder before saving a rule. Explain matches privately without sending alerts or starting cooldowns. | Small |
| 4 | Aircraft handoffs | Show when a flight moves between approved coverage areas using recent in-memory sightings. Mark overlapping coverage and gaps. | Medium |
| 5 | Personal quiet hours | Let members pause routine personal watch notifications on a schedule. Keep emergency and server alerts independent. | Medium |
| 6 | Traffic comparisons | Compare completed hours, days or weeks with previous periods using existing rollups. Mark missing samples and distinguish sightings from unique aircraft. | Medium |
| 7 | Automated restore checks | Restore a backup to an isolated temporary database and check migrations and sample reads without touching live data. | Medium |
| 8 | Personal dashboard | Save a member's preferred feeder and filters for a private view. Keep shared dashboards and retention settings unchanged. | Large |

## Before v1.0

- Complete a 24-hour soak and a 15-minute CPU/RSS measurement on the intended
  ARM64 host.
- Keep the x86_64 NixOS VM service test passing in CI.
- Rehearse live upgrade, rollback, backup/restore, token rotation, and disaster
  recovery from the published container image.
- Exercise a real community-feeder invitation through the chosen private mesh
  or authenticated HTTPS reverse proxy.
- Complete development-guild acceptance on desktop and mobile for aircraft,
  weather/activity, alerts, reports, feeder administration, and moderation.
- Reconfirm data-use terms and attribution for every optional provider.

## Later, when justified

- Add PostgreSQL, shared leases, or Redis only if multiple active replicas are
  introduced.
- Add a LAN agent emergency path only if outage testing demonstrates a clear
  resilience need.
- Consider PGO or a different JSON decoder only after representative profiles
  show a stable bottleneck and benchmarks demonstrate a material improvement.
- Consider longer historical retention only as an opt-in subsystem with
  explicit disk and privacy limits.

New work must preserve private receiver networking, bounded queues and caches,
one active Discord/alert leader, domain independence from adapters, and the rule
that optional enrichment never determines live or safety-sensitive state.
