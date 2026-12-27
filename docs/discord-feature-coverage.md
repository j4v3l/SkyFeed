# Discord feature coverage

| disgo / Discord capability | SkyFeed use | Test state |
|---|---|---|
| Gateway lifecycle | Minimal-intent outbound connection, reconnect/resume hooks, bounded shutdown | SDK compile/lifecycle tests; live credential gate open |
| REST | Command CRUD, dashboard create/edit, alerts, reports, destination tests, member timeouts/kicks/bans, ban removal, and warning DMs | Adapter, hierarchy, and scheduler tests; live credential gate open |
| Slash commands/subcommands | Twenty-three default slash commands, including `/radar`, `/dashboard`, `/top live`, `/top traffic`, `/preferences units`, aircraft/airport/airline exploration, alerts, reports, moderation, and administration | Schema, gateway payload and router tests |
| Station administration | Optional private `/settings dashboard` link, unlink and approval. Server settings use the same role checks, validation and persistence as Discord commands. | Access, receipt, rollback, socket and NixOS VM tests |
| Local assistant | Optional `/ask`, private `/diagnose` and direct guild mentions | Command registration, authorization, replay and delivery tests |
| Airport search | Private city and code search from Help, the airport switcher and missing-location prompts. The query stays in the bot after the Discord form submission | Modal ownership and airport selection tests |
| Autocomplete | Live aircraft, routes, city names, ICAO and IATA codes, airlines and saved rules, bounded to 25 choices | Router tests |
| Deferred/ephemeral responses | Personal dashboard, radar, help, board shortcuts, flight selections, preferences, settings and moderation flows defer privately | Deferral-policy and router latency tests |
| Embeds | Branded status, layered aircraft, weather, local track summaries, nearby, alerts, reports, moderation cases, and tests with composite provider attribution | Aggregate/per-field limit and provenance tests |
| Buttons | Bound public board shortcuts, private map zoom, pagination, details, refresh, close and moderation confirmation | Session ownership, authorization, and expiry tests |
| String select | Flight picker, sorting, flight phases, help topics, unit preferences, route and airport menus | Component tests |
| Modals | Save personal aircraft watch | Modal validation/persistence tests |
| Allowed mentions | Explicit empty policy on every rendered message | Presentation tests |
| Attachments | Private PNG airport radar and recent track plots with replacement on refresh and removal on close | PNG, cache, capacity, and session tests; CSV/export remains disabled |
| Voice | No ADS-B product use | Intentionally out of scope |

The client uses native embeds and classic components so a single response can
combine an embed, buttons, a select menu and an image attachment. See the
[Discord component reference](https://docs.discord.com/developers/components/reference),
[embed limits](https://docs.discord.com/developers/resources/message#embed-limits)
and [interaction responses](https://docs.discord.com/developers/interactions/receiving-and-responding).
The offline `make preview` target renders the actual message structures
against synthetic fixtures and validates row, option and embed limits.
Use an isolated development guild for final client acceptance.
