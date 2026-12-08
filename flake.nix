{
  description = "wip-server — dev shell for the standalone Wip Server";

  inputs = {
    # nixos-26.05 is the first stable channel with go_1_27 at the go.mod
    # toolchain version (go1.27.4).
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.05";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs = { self, nixpkgs, flake-utils }:
    flake-utils.lib.eachDefaultSystem (system:
      let
        pkgs = import nixpkgs { inherit system; };
      in {
        devShells.default = pkgs.mkShell {
          name = "wip-server";
          packages = with pkgs; [
            go_1_27
            git
            # Qualification scripts (scripts/qualify-*.sh, *.py).
            python3
            sqlite
            curl
            jq
            openssl
            openssh
            gnutar
            gzip
          ];

          # The shell's Go is the pinned toolchain: never let a go command
          # download another one behind the Nix pin.
          GOTOOLCHAIN = "local";
          # The shared module is private; resolve it through Git, not the proxy.
          GOPRIVATE = "github.com/procrastivity/wip-sync";

          shellHook = ''
            want=$(sed -n 's/^toolchain go//p' go.mod 2>/dev/null)
            have=$(go env GOVERSION | sed 's/^go//')
            if [ -n "$want" ] && [ "$want" != "$have" ]; then
              echo "wip-server: shell Go $have differs from go.mod toolchain $want; qualification claims need $want." >&2
            fi
          '';
        };
      });
}
