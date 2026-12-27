"""Offline service contract tests. Only synthetic data lives in this VM."""

import http.client
import json
import os
import pathlib
import socket
import sqlite3
import sys


def seed(directory, db, backup):
    if pathlib.Path(db).exists():
        return
    with sqlite3.connect(db) as conn:
        conn.execute(
            "CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)"
        )
        when = "2026-08-29T00:00:00Z"
        # The 15 migrations shipped with v0.1.3, before personal dashboards.
        scripts = sorted(pathlib.Path(directory).glob("*.sql"))[:15]
        assert len(scripts) == 15
        for version, script in enumerate(scripts, start=1):
            conn.executescript(script.read_text())
            conn.execute("INSERT INTO schema_migrations VALUES (?, ?)", (version, when))
        conn.execute(
            "INSERT INTO guild_settings(guild_id,created_at,updated_at) VALUES(42,?,?)",
            (when, when),
        )
        for tier, role in (("admin", 88), ("operator", 33)):
            conn.execute(
                "INSERT INTO role_bindings VALUES (42,?,?,?)", (tier, role, when)
            )
        conn.commit()
        with sqlite3.connect(backup) as destination:
            conn.backup(destination)
    os.chmod(backup, 0o600)


if sys.argv[1] == "seed":
    seed(*sys.argv[2:])
    sys.exit(0)


class Local(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(7)
        self.sock.connect(
            os.getenv("SKYFEED_ADMIN_SOCKET", "/run/skyfeed-admin/control.sock")
        )


def call(op, **kwargs):
    conn = Local("localhost")
    conn.request(
        "POST",
        "/v1/control",
        json.dumps(dict(op=op, **kwargs)),
        {"Content-Type": "application/json"},
    )
    response = conn.getresponse()
    assert response.status == 200, response.status
    result = json.load(response)
    assert result["version"] == 1 and result["ready"]
    return result


caps = call("capabilities")
assert "server" not in caps and "guildId" not in caps
if sys.argv[1] == "probe":
    sys.exit(0)
proof = call("link")["proof"]


def invoke(op, **kwargs):
    return call(op, proof=proof, **kwargs)


def read(section):
    value = invoke("settings", section=section)
    assert value["status"] == "ok", value.get("error")
    return {row["key"]: row for row in value["items"]}, value


def save(section, **change):
    rev = read(section)[1]["revision"]
    review = invoke("preview", revision=rev, change=change)
    assert review["status"] == "review", review.get("error")
    receipt = invoke("apply", requestId=review["requestId"], revision=rev)
    assert receipt["status"] == "applied", receipt.get("error")
    assert invoke("apply", requestId=review["requestId"], revision=rev) == receipt
    assert read(section)[1]["revision"] == receipt["revision"]


assert invoke("linkStatus")["memberId"] == "7"
state = sys.argv[1]
roles, info = read("roles")
units = read("defaults")[0]["units"]["value"]
if state in ("pin", "reverted", "restored"):
    assert roles["operator"]["configured"] == roles["operator"]["value"] == "99"
    assert roles["moderator"]["managed"] and roles["admin"]["locked"]
    denied = invoke(
        "preview",
        revision=info["revision"],
        change={"kind": "role", "tier": "operator", "roleId": "33"},
    )
    assert denied["error"] == "managed"
    assert units == ("metric" if state == "reverted" else "imperial")
    if state == "pin":
        assert info["canMigrate"] and "Spotters" in roles["operator"]["recorded"]
        save("defaults", kind="units", value="metric")
        save(
            "roles",
            kind="migration",
            admin="88",
            operator="33",
            moderator="",
            recordedAdmin="88",
            recordedOperator="33",
            recordedModerator="",
        )
        assert read("roles")[1]["migration"] == "reviewed"
elif state in ("trial1", "trial2"):
    assert info["migration"] == state, info.get("migration")
    assert units == "metric" and roles["operator"]["value"] == "33"
    assert roles["moderator"]["display"] == "Unbound" and roles["admin"]["locked"]
    if state == "trial1":
        assert not info.get("canConfirm")
    else:
        assert info["canConfirm"]
        save("roles", kind="confirmMigration")
        save("roles", kind="role", tier="operator", roleId="")
elif state == "confirmed":
    assert info["migration"] == "confirmed"
    assert not roles["operator"].get("locked") and not roles["operator"].get("value")
    assert roles["moderator"]["display"] == "Unbound" and units == "metric"
else:
    raise ValueError("unknown test stage")
assert invoke("unlink")["status"] == "unlinked"
