{
  description = "sipmaid dev shell — pinned Go toolchain";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
    flake-compat = {
      url = "github:edolstra/flake-compat";
      flake = false;
    };
  };

  outputs = { self, nixpkgs, flake-utils, ... }:
    flake-utils.lib.eachDefaultSystem (system:
      let
        pkgs = import nixpkgs { inherit system; };
      in {
        devShells.default = pkgs.mkShell {
          name = "sipmaid-dev";

          packages = [
            # Matches go-version in .github/workflows/ci.yml.
            pkgs.go_1_27
            # Both build with Go 1.27 in nixpkgs; a linter older than the
            # code it loads fails to type-check it.
            pkgs.golangci-lint
            pkgs.govulncheck
            pkgs.just # e2e/justfile
            pkgs.goreleaser # .goreleaser.yaml: goreleaser release --snapshot --clean
          ];

          shellHook = ''
            echo "sipmaid dev shell"
            echo "  go             $(go version | awk '{print $3}')"
            echo "  golangci-lint  $(golangci-lint version --short 2>/dev/null)"
          '';
        };
      });
}
