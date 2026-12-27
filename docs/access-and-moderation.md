---
layout: default
title: Access and moderation
---

# Access and moderation

SkyFeed combines project-owned access tiers with Discord's native permissions
and role hierarchy. It does not create roles and it never treats a command's
visibility in the client as authorization.

## Access tiers

Viewer access covers read-only aircraft, weather, feeder, and help views.
Members can save their own dashboard filters, units and personal watch
preferences. Personal dashboard controls are private to the invoking member
and do not change the shared dashboard.
Operator, Moderator, and Admin tiers are bound to existing Discord roles with
protected `/settings roles` commands. A server owner or member with Discord's
Administrator permission provides the initial bootstrap.

- Operators manage alerts, reports, and server watch rules with Manage Server.
- Moderators use moderation commands with the matching native Discord
  permission and a valid role hierarchy.
- Admins manage SkyFeed settings with Manage Server. Role-binding changes also
  require Manage Roles. Message deletion additionally requires View Channel,
  Read Message History and Manage Messages in the target channel. Voice
  channels require Connect. For [private threads](https://docs.discord.com/developers/topics/threads#permissions),
  the admin must be a thread member or have Manage Threads. SkyFeed also
  needs access to the target thread.

Grant View Channels, Send Messages, Embed Links and Read Message History
where the bot posts. Enable Manage Messages, Moderate Members, Kick Members
and Ban Members only for the moderation features you use. Allow Attach Files
for radar and recent track images. Without it, SkyFeed can still show text and
controls. Leave Administrator, Manage Roles, Message Content and privileged
member intents disabled.

## Managing server settings

A nonzero startup role ID is a pin. Both editors show it as managed by the
host. Use `/settings roles list` for effective and configured mappings.
Binding changes require a private confirmation from the original caller.
Unbound, deleted and host-managed roles are separate states.

[Station administration](administration.md) requires both a station Admin
login and a private Discord link. `/settings dashboard link`, `approve`
and `unlink` appear when the host enables the socket. The same permission
and role checks apply to both editors. Native Discord grants remain in
Discord. The shared live message supports `/settings layout`. Removing
a channel binding with `/settings clear-channel` leaves old posts intact.

The optional station assistant accepts public flight questions through
`/ask` and direct mentions in the configured server. `/diagnose` is
private and requires an operator-or-higher tier with Manage Server or
Discord administrative recovery. No assistant commands are registered
when the integration is disabled.

## Moderation records

SkyFeed supports warnings, timeouts, timeout removal, kicks, bans, unbans, case
lookup, and bounded case history. Destructive actions require a private,
invoker-bound confirmation that expires after 60 seconds.

`/moderation delete-message` accepts a Discord message link or an ID with an
optional channel. The **Delete with SkyFeed** message action opens the same
private reason and confirmation flow on desktop and mobile. SkyFeed rechecks
the guild, member role, target identity, and both users' channel permissions at
confirmation time.

A durable case records the moderator, target IDs, reason, time, outcome, and
warning DM status. Deleted message content is never persisted or logged.
Moderation-log delivery uses a bounded SQLite outbox so a Discord
delivery failure cannot undo a completed action. Cases are retained for 365
days and then removed in bounded batches.

## Privacy and accountability

Allowed mentions default to none. Administrative responses are ephemeral, and
the bot rechecks guild, user, role, permission, and hierarchy on every component
interaction. Server owners remain responsible for staff selection, action
reasons, appeals, and compliance with local rules and law.

Public policies:

- [Terms of Service](legal/terms.md)
- [Privacy Policy](legal/privacy.md)

Privacy, deletion, and support requests may be sent to `jj4v3l@gmail.com`.
