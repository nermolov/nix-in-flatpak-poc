{
  description = "sx demo shell environment";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = { self, nixpkgs }:
    let
      system = "x86_64-linux";
      pkgs = import nixpkgs { inherit system; config.allowUnfree = true; };
    in {
      packages.${system}.default = pkgs.buildEnv {
        name = "sx-demo-env";
        paths = with pkgs; [
          bash
          fish
          zsh
          coreutils
          findutils
          gnugrep
          gnused
          which
          git
          vim
          (vscode.override { commandLineArgs = "--no-sandbox"; })
        ];
      };
    };
}
