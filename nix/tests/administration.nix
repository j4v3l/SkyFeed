# Pass a local ADSB-NIX checkout for the optional, full station test. The
# ordinary flake check is self-contained and never imports a station profile.
{ self, pkgs, station ? null, legacySource ? null }:
let
  package = self.packages.x86_64-linux.skyfeed;
  fixture = package.overrideAttrs (_: {
    pname = "skyfeed-control-test";
    buildPhase = ''
      runHook preBuild
      go test -c -tags skyfeedfixture,timetzdata -o control-test ./internal/app
      runHook postBuild
    '';
    doCheck = false;
    installPhase = "install -Dm755 control-test $out/bin/control-test";
    postInstall = "";
  });
  legacy = pkgs.callPackage (legacySource + "/nix/packages.nix") {
    self = legacySource;
    buildGoModule = pkgs.buildGo127Module;
  };
  # The old CLI performs the real migration and config check. Its role
  # bootstrap runs in a small offline harness built in the same source tree.
  legacyProbe = legacy.overrideAttrs (_: {
    pname = "skyfeed-legacy-test";
    buildPhase = ''
      runHook preBuild
      cp ${./legacy_bootstrap_test.go} internal/app/legacy_bootstrap_test.go
      go test -c -tags skyfeedlegacy,timetzdata -o legacy-test ./internal/app
      runHook postBuild
    '';
    doCheck = false;
    installPhase = "install -Dm755 legacy-test $out/bin/legacy-test";
    postInstall = "";
  });
  driver = "${pkgs.python3}/bin/python3 ${./control.py}";
  dashboard = "${pkgs.python3}/bin/python3 ${./dashboard.py}";
  state = "/var/lib/skyfeed";
  backup = "${state}/before.db";
  botEnv = pkgs.writeText "fixture.env" ''
    SKYFEED_DISCORD_APPLICATION_ID=9
    SKYFEED_DISCORD_GUILD_ID=42
    SKYFEED_ADSB_BASE_URL=http://receiver.invalid/data/
    SKYFEED_DISCORD_ADMIN_ROLE_ID=88
    SKYFEED_DISCORD_OPERATOR_ROLE_ID=99
    SKYFEED_DISCORD_MODERATOR_ROLE_ID=55
  '';
