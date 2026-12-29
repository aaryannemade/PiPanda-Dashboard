{ pkgs, config, ... }:

{
  packages = with pkgs; [
    # backend. languages.go is not used: it puts GOPATH inside the repo, and
    # gofmt then walks the module cache.
    go
    gopls
    gotools
    golangci-lint
    air
    sqlite

    # the Zig backend, kept until the Go port reaches parity
    zig_0_16
    zls_0_16

    # frontend and task runner
    bun
    just

    # protocol poking: talk to the printer / cloud by hand
    mosquitto
    curl
    jq
    openssl

    # deployment scripts, camera and timelapse
    shellcheck
    yq-go
    ffmpeg-headless
    rsync
    openssh

    nixfmt
    python3
  ];

  env = {
    # static binaries for the Pi; PocketBase's SQLite driver is pure Go
    CGO_ENABLED = "0";
    ZIG_GLOBAL_CACHE_DIR = "${config.devenv.root}/.zig-cache/global";
    # secrets and tokens live here, gitignored
    PIPANDA_STATE_DIR = "${config.devenv.root}/.state";
  };

  enterShell = ''
    mkdir -p "$PIPANDA_STATE_DIR"
  '';

  enterTest = ''
    just install
    just check
  '';
}
