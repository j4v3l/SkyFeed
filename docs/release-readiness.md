---
layout: default
title: Release readiness
---

# Release readiness

The [v0.2.1 preview](releases/v0.2.1.md) includes all [eight roadmap features](roadmap.md).
The checks below separate repeatable
lab results from work that requires the operator's hardware and accounts.

## Upgrade rehearsal

1. Record the running image digest and current data volume. Create a new
   backup with the running binary. Keep an independent copy outside the live
   volume. The [operations guide](operations.md) covers permissions and restore
   paths.
2. Use the candidate binary to run `skyfeed backup verify /absolute/backup.db`.
   With read-only media, add an absolute writable working directory. The check
   migrates a temporary copy. It never opens the live database.
3. Restore the backup into an isolated test volume. Run `skyfeed migrate`
   there. The v0.2.0 schema is 19. Migrations 016–018 add optional
   quiet hours, minute coverage for hourly reports and personal dashboards.
   A legacy hour has unknown coverage. Existing member units are preserved.
   Migration 019 adds the server revision, live layout, role handoff state
   and retry receipts. Record the three bindings and review the
   [role ownership procedure](administration.md#let-skyfeed-manage-roles)
   before starting any version with startup pins.
4. In a development guild, run `skyfeed commands sync` for command schema 22
   and use a single bot instance. Check `skyfeed doctor` against a running
   service and receiver. Verify that the shared dashboard and existing rules
   still work before trying new commands.
5. Rehearse rollback with the original image and its matching pre-upgrade
   backup. Stop the process before restoring. Keep a copy of any newer data
   before rolling back. Restoring an older backup loses changes made since
   it was taken. Recheck the command schema for the restored version.

## Evidence recorded on 22 December 2026

| Check | Observed result | Boundary |
| --- | --- | --- |
| Build and test | Go tests on Linux AMD64 and emulated ARM64, native race tests, vet, staticcheck, dependency checks and tracked-source builds passed. | Emulation checks compatibility. Measure performance on the target hardware. |
| Containers | Both architectures passed offline recovery as non-root users with read-only root filesystems. A rootless Linux Compose test exercised new bot and agent volumes with synthetic credentials. | Existing populated volumes retain their ownership. |
| Published-image recovery | An isolated database created with the [v0.1.3 image](https://github.com/j4v3l/SkyFeed/releases/tag/v0.1.3) migrated from 15 to 18. Tests verified both backups, restored to an empty volume, rejected a corrupt file, rolled back to 15 and restored 18 again. | Synthetic rows and file replacement only. Real token validity, Discord delivery and production recovery remain open. |
| Agent lifecycle | A local HTTPS reverse proxy exercised a single-use invitation, signed delivery, restart, key revocation, replacement and credential reload. | The operator's private network and a real contributor remain untested. |
| Load | A [15-minute synthetic run](performance.md#community-exercise-results) exercised 100 feeders, 500 watches and the track limit. | The full service, storage and external services require a separate measurement. |

## Local administration rehearsal

On 26 December 2026 the local development builds passed `make check`,
the Linux ARM64 Go suite under emulation, and both ADSB-NIX dashboards'
139 checks with the optional socket rehearsal. Each station worker suite
passed 113 tests. The [interactive preview](administration.md#try-the-editor-in-chromium)
also passed a disposable channel edit, readback, mobile resize and cleanup.
An isolated x86-64 NixOS VM ran the live-mode dashboard
API with a synthetic station, Discord adapter, token and SQLite data.
The VM rejected an unauthorized peer in the socket group, exercised the
role handoff and confirmed intentionally empty tiers after a restart.
It restored the old database, used the v0.1.3 CLI and startup bindings
in a separate generation, then successfully upgraded again.

These are development checks. Production administration still needs a
dedicated Discord server and the owner's consent before rollout.

## Administration acceptance

- [ ] Run the isolated socket and [combined station tests](administration.md#test-locally) on the release candidate.
- [ ] Use a dedicated Discord server. Verify inspection as a linked member, edit one binding through Discord and a separate setting on the station, and verify both readbacks.
- [ ] Revoke access between review and apply, verify the denial and check the recovery path. Rehearse downgrade and restore before an ownership change.
- [ ] With the server owner’s prior approval, send one explicitly confirmed test. Keep production writes off until the owner accepts the pilot and opts in.

## Operator acceptance before stable release

- [ ] Run the full service for 24 hours on the intended ARM64 device. During
  a representative 15-minute period record CPU, peak RSS, dropped work,
  delivery latency, restart count, open file descriptors and database growth.
  Record the image digest and workload. Investigate sustained growth or
  missed deliveries before promotion.
- [ ] Rehearse production-style upgrade, backup verification, restore,
  rollback, Discord token rotation and disaster recovery with approved
  credentials. Record recovery time and data boundaries privately.
- [ ] Enroll an independent receiver through the chosen private mesh or
  authenticated HTTPS reverse proxy. Confirm a one-time enrollment, loss
  and recovery of contact, owner-approved rotation and removal of stale data.
- [ ] On desktop and mobile, check private dashboard filters, pagination and
  disabled feeders. Try watch preview, save, quiet hours across midnight and
  a server watch in a controlled test channel. Confirm permission checks
  before paging admin views. Review weather, airport activity, coverage gaps
  and partial traffic reports. Check moderation cancellation and confirmation
  with test accounts only.
- [ ] Confirm intended provider uses and visible credits using the
  [provider review](providers.md). Keep unresolved optional sources disabled.
- [ ] Keep the NixOS VM, quality, CodeQL and container checks passing on the
  candidate. Prepare the next version and release notes in a separate
  promotion review. Preserve existing tags and published artifacts.

Keep credentials, operational logs, receiver locations and private guild
details out of public validation notes.
