{
  lib,
  buildGoModule,
}:
buildGoModule {
  pname = "nix-exporter";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ../go.mod
      ../cmd
      ../internal
      ../grafana
    ];
  };
  vendorHash = null;
  env.CGO_ENABLED = 0;
  subPackages = [ "cmd/nix-exporter" ];
  checkPhase = ''
    runHook preCheck
    go test ./...
    runHook postCheck
  '';
  postInstall = ''
    install -Dm644 grafana/dashboard.json "$out/share/nix-exporter/grafana/dashboard.json"
  '';

  meta = {
    description = "Prometheus exporter for active Nix and Lix builds";
    license = lib.licenses.mit;
    platforms = [
      "x86_64-linux"
      "aarch64-linux"
    ];
    mainProgram = "nix-exporter";
  };
}
