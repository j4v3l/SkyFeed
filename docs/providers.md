---
layout: default
title: Provider access and attribution
---

# Provider access and attribution

Review the configured sources before connecting a guild or publishing data.
The example setup uses readsb for aircraft. It also enables adsb.lol enrichment
and the plane-alert-db reference list. Local aircraft input alone does not
make the installation offline. Use `/privacy` to check the active notices.

## Source review on 22 December 2026

### readsb and invited feeders

Use receivers you control or have permission to use. Keep the readsb JSON
service private. An invitation establishes a sender identity. Agree separately
with the operator on what can be shown to the guild. Check the approved name,
public area and airport reference before accepting traffic.

### Automatic airport selection

SkyFeed v0.2.0 embeds a [public-domain OurAirports subset](https://ourairports.com/data/).
The [catalog notes](../internal/airports/README.md) describe the snapshot,
filter and regeneration command. Selection compares the local readsb position
with public airport coordinates in memory. No address or position lookup
service receives the receiver position. The selected airport becomes visible
to the guild and can identify the general area. The weather service receives
airport and station codes. Use a fixed airport for external aircraft fallback.

### Airplanes.live

The [provider's access plans](https://airplanes.live/api-plans/) describe
subscription keys and qualifying feeder access tied to the receiver IP.
The [API documentation](https://airplanes.live/api-docs/) describes the
`X-API-Key` header. SkyFeed's current client sends no API key. Confirm access
from the host running SkyFeed and review the [terms of use](https://airplanes.live/terms-of-use/)
before enabling this optional fallback. If a key is required, keep
`SKYFEED_AIRCRAFT_PROVIDER_ORDER=readsb`. Keep credentials out of URLs.

The client sends the public airport center and radius for a point query.
SkyFeed limits itself to one request per second and a radius of 1–250 NM.
These are client limits. The provider's current access plan determines what
the operator may use.

### adsb.lol

SkyFeed requests routes using callsigns and aircraft positions. It stores
a derived route catalog and hourly sightings for rankings. The provider's
[open-data guidance](https://www.adsb.lol/docs/open-data/use-cases) identifies
ODbL 1.0 for API and archive data. Keep attribution visible. Review the
[license](https://opendatacommons.org/licenses/odbl/1-0/) before publishing
derived databases or exporting rankings. Confirm applicable request limits
for your workload. Disable queries with `SKYFEED_ADSBLOL_ENABLED=false`.

### ADSBDB

The [project's data credits](https://github.com/mrjackwills/adsbdb#readme)
name PlaneBase for aircraft data and David Taylor and Jim Mason for routes.
The project specifies separate permission requirements for copying, publishing
or incorporating flight routes into another database. Keep
`SKYFEED_ADSBDB_ROUTE_ENABLED=false` until permission for the intended use
is confirmed. A transient cache and a provider credit do not establish that
permission. Both ADSBDB options default to off.

### AviationWeather.gov

Weather lookups use airport and station identifiers. The [Aviation Weather
Center API](https://aviationweather.gov/data/api/) requests a descriptive
user agent and specifies 100 requests per minute. SkyFeed's client uses a
custom user agent, a shared limiter within the client and a cache. Account
for any other services sharing the same outbound address.

### plane-alert-db

The [reference license](https://github.com/sdr-enthusiasts/plane-alert-db/blob/main/LICENSE)
identifies ODbL for the database and DbCL for individual contents. The default
list is downloaded and matched locally. Retain the source credit and check
rights for linked imagery or a custom reference separately. A match is a
community classification and cannot establish an aircraft's current mission.
Set `SKYFEED_PLANE_ALERT_ENABLED=false` to disable the reference.

## Deployment decision

Record which sources are permitted for this guild, who approved them and
which features depend on them. Check the current upstream terms again before
a release, a change in audience, or new redistribution. Keep access evidence
and credentials private. This review does not grant permissions from any
provider.
