{
  description = "Run your agents through a process you write as a Starlark workflow: the engine runs the steps, and no agent holds a credential";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = nixpkgs.lib.genAttrs systems;

      # The newest release tag without its "v". The release commit of each release sets it. scripts/check-flake-tag.sh checks it in two modes. A tag push needs the exact newest tag. A pull request accepts the newest tag or a version above it.
      tag = "0.1.0-alpha.19";
      version = "${tag}-${self.shortRev or self.dirtyShortRev or "dirty"}";

      mkBeehest =
        pkgs:
        pkgs.buildGoModule {
          pname = "beehest";
          inherit version;
          src = self;

          # The hash of the vendored modules.
          # They are the packages that the code imports, so a new or removed import changes the hash too, with no change of go.mod or go.sum.
          # Run "nix build" after a change of go.mod, go.sum or an import: Nix prints the new hash in its "got:" line.
          vendorHash = "sha256-A5WgB/8aTV9fXTpO1qWmTpWx1vbuwohorp+Gx8xleow=";

          subPackages = [ "cmd/beehest" ];
          ldflags = [
            "-s"
            "-w"
            "-X main.version=${version}"
          ];

          # The tests need git, a network and agent CLIs. The CI workflow of the repository runs them.
          doCheck = false;

          postInstall = ''
            install -Dm644 -t $out/share/doc/beehest LICENSE THIRD_PARTY_NOTICES
          '';

          doInstallCheck = true;
          installCheckPhase = ''
            runHook preInstallCheck
            $out/bin/beehest --version | grep -F "${version}"
            runHook postInstallCheck
          '';

          meta = {
            description = "Run your agents through a process you write as a Starlark workflow";
            homepage = "https://github.com/tobocop2/beehest";
            license = pkgs.lib.licenses.mit;
            mainProgram = "beehest";
            platforms = systems;
          };
        };
    in
    {
      packages = forAllSystems (
        system:
        let
          beehest = mkBeehest nixpkgs.legacyPackages.${system};
        in
        {
          inherit beehest;
          default = beehest;
        }
      );

      apps = forAllSystems (system: {
        default = {
          type = "app";
          program = "${self.packages.${system}.default}/bin/beehest";
          meta.description = "Run beehest";
        };
      });
    };
}
