# Compatibility shim for users without flakes enabled.
# Reads flake.nix via flake-compat and exposes its default devShell.
# Flake users should run `nix develop` instead.
(import (
  let
    lock = builtins.fromJSON (builtins.readFile ./flake.lock);
    nodes = lock.nodes;
    flake-compat = nodes.flake-compat.locked;
  in
  fetchTarball {
    url = "https://github.com/edolstra/flake-compat/archive/${flake-compat.rev}.tar.gz";
    sha256 = flake-compat.narHash;
  }
) {
  src = ./.;
}).shellNix
