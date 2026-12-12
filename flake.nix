{
  description = "Host-level Nix and Lix build exporter";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { nixpkgs, ... }:
    let
      eachSystem = nixpkgs.lib.genAttrs [
        "x86_64-linux"
        "aarch64-linux"
      ];
    in
    {
      packages = eachSystem (system: {
        default = nixpkgs.legacyPackages.${system}.callPackage ./nix/package.nix { };
      });

      nixosModules.default = import ./nix/module.nix;

      checks = eachSystem (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          os = nixpkgs.lib.nixosSystem {
            inherit system;
            modules = [
              ./nix/module.nix
              {
                system.stateVersion = "26.05";
                services.nix-exporter.enable = true;
              }
            ];
          };
        in
        {
          package = pkgs.callPackage ./nix/package.nix { };
          module =
            assert os.config.systemd.services.nix-exporter.serviceConfig.User == "nix-exporter";
            assert os.config.services.nix-exporter.port == 9110;
            assert pkgs.lib.hasInfix "--build-users-group=nixbld"
              os.config.systemd.services.nix-exporter.serviceConfig.ExecStart;
            os.config.systemd.units."nix-exporter.service".unit;
        }
      );

      devShells = eachSystem (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = pkgs.mkShell {
            packages = with pkgs; [
              go
              nixfmt
            ];
          };
        }
      );
    };
}
