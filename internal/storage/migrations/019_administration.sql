-- Revision belongs to a guild, not to a particular writer. Keep the triggers
-- next to the schema so a slash command, a restore or the local control service
-- cannot commit a setting without also invalidating stale drafts.
ALTER TABLE guild_settings ADD COLUMN config_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE guild_settings ADD COLUMN live_layout TEXT NOT NULL DEFAULT 'standard'
    CHECK (live_layout IN ('standard', 'compact'));

-- A reviewed handoff is intentionally separate from the effective bindings.
-- An empty ID in the review is an explicit choice to leave a tier unbound.
CREATE TABLE role_transitions (
    guild_id INTEGER PRIMARY KEY REFERENCES guild_settings(guild_id) ON DELETE CASCADE,
    phase TEXT NOT NULL CHECK (phase IN ('reviewed', 'trial', 'confirmed')),
    starts INTEGER NOT NULL CHECK (starts BETWEEN 0 AND 2),
    review TEXT NOT NULL
);

-- Only durable mutation receipts. Never store a challenge, proof or payload.
CREATE TABLE settings_receipts (
    guild_id INTEGER NOT NULL REFERENCES guild_settings(guild_id) ON DELETE CASCADE,
    request_id TEXT NOT NULL,
    actor_id INTEGER NOT NULL,
    scope TEXT NOT NULL,
    fields TEXT NOT NULL,
    result TEXT NOT NULL CHECK (result IN ('applied', 'uncertain', 'sent')),
    item_id INTEGER NOT NULL DEFAULT 0,
    prior_revision INTEGER NOT NULL,
    revision INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (guild_id, request_id)
);
CREATE INDEX settings_receipts_time ON settings_receipts(created_at);

CREATE TRIGGER revision_guild_settings_update
AFTER UPDATE ON guild_settings
WHEN (OLD.units IS NOT NEW.units
      OR OLD.timezone IS NOT NEW.timezone
      OR OLD.alerts_paused IS NOT NEW.alerts_paused
      OR OLD.muted_squawks IS NOT NEW.muted_squawks
      OR OLD.default_feeder_id IS NOT NEW.default_feeder_id
      OR OLD.live_layout IS NOT NEW.live_layout)
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_role_bindings_insert
AFTER INSERT ON role_bindings
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_role_bindings_delete
AFTER DELETE ON role_bindings
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = OLD.guild_id;
END;

CREATE TRIGGER revision_role_bindings_update
AFTER UPDATE ON role_bindings
WHEN (OLD.purpose IS NOT NEW.purpose
      OR OLD.role_id IS NOT NEW.role_id)
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_channel_bindings_insert
AFTER INSERT ON channel_bindings
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_channel_bindings_delete
AFTER DELETE ON channel_bindings
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = OLD.guild_id;
END;

CREATE TRIGGER revision_channel_bindings_update
AFTER UPDATE ON channel_bindings
WHEN (OLD.purpose IS NOT NEW.purpose
      OR OLD.channel_id IS NOT NEW.channel_id)
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_alert_configs_insert
AFTER INSERT ON alert_configs
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_alert_configs_delete
AFTER DELETE ON alert_configs
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = OLD.guild_id;
END;

CREATE TRIGGER revision_alert_configs_update
AFTER UPDATE ON alert_configs
WHEN (OLD.category IS NOT NEW.category
      OR OLD.enabled IS NOT NEW.enabled
      OR OLD.cooldown_seconds IS NOT NEW.cooldown_seconds
      OR OLD.destination_channel_id IS NOT NEW.destination_channel_id)
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_report_schedules_insert
AFTER INSERT ON report_schedules
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_report_schedules_delete
AFTER DELETE ON report_schedules
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = OLD.guild_id;
END;

CREATE TRIGGER revision_report_schedules_update
AFTER UPDATE ON report_schedules
WHEN (OLD.cadence IS NOT NEW.cadence
      OR OLD.enabled IS NOT NEW.enabled
      OR OLD.destination_channel_id IS NOT NEW.destination_channel_id)
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_watch_rules_insert
AFTER INSERT ON watch_rules
WHEN NEW.server_scope = 1
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_watch_rules_delete
AFTER DELETE ON watch_rules
WHEN OLD.server_scope = 1
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = OLD.guild_id;
END;

CREATE TRIGGER revision_watch_rules_update
AFTER UPDATE ON watch_rules
WHEN (OLD.server_scope = 1 OR NEW.server_scope = 1)
 AND (OLD.server_scope IS NOT NEW.server_scope
      OR OLD.feeder_scope IS NOT NEW.feeder_scope
      OR OLD.rule_type IS NOT NEW.rule_type
      OR OLD.rule_value IS NOT NEW.rule_value
      OR OLD.enabled IS NOT NEW.enabled
      OR OLD.cooldown_seconds IS NOT NEW.cooldown_seconds
      OR OLD.minimum_observations IS NOT NEW.minimum_observations
      OR OLD.enter_threshold IS NOT NEW.enter_threshold
      OR OLD.exit_threshold IS NOT NEW.exit_threshold
      OR OLD.best_effort_enrichment IS NOT NEW.best_effort_enrichment)
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_role_transitions_insert
AFTER INSERT ON role_transitions
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_role_transitions_delete
AFTER DELETE ON role_transitions
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = OLD.guild_id;
END;

CREATE TRIGGER revision_role_transitions_update
AFTER UPDATE ON role_transitions
WHEN (OLD.phase IS NOT NEW.phase
      OR OLD.starts IS NOT NEW.starts
      OR OLD.review IS NOT NEW.review)
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

-- Only changes to the selectable feeder directory affect drafts. Receiver
-- positions, sequence numbers and last-seen timestamps are live telemetry.
CREATE TRIGGER revision_feeders_insert
AFTER INSERT ON feeders
WHEN NEW.source_kind = 'agent'
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;

CREATE TRIGGER revision_feeders_delete
AFTER DELETE ON feeders
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = OLD.guild_id;
END;

CREATE TRIGGER revision_feeders_update
AFTER UPDATE OF display_name, enabled, public_key, source_kind ON feeders
WHEN (OLD.display_name IS NOT NEW.display_name
      OR OLD.enabled IS NOT NEW.enabled
      OR OLD.public_key IS NOT NEW.public_key
      OR OLD.source_kind IS NOT NEW.source_kind)
BEGIN
    UPDATE guild_settings SET config_revision = config_revision + 1 WHERE guild_id = NEW.guild_id;
END;
