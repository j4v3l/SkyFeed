---
layout: default
title: Project status
---

# Project status

[v0.2.0](releases/v0.2.0.md) is a public preview. A stable
release still requires validation on the deployment host and in a real guild.

## New in v0.2.0

Local readsb metadata can select the nearest scheduled airport. The shared
boards open private flight views. Try `/radar`, `/airport`, `/traffic` and
`/help` in the [local card preview](../README.md#discord-interface) with
`make preview` before registering the new command schema.

All [eight roadmap items](roadmap.md) are implemented. Members can preview a
watch, set quiet hours, save a private dashboard and inspect feeder handoffs.
Administrators can review delivery history, and operators can compare
completed traffic periods. The CLI adds `doctor` and `backup verify`.

This preview uses Discord command schema 22 and SQLite schema 19.
It includes [opt-in station administration](administration.md), shared
settings validation, a read-only health API and an optional local assistant.
Production writes remain off until a test-server pilot and explicit opt-in.
Back up the database and use the [release checklist](release-readiness.md)
before upgrading.

## Available in the preview

- Bounded polling for readsb aircraft, receiver, and statistics JSON with
  immutable last-known-good snapshots and independent source health.
- Native Discord commands, autocomplete, mobile-first cards, pagination,
  weather, inferred airport movement, memory-only tracks, dashboard updates,
  reports, live flight leaders, personal display units, and privacy-aware help.
- Exact and best-effort watch rules, emergency squawk handling, cooldowns,
  hysteresis, feeder-health recovery, and separate alert priorities.
- Existing-role access tiers and moderation with Discord permission and role
  hierarchy enforcement, private confirmation, audited message deletion, durable cases,
  and bounded log retries.
- SQLite WAL persistence with forward-only migrations, coalesced report writes,
  backup/restore commands, and no one-second raw snapshot retention.
- Optional ADSBDB, adsb.lol, airplanes.live, AviationWeather.gov, and
  plane-alert-db adapters with bounded clients, caches, attribution, and typed
  provenance.
- One local feeder plus administrator-invited outbound agents. Community
  snapshots are signed, sequence checked, coordinate stripped, size limited,
  and accepted only through opt-in HTTPS ingress.
- Distroless non-root Docker images for Linux AMD64 and ARM64, Docker Compose,
  Nix packages, and hardened NixOS services for the bot and agent.

## Deliberate boundaries

- One active Discord Gateway and alert-processing leader.
- No public receiver endpoint, arbitrary receiver URL, or general LAN proxy.
- No Message Content intent or default allowed mentions.
- No Redis, PostgreSQL, raw flight-history database, or durable ADSBDB routes.
- No claim that inferred movement or community aircraft classifications are
  authoritative.

## Stable-release gates

- Complete the 24-hour soak and 15-minute CPU/RSS measurement on the intended
  ARM64 host.
- Keep the x86_64 NixOS VM service test passing in CI.
- Rehearse upgrade, rollback, backup/restore, token rotation, and disaster
  recovery using the published image.
- Exercise a community feeder over the selected private mesh or authenticated
  HTTPS reverse proxy.
- Complete desktop and mobile acceptance in a development guild.

See [performance.md](performance.md) for current measurements and
[release readiness](release-readiness.md) for verified results and open checks.
