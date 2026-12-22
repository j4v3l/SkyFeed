---
layout: default
title: Roadmap
---

# Roadmap

All eight priorities from the previous roadmap are on `dev`. The latest
published preview is still [v0.1.3](releases/v0.1.3.md). To try the new
commands, build `dev` and sync command schema 20 in a development guild.
Read the [upgrade and acceptance checklist](release-readiness.md) before
using an existing database.

## Implemented on dev

| Priority | How to try it | What to expect |
| --- | --- | --- |
| 1. Feeder reliability | [`/feeders reliability`](https://github.com/j4v3l/SkyFeed/pull/50) | Admins with Manage Server see delivery uptime, gaps and recovery since the first fresh frame. Counters reset on restart, disable or rotation. |
| 2. Diagnostics | [`skyfeed doctor`](https://github.com/j4v3l/SkyFeed/pull/51) | Check local configuration, readsb and service health without contacting Discord or opening SQLite. |
| 3. Watch preview | [`/watch preview`](https://github.com/j4v3l/SkyFeed/pull/52) | See examples privately before saving a personal watch. Metadata lookups use the existing cache. |
| 4. Aircraft handoffs | [`/aircraft` → More aircraft actions → Feeder handoffs](https://github.com/j4v3l/SkyFeed/pull/53) | Review sampled overlap and gaps for approved feeders in the last 15 minutes. Coverage alone cannot establish a flight path. |
| 5. Personal quiet hours | [`/preferences quiet-hours`](https://github.com/j4v3l/SkyFeed/pull/52) | Pause personal watches on a daily schedule. Server watches and emergency alerts continue. |
| 6. Traffic comparisons | [`/reports compare`](https://github.com/j4v3l/SkyFeed/pull/53) | Operators compare adjacent completed UTC hours, days or weeks. Missing coverage suppresses changes. Counts are sightings, so one aircraft may appear repeatedly. |
| 7. Restore checks | [`skyfeed backup verify /absolute/backup.db`](https://github.com/j4v3l/SkyFeed/pull/51) | Rehearse a restore and migration privately. The [image check](https://github.com/j4v3l/SkyFeed/pull/56) also exercises recovery in CI. |
| 8. Personal dashboard | [`/dashboard show`, `save` and `reset`](https://github.com/j4v3l/SkyFeed/pull/54) | Save one private aircraft view per member and server. Shared displays stay unchanged. |

## Before v1.0

The [release checklist](release-readiness.md) tracks the remaining evidence.
The next priorities are a sustained run on the intended ARM64 host, a
real invited feeder, a live upgrade and recovery rehearsal, desktop and
mobile Discord acceptance, and approval of the provider uses for the deployment.
Keep the x86_64 NixOS VM test green. The [performance results](performance.md)
cover synthetic traffic and the [operations guide](operations.md) covers
local recovery.

## Recommended next features

These are proposals. The release checks above come first.

| Rank | Feature | Why it helps | First acceptance test |
| --- | --- | --- | --- |
| 1 | Private notification delivery check | Members can preview a match today but may still wonder where an alert goes. | Show the effective destination, quiet window and cooldown in a private reply. Respect channel visibility and send no test alert. |
| 2 | Feeder recovery notifications | Operators can miss a short outage between dashboard checks. | Opt in to one delayed outage notice and one recovery notice per incident using only the approved feeder name. |
| 3 | Upgrade preview | Operators need to know what will change before switching images. | Show pending schema changes and command additions or removals from a backup and a saved command manifest without changing either. |
| 4 | Weekly traffic digest | Spotters can follow local patterns without repeatedly generating reports. | Reuse completed periods, label missing minutes and deliver one opt-in summary per server per week. |
| 5 | Provider access checks | Provider access conditions can change independently of a receiver. | Report which optional providers are enabled, whether required credentials are configured and when the last request succeeded. Keep identifiers and credentials private. |
| 6 | Member data controls | Members can clear individual preferences today. A single review would make those controls easier to find. | Show a private inventory and offer a confirmed reset of personal settings and watches while preserving server records. |

## Longer term

- Revisit PostgreSQL, shared leases and Redis if multiple active replicas are
  needed. Keep one active Discord and alert leader today.
- Evaluate a LAN emergency path if outage testing demonstrates a need.
- Consider PGO or a decoder change only after profiling representative workloads.
- Longer history would need explicit opt-in, a disk budget and retention controls.

Keep receivers private, bound queues and caches, and keep optional enrichment
separate from live state and safety-sensitive decisions.