in
pkgs.testers.nixosTest {
  name = if station == null then "skyfeed-administration" else "skyfeed-station";
  nodes.machine = { lib, ... }: {
    imports = [ self.nixosModules.default ] ++ lib.optionals (station != null) [
      (station + "/modules/nixos/services/dashboard.nix")
      {
        services.adsb.dashboard = {
          enable = true;
          skyfeedManagement.enable = true;
          source = station + "/tests/fixtures/station";
        };
        users.groups.caddy = {};
        users.users.caddy = { isSystemUser = true; group = "caddy"; };
        # The web server, account store, cookies, API and bot are all real.
        # Feed synthetic applied state into the usual Unix-only worker.
        systemd.services."adsb-dashboard-worker@".serviceConfig.ExecStart =
          lib.mkForce "${dashboard} state";
      }
    ];
    virtualisation.memorySize = if station == null then 1280 else 2304;
    services.skyfeed = {
      enable = true;
      inherit package;
      environmentFile = toString botEnv;
      tokenFile = "/etc/skyfeed/fixture-token";
      administration = {
        enable = true;
        stationName = "Test station";
        writeSections = [ "roles" "defaults" "channels" "reports" "watches" "alerts" ];
      };
      roleOwnership.backupFile = backup;
    };
    users.groups.adsb-dashboard = {};
    users.users.adsb-dashboard = {
      isSystemUser = true;
      group = "adsb-dashboard";
    };
    # Use a real switch to an unpinned candidate, then return to this generation.
    specialisation.trial.configuration.services.skyfeed.roleOwnership.mode = lib.mkForce "skyfeed";
    specialisation.legacy = lib.mkIf (legacySource != null) {
      configuration = {
        services.skyfeed = {
          package = lib.mkForce legacy;
          administration.enable = lib.mkForce false;
          roleOwnership.backupFile = lib.mkForce null;
        };
        systemd.services.skyfeed = {
          environment.SKYFEED_TEST_LEGACY = "1";
          serviceConfig = {
            Type = lib.mkForce "oneshot";
            Restart = lib.mkForce "no";
            RemainAfterExit = true;
            RestrictAddressFamilies = lib.mkForce [ "AF_UNIX" ];
            ExecStart = lib.mkOverride 40 "${legacyProbe}/bin/legacy-test -test.run ^TestRestoredLegacyStartup$ -test.v";
          };
        };
      };
    };
    systemd.services.skyfeed = {
      environment.SKYFEED_TEST_FIXTURE = "1";
      serviceConfig.ExecStart = lib.mkForce "${fixture}/bin/control-test -test.run ^TestControlFixture$ -test.timeout 0";
      preStart = lib.mkBefore ''
        ${driver} seed ${self}/internal/storage/migrations ${state}/skyfeed.db ${backup}
      '';
    };
    systemd.tmpfiles.rules = [
      "f /etc/skyfeed/fixture-token 0400 root root - synthetic.test.token"
    ];
    # The dashboard executable gets the group only for the lifetime of its
    # service. A different UID with the same group is rejected by SO_PEERCRED.
    systemd.services."control-probe@" = {
      serviceConfig = {
        Type = "oneshot";
        User = "adsb-dashboard";
        SupplementaryGroups = [ "skyfeed-control" ];
        RestrictAddressFamilies = [ "AF_UNIX" ];
        ExecStart = "${driver} %i";
      };
    };
    systemd.services.wrong-peer = {
      serviceConfig = {
        Type = "oneshot";
        User = "nobody";
        SupplementaryGroups = [ "skyfeed-control" ];
        ExecStart = "${driver} probe";
      };
    };
    systemd.services.restore-fixture = {
      serviceConfig = {
        Type = "oneshot";
        User = "skyfeed";
        Group = "skyfeed";
        EnvironmentFile = toString botEnv;
        LoadCredential = [ "discord-token:/etc/skyfeed/fixture-token" ];
        ExecStart = "${package}/bin/skyfeed restore ${backup}";
      };
      environment = {
        SKYFEED_DATABASE_PATH = "${state}/skyfeed.db";
        SKYFEED_DISCORD_TOKEN_FILE = "%d/discord-token";
      };
    };
  };
  testScript = ''
    from datetime import timedelta

    def stage(name: str) -> None:
        machine.wait_for_unit("skyfeed.service")
        machine.wait_until_succeeds("test -S /run/skyfeed-admin/control.sock", timeout=timedelta(seconds=25))
        machine.succeed(f"systemctl start control-probe@{name}.service")

    machine.start()
    machine.wait_for_unit("multi-user.target")
    stage("pin")
    base = machine.succeed("readlink -f /run/current-system").strip()
    machine.succeed("test $(stat -c %a /run/skyfeed-admin/control.sock) = 660")
    machine.fail("systemctl start wrong-peer.service")
    for private in ["${state}/skyfeed.db", "${backup}", "/etc/skyfeed/fixture-token", "/run/credentials/skyfeed.service/discord-token"]:
        machine.fail(f"runuser -u adsb-dashboard -G skyfeed-control -- test -r {private}")
    machine.succeed(f"{base}/specialisation/trial/bin/switch-to-configuration test")
    stage("trial1")
    machine.succeed("systemctl restart skyfeed.service")
    stage("trial2")
    machine.succeed("systemctl restart skyfeed.service")
    stage("confirmed")
    machine.succeed(f"{base}/bin/switch-to-configuration test")
    stage("reverted")
    machine.succeed("systemctl stop skyfeed.service && systemctl start restore-fixture.service")
  '' + pkgs.lib.optionalString (legacySource != null) ''
    machine.succeed(f"{base}/specialisation/legacy/bin/switch-to-configuration test")
    machine.succeed("systemctl start skyfeed.service")
    machine.wait_for_unit("skyfeed.service")
    machine.succeed("test ! -e /run/skyfeed-admin/control.sock")
    machine.succeed("journalctl -u skyfeed.service | grep -q 'PASS: TestRestoredLegacyStartup'")
    machine.succeed(f"{base}/bin/switch-to-configuration test")
  '' + ''
    machine.succeed("systemctl start skyfeed.service")
    stage("restored")
  '' + pkgs.lib.optionalString (station != null) ''
    machine.wait_for_unit("adsb-dashboard.socket")
    machine.succeed("adsb-dashboard-pair >/dev/null")
    machine.succeed("${dashboard} check")
    machine.fail("journalctl -u skyfeed.service -u adsb-dashboard.service | grep -E 'synthetic.test.token|__Host-adsb|challenge|proof'")
  '';
}
