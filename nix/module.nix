{
  config,
  lib,
  pkgs,
  utils,
  ...
}:
let
  cfg = config.services.nix-exporter;
  exporter = pkgs.callPackage ./package.nix { };
  buildGroup =
    config.nix.settings.build-users-group or (if config.nix.nrBuildUsers > 0 then "nixbld" else "");
  cgroupsEnabled = lib.elem (config.nix.settings.use-cgroups or false) [
    true
    "true"
  ];
  args = [
    (lib.getExe exporter)
    "--listen-address"
    cfg.listenAddress
    "--port"
    (toString cfg.port)
    "--build-users-group=${buildGroup}"
    "--daemon-user=${config.nix.daemonUser or "root"}"
    "--nix=${lib.getBin config.nix.package}/bin/nix"
  ]
  ++ lib.optional cgroupsEnabled "--require-cgroups"
  ++ lib.optional (buildGroup == "" && (cgroupsEnabled || cfg.cgroupRoots != [ ])) "--cgroup-only"
  ++ map (root: "--cgroup-root=${root}") cfg.cgroupRoots;
in
{
  options.services.nix-exporter = {
    enable = lib.mkEnableOption "Nix and Lix active build monitoring";

    listenAddress = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1";
      description = "Address on which to listen for Prometheus and JSON API requests.";
    };

    port = lib.mkOption {
      type = lib.types.ints.between 1 65535;
      default = 9110;
      description = "Port on which to listen for HTTP requests.";
    };

    cgroupRoots = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "/system.slice/custom-nix.service" ];
      description = "Additional trusted cgroup v2 paths, relative to the hierarchy root, whose direct children contain Nix build cgroups.";
    };
  };

  config = lib.mkIf cfg.enable {
    users.groups.nix-exporter = { };
    users.users.nix-exporter = {
      isSystemUser = true;
      group = "nix-exporter";
    };

    systemd.services.nix-exporter = {
      description = "Nix and Lix build exporter";
      wantedBy = [ "multi-user.target" ];
      serviceConfig = {
        ExecStart = utils.escapeSystemdExecArgs args;
        Restart = "on-failure";
        User = "nix-exporter";
        Group = "nix-exporter";
        NoNewPrivileges = true;
        CapabilityBoundingSet = "";
        ProtectSystem = "strict";
        ProtectHome = true;
        ProtectControlGroups = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        PrivateDevices = true;
        PrivateTmp = true;
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
        ];
      };
    };
  };
}
