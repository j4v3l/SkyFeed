"""Integration driver for the optional cross-repository NixOS test. VM only."""

import http.client
import json
import pathlib
import socket
import sys
import time


def state():
    assert json.loads(sys.stdin.readline()) == {"op": "state"}
    now = int(time.time() * 1000)
    flag = pathlib.Path("/run/synthetic-station")
    mode = flag.read_text() if flag.exists() else "ready"
    status = {
        "state": "disconnected" if mode == "offline" else "ready",
        "gateway": "connected",
        "checkedAt": now - (31000 if mode == "stale" else 0),
        "heartbeatAt": now,
        "version": "fixture",
    }
    if mode == "legacy":
        del status["heartbeatAt"]
    print(
        json.dumps(
            {
                "settings": {"skyfeed": mode != "disabled"},
                "telemetry": {"unit": {"skyfeed": "active"}, "skyfeed": status},
            }
        )
    )


class Station(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(12)
        self.sock.connect("/run/adsb-dashboard.sock")


class Session:
    def __init__(self, name):
        self.name = name
        self.cookie = ""

    def api(self, op, *, status=200, origin="https://adsb.local", **kwargs):
        client = Station("adsb.local")
        headers = {
            "Content-Type": "application/json",
            "Origin": origin,
            "X-Dashboard": "1",
            "Cookie": self.cookie,
        }
        client.request(
            "POST", "/dashboard/api", json.dumps(dict(op=op, **kwargs)), headers
        )
        reply = client.getresponse()
        assert reply.status == status, (op, reply.status)
        if reply.getheader("set-cookie"):
            self.cookie = reply.getheader("set-cookie").split(";")[0]
        raw = reply.read()
        client.close()
        assert b'"proof"' not in raw and b"synthetic.test.token" not in raw
        if status == 200:
            assert "no-store" in reply.getheader("cache-control", "")
        return json.loads(raw)

    def login(self, code):
        self.api("login", name=self.name, password="synthetic-vm-login", code=code)
        assert self.cookie.startswith("__Host-adsb=")

    def control(self, op, *, status=200, **args):
        return self.api(
            "skyfeedControl",
            account=self.name,
            request=dict(op=op, **args),
            status=status,
        )


def check():
    admin = Session("admin")
    admin.control("link", status=401)
    admin.login(pathlib.Path("/var/lib/adsb-dashboard/pair").read_text().strip())
    for role in ("Viewer", "Operator"):
        member = Session(role.lower())
        member.login(admin.api("invite", role=role)["code"])
        for op in ("capabilities", "link", "settings", "preview", "apply", "sendTest"):
            member.control(op, status=403)
    admin.api(
        "skyfeedControl",
        account="admin",
        request={"op": "link"},
        origin="https://untrusted.invalid",
        status=403,
    )
    admin.api("skyfeedControl", account="operator", request={"op": "link"}, status=400)
    admin.control("settings", section="roles", proof="injected", status=400)
    admin.control("link", guildId="42", status=400)
    caps = admin.control("capabilities")
    assert caps["ready"] and "guildId" not in caps
    assert admin.control("settings", section="channels")["error"] == "expired"
    for condition in ("disabled", "stale", "offline", "legacy"):
        pathlib.Path("/run/synthetic-station").write_text(condition)
        assert admin.control("link")["error"] == "unavailable", condition
    pathlib.Path("/run/synthetic-station").write_text("ready")
    assert admin.control("link")["status"] == "pending"
    assert admin.control("linkStatus")["memberId"] == "7"

    def save(section, **change):
        rev = admin.control("settings", section=section)["revision"]
        draft = admin.control("preview", revision=rev, change=change)
        assert draft["status"] == "review", draft.get("error")
        if draft["review"].get("emergency"):
            assert (
                admin.control("apply", revision=rev, requestId=draft["requestId"])[
                    "error"
                ]
                == "approval"
            )
        args = {
            "revision": rev,
            "requestId": draft["requestId"],
            "emergency": draft["review"].get("emergency", False),
        }
        receipt = admin.control("apply", **args)
        assert receipt["status"] == "applied", receipt.get("error")
        assert admin.control("apply", **args) == receipt
        assert admin.control("result", requestId=draft["requestId"]) == receipt
        lookup = {"itemId": receipt["itemId"]} if "itemId" in receipt else {}
        read = admin.control("settings", section=section, **lookup)
        assert read["revision"] == receipt["revision"] > rev
        return read

    routes = save("channels", kind="channel", purpose="interesting", channelId="101")
    assert (
        next(x for x in routes["items"] if x["key"] == "interesting")["value"] == "101"
    )
    save("channels", kind="channel", purpose="emergencies", channelId="103")
    save(
        "alerts",
        kind="alert",
        category="emergency",
        enabled=True,
        channelId="102",
        cooldown=0,
    )
    report = save("reports", kind="schedule", channelId="104", cadence="daily")
    assert report["item"]["value"] == "104"
    edited = save(
        "reports",
        kind="editSchedule",
        id=report["itemId"],
        enabled=True,
        cadence="weekly",
        channelId="101",
    )
    assert edited["itemId"] == report["itemId"] and edited["item"]["label"] == "Weekly"
    assert edited["item"]["value"] == "101" and len(edited["items"]) == 1
    watch = save(
        "watches", kind="watch", rule="callsign-prefix", value="DEMO", feeder="all"
    )
    assert watch["item"]["display"] == "DEMO"
    assert watch["item"]["key"] == watch["itemId"]
    edited = save(
        "watches",
        kind="editWatch",
        id=watch["itemId"],
        enabled=False,
        rule="squawk",
        value="1200",
        feeder="all",
    )
    assert edited["itemId"] == watch["itemId"] and edited["item"]["display"] == "1200"
    assert not edited["item"]["enabled"] and len(edited["items"]) == 1
    assert admin.control("unlink")["status"] == "unlinked"
    assert admin.control("settings", section="reports")["error"] == "expired"
    admin.control("link")
    admin.api("logout")
    admin.control("linkStatus", status=401)


if __name__ == "__main__":
    if sys.argv[1] == "state":
        state()
    elif sys.argv[1] == "check":
        check()
    else:
        raise ValueError("unknown test stage")
