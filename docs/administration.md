---
layout: default
title: Private station administration
---

# Private station administration

**Available in SkyFeed v0.2.0.** SkyFeed v0.1.3 supports the existing Discord
commands and monitoring. It has no management socket. The new integration
requires a compatible ADSB-NIX dashboard, a Linux host, a single configured
Discord server and explicit opt-in by the host operator. The default is off.

## Start with inspection

Before the first upgrade or restart, record `/settings roles list`, including
empty tiers, and follow [the backup steps below](#create-a-restore-point).
Use a dedicated test server first. The following example assumes both NixOS
modules have been imported, the bot is enabled and the station already has
its Discord credential in **Secrets**.

```nix
{
  services.skyfeed.administration = {
    enable = true;
    stationName = "Tower station";
    peerUser = "adsb-dashboard";
    writeSections = [ ];
  };
  services.adsb.dashboard.skyfeedManagement.enable = true;
}
```

Use a public station label that the Discord administrator will recognize.
Keep private coordinates, phone numbers and credentials out of it. Review,
build and test the station candidate through the usual host deployment process.

1. Open **Operations → SkyFeed** as a station Admin. Operators can monitor
   the service. Viewers have no bot page.
2. Select **Manage bot → Get link code**. In the configured Discord server,
   run `/settings dashboard link` and enter the code. Check the server,
   account and station in the private Discord prompt, then confirm. Decline
   unexpected requests. Keep the code out of chat and screenshots.
3. Inspect the linked account, last read time, revision and available sections.
   A link lasts up to ten minutes. A one-time code expires after two minutes.
   Close the editor, select **Unlink**, or run `/settings dashboard unlink`
   to end access. A reconnect, expired station session or changed member
   authorization requires a fresh link.

If **Manage bot** is missing, check the applied release, both opt-ins,
service user, service state, recent status, gateway heartbeat and command
sync. The normal health endpoints stay read-only. A healthy older bot,
an offline project or a missing socket cannot enable this feature.

## Review one change

The browser keeps the draft outside station **Changes**. **Review** shows
the server, previous values, proposed values, routing effects and required
approvals. Reviews expire after three minutes. **Apply to bot** rechecks
Discord access, bot readiness, host ownership, the revision and the exact
reviewed values. **Verified** requires a fresh read of the saved values.
Slash commands use the same validation, storage and revision.

| Section | Behavior |
| --- | --- |
| Channels | Choose a visible text or announcement channel. SkyFeed checks View Channel, Send Messages and Embed Links. Live posts and reports also need Read Message History. A category override wins over a binding. High-interest aircraft can fall back to the interesting-aircraft channel. Clearing a binding leaves old messages in place. |
| Server defaults | Set units, an approved enabled feeder or the shared live layout. Compact retains emergency signals and weather. Personal units, filters and private dashboards stay with each member. Host refresh intervals and providers can require a restart. |
| Roles and permissions | Inspect a role in a channel to see the required tier, member permissions, bot permissions and any missing grants. **Unknown** means other roles, individual overwrites or a target’s role order can affect the answer. Create roles, reorder them and grant native permissions in Discord. |
| Alerts | Configure watch, emergency, feeder health, airport movement and aircraft categories. Routine pauses and squawk mutes leave enabled emergency delivery and scheduled reports alone. Emergency changes need a separate acknowledgement. This build accepts zero for no extra category cooldown. Individual watch cooldowns still apply. |
| Reports and watches | Daily reports cover the prior UTC day. Weekly periods start Monday at 00:00 UTC. Each schedule has its own channel. Edit the frequency or destination in place. Changing frequency starts the new period at the next UTC boundary. Edit the match and feeder of a shared watch without changing the author or cooldown. Preview a rule against available traffic without dispatching anything. Disable a rule to retain its history. Deletion requires confirmation. Personal rules and quiet hours are excluded. |

**Send test** is a separate action. Confirm the named channel only with
the server owner's approval. Opening the editor, previewing and saving
never send a test. Normal scheduled deliveries and live refreshes remain
active. An uncertain send is recorded before contacting Discord. Check the
channel and request status before considering another test.

If the revision changes, compare the refreshed values with your draft.
If the refresh fails, **Reload values** keeps the draft while you retry.
A changed test destination requires choosing the binding again in
**Channels**. After a timeout, use **Check status** to retrieve the receipt.
A receipt and a fresh read are required to claim a saved change.

**Review previous values** offers to restore what the accepted review
replaced, including another admin’s intervening edit. This starts a fresh
review against the current revision if the previous value is still eligible.
Restoring a removed rule requires creating a new rule. A station rollback
cannot undo runtime SQLite edits.

## Authorization and rollout

A station Admin must also link a current member of the configured server.
SkyFeed checks the member and effective permissions on every protected
read and again when applying. Operators need Manage Server for alerts,
schedules and shared watches. Server settings, pauses and mutes require
SkyFeed Admin and Manage Server. Tier changes additionally require the
member's Manage Roles and an exact, private `/settings dashboard approve`
confirmation. Approval expires after 60 seconds. A different member,
revision or replacement draft cannot reuse it. The owner and Discord
Administrators retain administrative recovery. Keep Administrator and
Manage Roles off the **bot**.

Keep production writes off until the test server pilot passes and the
owner opts in. For the pilot, start with `writeSections = [ "channels"
"defaults" ];`. Verify a change in both directions between Discord and the
station. Test rejection after a permission loss. Pilot roles separately
using the handoff below. Then opt in to `"alerts"`, `"reports"` and
`"watches"` individually. Verify pause, routing, a conflict and a reconnect
without sending production messages. Only perform a single explicit test
with prior owner approval. Custom per-command restrictions are future work.

See [access and moderation](access-and-moderation.md), Discord's
[permission model](https://docs.discord.com/developers/topics/permissions)
and [private interaction responses](https://docs.discord.com/developers/interactions/receiving-and-responding).

## Create a restore point

1. Before upgrading, record `/settings roles list` in the configured server.
   Write down the IDs for Admin, Operator and Moderator. Mark an empty tier
   as `none`. Record the running release, generation, application and guild.
2. With the **currently installed binary** and existing service environment,
   create a standalone backup as the service user. Use a private directory,
   a new filename and `umask 077`. The backup command opens the source
   database, so using a newer binary here could already migrate it.

   ```sh
   umask 077
   skyfeed backup /var/lib/skyfeed/before-administration.db
   ```

3. Keep a protected independent copy outside the service data directory.
   Avoid copying a live SQLite file by itself. Never put a database, token or
   backup in the Nix store. Make the host copy readable only by the service
   account. For a handoff use an owner-only regular file, such as mode
   0600. Symlinks and aliases of the active database are rejected. Allow
   space to rehearse a restore and migration.
4. With the **candidate binary**, verify a copy before starting the upgrade.

   ```sh
   skyfeed backup verify /var/lib/skyfeed/before-administration.db /var/lib/skyfeed
   ```

   Verification restores into a private temporary directory, runs migrations
   and checks integrity and foreign keys. The role handoff also verifies the
   server, recorded bindings and identity of that backup.

## Let SkyFeed manage roles

**Existing installations stay pinned.** Every nonzero startup role ID is
reapplied at startup. Dashboard edits and Discord commands cannot overwrite
a pin. The roles view distinguishes the configured ID, effective mapping,
deleted role and unbound tier. A tier without a pin remains editable unless
a handoff is pending.

1. On a compatible build, retain all startup IDs, keep
   `services.skyfeed.roleOwnership.mode = "pinned";` and point
   `services.skyfeed.roleOwnership.backupFile` at the private, verified
   pre-upgrade host copy. Enable the `"roles"` write section on the test
   station. Inspect the current roles and confirm the owner can recover.
2. Choose **Let SkyFeed manage roles**. Enter all three recorded IDs or
   `none`. Compare each recorded value with the current mapping and pin.
   Explicitly select the target value for every tier, including any deliberate
   **Unbound** choice. Review and privately approve as the linked member.
   Apply to stage the handoff. Editing is locked. **Cancel handoff** is
   available before starting the trial and also requires private approval.
3. In a reviewed host candidate set `services.skyfeed.roleOwnership.mode =
   "skyfeed";`, retain the same backup file and remove the three startup
   role assignments together. The systemd unit also unsets all three
   variables, including any left in an older environment file.
4. Start the trial. The bot compares the stored bindings with the reviewed
   originals, then saves the selected targets and first-start marker in one
   transaction. Link again and compare `/settings roles list` with the
   review. Check the owner's recovery path. Restart SkyFeed a second time
   during the trial. Check the same IDs and intentionally empty tiers again.
5. After both starts match, the server owner or a Discord Administrator
   can select **Review ownership**, confirm privately and apply. Only then
   can SkyFeed edit the formerly pinned tiers. Confirm the host trial through
   the station's deployment review. Keep the verified backup. After
   confirmation the host option `backupFile` may be unset in a later
   reviewed change.

Returning to a pinned generation can **reapply its IDs** and invalidate the
handoff. Compare the effective roles after any rollback. Before downgrading
to an older database schema, stop SkyFeed, preserve the newer data, and
restore the matching pre-upgrade backup with `skyfeed restore
/absolute/path/to/backup.db` under the service identity and configuration.
Restore only after deciding how to reconcile changes since that backup.
Start the matching generation, compare all three bindings, check admin
recovery and sync that release's command schema. See the
[release checklist](release-readiness.md).

## Local interface and data handling

The optional listener accepts only `POST /v1/control` on
`/run/skyfeed-admin/control.sock`. The socket is mode 0660 in a private
directory. Linux peer credentials must match the configured service UID.
The health listener and `/api/v1/status` never accept administration
operations. The station web service stays Unix-only. Release lookup uses
its own socket. The web process needs no database or token access.

Protocol 1 uses a strict field set, decimal-string IDs, bounded requests
(8 KiB), bounded responses (128 KiB), a six-second handler deadline and
at most twelve active connections. The bot selects the guild. The station
selects the socket. Neither can be chosen by a browser request.

| Operation | Result |
| --- | --- |
| `capabilities` | Protocol, readiness, limits, ownership and supported sections. `limits.editable` identifies support for changing existing schedules and watch criteria. No guild, member or station data. |
| `link`, `linkStatus`, `unlink` | Rate-limited one-time link, private Discord confirmation and revocation. The dashboard session proof stays in server memory. |
| `settings`, `choices`, `permissions` | Authorized, revisioned server settings and eligible paged choices. A schedule or server watch can be read back by exact item ID. |
| `preview`, `cancel` | One normalized review per link. A replacement invalidates the prior approval. |
| `apply`, `sendTest`, `result` | The bot-generated request ID identifies the approved review and deduplicates retries. Writes and receipts commit together. An uncertain send is never resumed automatically. |

Server changes advance a per-guild revision. Personal settings, report
delivery timestamps and feeder heartbeats do not invalidate a draft. The
bot records actor, scope, time, operation, request ID, field names and
outcome. SQLite receipts older than 90 days are pruned on subsequent
writes. The bot retains the approved role transition for recovery. Keep
service journals and backups private. Codes, session proofs and private
message contents have no place in URLs, logs or station notifications.

## Try the editor in Chromium

On a non-root Linux desktop with Go, Python 3, Chromium and a compatible
ADSB-NIX checkout with its dashboard dependencies installed, run
`make preview-admin` from SkyFeed. The default station checkout is
`../ADSB-NIX`. To use a different checkout, run
`make preview-admin STATION_ROOT=/path/to/ADSB-NIX`.

The preview builds the dashboard, opens a fresh Chromium window and links
a synthetic account to **Flight Club · Test Server**. Only this browser
session connects to the test process through the local test harness. The
demo web server listens on `127.0.0.1:4196`. The bot uses a private temporary
socket and database. No station login, token, real Discord interaction or
deployment is involved.

Try editing **Interesting aircraft** under **Channels**. Choose
**#aircraft**, review the fallback, apply the change, then review the
previous values. Resize the window to see the phone layout. The test
adapter confirms private approvals automatically. It cannot deliver a
message, so an explicit test demonstrates uncertain delivery. Close the
dialog to discard the temporary settings. The preview ends after ten
minutes. This rehearsal does not replace the dedicated server pilot.

## Test locally

Run `make check` and `nix build .#checks.x86_64-linux.nixos-administration`
from the complete tracked SkyFeed source. The latter uses a test-only
Discord adapter with synthetic credentials. It exercises startup pins,
the handoff, two restarts, a return to the pinned generation, a database
restore and socket isolation.

For a cross-project check, use a clean, tracked checkout of
SkyFeed and point `STATION_ROOT` at a compatible ADSB-NIX source tree.
The test uses the station's public test fixture and builds the real web
server. It never runs the deployment worker against the host. To include
the downgrade rehearsal, supply a clean archive of the previous release.
The commands below use the local `v0.1.3` tag. Omit the archive steps and
the `legacySource` line for a check without that release.

```sh
export SKY_ROOT="$PWD"
export STATION_ROOT="$(realpath ../ADSB-NIX)"
export LEGACY_ROOT="$(mktemp -d)"
git archive v0.1.3 go.mod go.sum cmd internal nix .env.example |
  tar -x -C "$LEGACY_ROOT"
nix build --impure --no-link --expr '
  let
    self = builtins.getFlake ("git+file://" + builtins.getEnv "SKY_ROOT");
    pkgs = import self.inputs.nixpkgs { system = "x86_64-linux"; };
  in import (self + "/nix/tests/administration.nix") {
    inherit self pkgs;
    station = /. + builtins.getEnv "STATION_ROOT";
    legacySource = /. + builtins.getEnv "LEGACY_ROOT";
  }
'
```

With `legacySource`, the VM restores the schema 15 backup while SkyFeed
is stopped and switches to a generation running the old CLI. The old
release's role bootstrap runs in an offline test harness. It verifies the
restored bindings, the reapplied pins and the absence of a management
socket. It then upgrades again. This does not authorize opening the
newer schema with an older bot. Remove the temporary archive after use.

Run `npm test` from the station's `web/station-dashboard` directory for
the API, keyboard, mobile and theme checks. To add the browser rehearsal
with a real SkyFeed socket, start in the SkyFeed source directory as a
non-root Linux user with Go, Python 3, Chromium and the dashboard's Node
dependencies installed.

```sh
export SKYFEED_TEST_SOURCE="$PWD"
cd ../ADSB-NIX/web/station-dashboard
npm test -- tests/skyfeed-socket.spec.ts
```

The test compiles the tagged adapter in a private temporary directory,
seeds a synthetic database, exercises the broker, checks readback and
undo, then closes the socket. It writes desktop and mobile screenshots
under `test-results`. Never use real credentials with this fixture. These
checks cannot establish production role assignments or Discord delivery.
