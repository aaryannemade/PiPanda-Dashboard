{ pkgs, config, ... }:

{
  packages = with pkgs; [
    # backend. languages.go is not used: it puts GOPATH inside the repo.
    go
    gopls
    gotools
    sqlite

    # frontend, its browser test, and the task runner
    bun
    chromium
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
