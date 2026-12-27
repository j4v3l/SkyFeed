---
layout: default
title: SkyFeed Privacy Policy
permalink: /legal/privacy/
---

# SkyFeed Privacy Policy

Effective date: August 27, 2026

SkyFeed is an independently operated Discord bot that presents aircraft data
from an operator-controlled ADS-B receiver and optional invited community
feeders. This policy explains what SkyFeed processes, why it is processed, how
long it is retained, and the choices available to Discord users and server
operators.

## Information SkyFeed processes

Depending on enabled features, SkyFeed may process:

- Discord server, channel, role, message, and user IDs needed for configuration,
  permissions, interaction sessions, delivery, and moderation cases;
- user preferences and personal or server aircraft watch rules;
- moderation case details, including moderator and target user IDs, optional
  target channel/message IDs, action, reason, timing, result, and warning-DM
  delivery status; deleted message content is not retained;
- operational events and low-cardinality service logs needed for security,
  reliability, and troubleshooting;
- live ADS-B aircraft observations supplied by the configured receiver
- local readsb receiver metadata, including a position when available. In
  automatic mode SkyFeed compares this position with a bundled airport list.
  The airport code and city can reveal the general area in Discord. SkyFeed
  does not send the receiver position to an airport search service
- airport search text submitted through Discord. SkyFeed matches this text
  in memory and sends only selected airport codes for weather lookups
- transient aircraft and callsign lookup values sent to ADSBDB when enrichment
  is explicitly enabled;
- callsigns and already-public aircraft positions sent to adsb.lol for route
  enrichment when that provider is enabled;
- the configured public airport center and radius sent to airplanes.live only
  while external fallback is active; and
- airport codes sent to AviationWeather.gov for current METAR/TAF information;
- normalized, coordinate-stripped snapshots, feeder identifiers, signed
  sequence metadata, and approved public airport/area labels received from
  administrator-invited SkyFeed agents.

On `dev`, an operator can enable a local station dashboard. A linked
administrator can inspect authorized server settings and permitted Discord
roles and channels. SkyFeed uses the station label, Discord account,
membership and current permissions to check access. The dashboard cannot
retrieve personal watch rules, quiet hours or private dashboards through
this interface.

With the optional local assistant enabled, SkyFeed passes a question from
`/ask`, `/diagnose` or a direct mention to the configured station service.
Flight answers can be public. Station diagnostics are private. SkyFeed does
not save an assistant conversation history.

SkyFeed does not request Discord's Message Content intent. It does not sell
personal information or use information for advertising. ADSBDB route
enrichment is disabled by default and is never durably stored. When adsb.lol is
enabled, SkyFeed may retain a derived, source-labeled route catalog and hourly
route-sighting counts for traffic rankings; it does not store raw provider
responses or raw flight tracks in SQLite.

## How information is used

Information is used only to operate requested bot features, enforce configured
access controls, deliver alerts and reports, maintain moderation audit records,
protect the service, diagnose failures, and comply with applicable obligations.

## Storage and retention

The local deployment stores configuration, user preferences, role and
channel bindings, watch rules, alert state, report rollups, message bindings,
moderation cases, and (when adsb.lol is enabled) derived route catalog/sighting
analytics in the server operator's SQLite database. Raw one-second aircraft
snapshots and 15-minute track points are not stored.

On `dev`, saving a personal dashboard stores your server and user IDs, selected
feeder, sort order, page size and optional distance, altitude and squawk filters.
It does not save the aircraft you viewed. Quiet hours store the daily start and
end times and your chosen time zone. These preferences remain until replaced
or removed. Use `/dashboard reset` or `/preferences quiet-hours clear:true`
to remove the corresponding preference. Existing backups follow the server
operator's retention schedule.

Dashboard link codes, session proofs and pending reviews are temporary and
kept in memory. For authorized changes and explicit tests, SkyFeed stores
retry receipts with the server and actor IDs, request ID, time, scope,
changed field names, affected record ID where applicable, revision and
outcome. A later write removes receipts older than 90 days. Role handoffs
also store the reviewed role IDs, approving account and a fingerprint of
the backup. Operators manage their own backup copies and access logs.

Moderation cases are retained for 365 days so authorized server staff can
review actions and resolve disputes. They are then removed in bounded purge
batches. Disposable interaction sessions expire automatically. Operational
logs and backups should be retained only as long as the server operator needs
them. Transient ADSBDB route data is never durably stored. Derived adsb.lol
route analytics remain until the operator purges them or deletes the database.

## Sharing and service providers

SkyFeed sends interaction responses and configured messages to Discord. When
optional providers are enabled, SkyFeed sends only the bounded lookup values
described above to ADSBDB, adsb.lol, airplanes.live, or AviationWeather.gov.
The Plane Alert reference list is downloaded for local ICAO matching; SkyFeed
does not upload observations to it. A hosting, VPN, registry, or
secret-management provider may process limited operational data when chosen by
the server operator. SkyFeed does not otherwise disclose data except when
required by law, to protect users or the service, or with the operator's
direction.

Discord and each enabled data provider operate under their own terms and
privacy practices.

## Security

SkyFeed is designed for least-privilege Discord access, a non-root read-only
container, secret-file token handling, private receiver networking, bounded
queues, and redacted low-cardinality telemetry. No security measure can
guarantee absolute protection. Server operators are responsible for securing
their host, database, backups, Discord roles, and bot token.

## Access, correction, and deletion

Users may ask the server operator to review or delete preferences and watch
rules associated with their Discord user ID. Requests involving moderation
records may be denied or delayed during the 365-day audit-retention period when
the record is needed for safety, abuse prevention, dispute resolution, or legal
compliance.

For privacy or deletion requests, email `jj4v3l@gmail.com`. Include the Discord
server and user IDs needed to locate the record, but never send a Discord token,
password, private receiver URL, or other secret.

## Children and international use

SkyFeed is not directed to children below the minimum age required by Discord
or applicable law. Server operators are responsible for using SkyFeed only
where permitted and for providing any notices or obtaining any consent their
deployment requires.

## Changes

This policy may be updated as SkyFeed's features or legal obligations change.
The effective date above will be revised for material updates.

## Contact

SkyFeed privacy and support: `jj4v3l@gmail.com`
