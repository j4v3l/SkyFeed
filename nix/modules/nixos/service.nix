{ config, lib, pkgs, ... }:

let
  cfg = config.services.skyfeed;
  package = cfg.package;
  admin = cfg.administration;
  assistant = cfg.assistant;
  ownership = cfg.roleOwnership;
  controlDir = "/run/skyfeed-admin";
  # Load this non-secret policy last so an old environmentFile cannot
  # silently enable administration or widen the reviewed write allowlist.
  policy = pkgs.writeText "skyfeed-ownership.env" ''
    ${lib.optionalString cfg.autoAirport "SKYFEED_PUBLIC_CENTER_AIRPORT_CODE=AUTO"}
    ${lib.optionalString assistant.enable "SKYFEED_ASSISTANT_URL=http://127.0.0.1:${toString assistant.port}"}
    SKYFEED_ADMIN_SOCKET=${lib.optionalString admin.enable "${controlDir}/control.sock"}
    SKYFEED_ADMIN_PEER=${admin.peerUser}
    SKYFEED_ADMIN_STATION="${admin.stationName}"
    SKYFEED_ADMIN_WRITES=${lib.boolToString (admin.enable && admin.writeSections != [ ])}
    SKYFEED_ADMIN_SECTIONS=${lib.concatStringsSep "," admin.writeSections}
    SKYFEED_ROLE_MODE=${ownership.mode}
    SKYFEED_ROLE_BACKUP=${if ownership.backupFile == null then "" else ownership.backupFile}
  '';
  databasePath = "${cfg.dataDir}/skyfeed.db";
  privateFile = path:
    path != null && builtins.match "/[a-zA-Z0-9_./-]+" path != null
    && !lib.hasPrefix "/nix/store/" path
    && lib.all (part: !builtins.elem part [ "" "." ".." ]) (builtins.tail (lib.splitString "/" path))
    && path != databasePath && path != cfg.tokenFile;
in
{
  config = lib.mkIf cfg.enable {
    systemd.services.skyfeed = {
      description = "SkyFeed ADS-B Discord bot";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];

      environment = {
        SKYFEED_DISCORD_TOKEN_FILE = "%d/discord-token";
        SKYFEED_ASSISTANT_TOKEN_FILE = lib.mkIf assistant.enable "%d/assistant-token";
        SKYFEED_DATABASE_PATH = databasePath;
        SKYFEED_HEALTH_ADDR = "${cfg.healthAddress}:${toString cfg.healthPort}";
        SKYFEED_AGENT_ENABLED = if cfg.agentIngress.enable then "true" else "false";
        SKYFEED_AGENT_ADDR = "${cfg.agentIngress.address}:${toString cfg.agentIngress.port}";
      };

      serviceConfig = {
        Type = "simple";
        User = cfg.user;
        Group = cfg.group;
        WorkingDirectory = cfg.dataDir;
        ReadWritePaths = [ cfg.dataDir ] ++ lib.optional admin.enable controlDir;
        SupplementaryGroups = lib.optional admin.enable "skyfeed-control";
        UMask = "0077";
        UnsetEnvironment = lib.optionals (ownership.mode == "skyfeed") [
          "SKYFEED_DISCORD_ADMIN_ROLE_ID"
          "SKYFEED_DISCORD_OPERATOR_ROLE_ID"
          "SKYFEED_DISCORD_MODERATOR_ROLE_ID"
        ] ++ lib.optionals cfg.autoAirport [
          "SKYFEED_PUBLIC_CENTER_LATITUDE"
          "SKYFEED_PUBLIC_CENTER_LONGITUDE"
        ];
        LoadCredential = [ "discord-token:${cfg.tokenFile}" ]
          ++ lib.optional assistant.enable "assistant-token:${toString assistant.tokenFile}";
        ExecStart = lib.getExe package + " run";
        Restart = "on-failure";
        RestartSec = 5;
        NoNewPrivileges = true;
        CapabilityBoundingSet = "";
        AmbientCapabilities = "";
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectKernelLogs = true;
        ProtectControlGroups = true;
        RestrictSUIDSGID = true;
        ProtectProc = "invisible";
        ProcSubset = "pid";
        RestrictAddressFamilies = [ "AF_INET" "AF_INET6" "AF_UNIX" ];
        RestrictRealtime = true;
        LockPersonality = true;
        MemoryDenyWriteExecute = true;
        SystemCallArchitectures = "native";
        SystemCallFilter = [ "@system-service" "~@privileged" "~@resources" ];
        SystemCallErrorNumber = "EPERM";
        EnvironmentFile = lib.optional (cfg.environmentFile != null) "-${cfg.environmentFile}" ++ [ policy ];
      } // lib.optionalAttrs (cfg.dataDir == "/var/lib/skyfeed") { StateDirectory = "skyfeed"; };

      preStart =
        lib.optionalString cfg.migrateOnStart "${lib.getExe package} migrate\n"
        + lib.optionalString cfg.configCheckOnStart "${lib.getExe package} config check\n";
    };

    users.users.${cfg.user} = {
      isSystemUser = true;
      group = cfg.group;
      home = cfg.dataDir;
      createHome = false;
    };

    users.groups.${cfg.group} = { };
    users.groups.skyfeed-control = lib.mkIf admin.enable { };

    systemd.tmpfiles.rules = [
      "d ${cfg.dataDir} 0750 ${cfg.user} ${cfg.group} -"
      "d /etc/skyfeed 0750 root root -"
    ] ++ lib.optional admin.enable "d ${controlDir} 2750 ${cfg.user} skyfeed-control -";

    networking.firewall.allowedTCPPorts =
      lib.optional cfg.openFirewall cfg.healthPort
      ++ lib.optional (cfg.agentIngress.enable && cfg.agentIngress.openFirewall) cfg.agentIngress.port;

    assertions = [
      {
        assertion = !assistant.enable || (
          privateFile assistant.tokenFile && assistant.tokenFile != ownership.backupFile
        );
        message = "Use a separate, private host credential for the SkyFeed assistant.";
      }
      {
        assertion = !admin.enable || (admin.peerUser != cfg.user && admin.peerUser != "root" && cfg.group != "skyfeed-control");
        message = "SkyFeed administration needs a separate unprivileged peer and a dedicated socket group.";
      }
      {
        assertion = ownership.backupFile == null || privateFile ownership.backupFile;
        message = "Use a private, standalone SkyFeed backup on the host.";
      }
      {
        assertion = !cfg.agentIngress.enable || cfg.agentIngress.publicURL != null;
        message = "services.skyfeed.agentIngress.publicURL is required when agent ingress is enabled";
      }
    ];

    systemd.services.skyfeed.environment.SKYFEED_AGENT_PUBLIC_URL =
      lib.mkIf cfg.agentIngress.enable cfg.agentIngress.publicURL;
  };
}
