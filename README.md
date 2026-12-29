# PiPanda Dashboard

A self-hosted dashboard for Bambu Lab printers, made for a P1S and a Raspberry Pi
Zero 2 W.

The P1S is a good printer with a bad camera and a closed ecosystem. PiPanda adds
what is missing:

- a live view from a Raspberry Pi camera instead of the printer's own
- print, temperature, fan, speed and light control without Bambu Handy
- several printers and several users, each with their own sign-in
- Home Assistant lights, fans and temperatures next to the printer

It is one Go program with [PocketBase](https://pocketbase.io) inside, a SolidJS
app and [go2rtc](https://github.com/AlexxIT/go2rtc) for the camera.

## Install on a Raspberry Pi

You need a Pi with **64-bit** Raspberry Pi OS Lite, a network connection and, for
the live view, a Camera Module 3. On the Pi:

```sh
curl -fsSL --proto '=https' --proto-redir '=https' https://git.hellish.dev/adg/pipanda-dashboard/releases/download/latest/install.sh | bash
sudo pipanda setup
```

The first command downloads the latest release, checks its SHA-256 checksum and
installs it. The second creates your admin account. Then open
`http://<hostname>.local/`, sign in, and sign in to Bambu Lab under **Settings**
to add your printer.

Other users, passwords, and Home Assistant are managed in PocketBase, at
`http://<hostname>.local/_/` with the same sign-in. The [Raspberry Pi
guide](deploy/pi-os/README.md#users-and-home-assistant) shows how, and how to sign in
with Authentik or another OpenID Connect provider instead.

Update later with `pipanda update`. Version 0.2 replaced the whole backend, so
after an update from 0.1 you create an account and sign in to Bambu Lab and Home
Assistant again.

The [Raspberry Pi guide](deploy/pi-os/README.md) covers the camera, configuration,
diagnosis, releases and removal.

> **Security.** PiPanda speaks plain HTTP, so passwords cross your network
> unencrypted. Use it on a network you trust, or put a TLS reverse proxy in front
> of it. Do not expose it to the internet as it is.

## Cloud or local network

A printer connects through Bambu's cloud by default. In **Settings > Printers** you
can switch it to the local network and enter its address. That needs no internet
connection and reacts faster. It works without the printer's "LAN Only Mode", so
Bambu Handy keeps working.

Bambu Lab sign-ins last about three months. Settings shows when yours ends; sign
in again then.

## Commands

| Command | Purpose |
| --- | --- |
| `pipanda serve` | Run the dashboard |
| `pipanda setup` | Create an admin, or reset an admin's password |
| `pipanda watch [printer]` | Print live reports; `--raw` shows them as received |
| `pipanda update` | Install the latest release; `--check` only looks |
| `pipanda superuser` | Manage PocketBase superusers |

On the Pi, run `setup` and `watch` with `sudo`. They switch to the service's own
user.

| Environment variable | Default | Purpose |
| --- | --- | --- |
| `PIPANDA_HTTP_ADDR` | `127.0.0.1:8080`, on the Pi `:80` | Address to listen on |
| `PIPANDA_CAMERA_UPSTREAM` | `http://127.0.0.1:1984` | go2rtc's address, or `off` |
| `PIPANDA_STATE_DIR` | `~/.local/state/pipanda`, on the Pi `/var/lib/pipanda` | Database and secret key |

## Development

The tools come from [devenv](https://devenv.sh). Run `direnv allow` once, or prefix
commands with `devenv shell --`.

```sh
just install    # frontend dependencies
just dev        # backend with simulated printers on port 8080
just web        # frontend with hot reload on port 5173
just check      # formatting, tests and types
just ci         # everything, including the browser test and the Pi build
```

`just dev` simulates two printers, the Bambu cloud, Home Assistant and a camera,
and prints the sign-ins to use. Nothing reaches a real printer or account.

For real hardware, run `just run setup` and `just run serve`. State goes to
`.state/`, which git ignores.

### Layout

```text
main.go, watch.go      the pipanda command
cmd/simulator/         the app against simulated services
internal/app/          puts PocketBase and the services together
internal/server/       /api/v1, live updates, camera proxy, web app
internal/manager/      one worker per printer: reconnects, keys, thumbnails
internal/store/        accounts, printers and Home Assistant in PocketBase
internal/bambu/        cloud login, command signing, status, printer sessions
internal/fake/         simulated services for tests
migrations/            PocketBase collections and access rules
web/                   SolidJS app, embedded into the binary
deploy/pi-os/          installer, systemd units and camera scripts
```

[docs/frontend-api.md](docs/frontend-api.md) describes the API.

## Good to know

- **Bambu's protocol is undocumented.** Everything here is reverse engineered and
  can break when Bambu changes something.
- **Cloudflare guards the Bambu cloud** and only lets known clients through, so
  requests carry Orca Slicer's headers. If sign-in suddenly fails with "Cloudflare
  blocked the request", the version in `internal/bambu/cloud` probably needs an
  update.
- **Commands are signed.** Current firmware only accepts signed print,
  temperature, fan and speed commands. The backend fetches and renews the keys by
  itself; Developer Mode is not needed.
- **Authenticator-app sign-in to Bambu Lab is untested** against the real service.
- **Not built yet:** timelapse recording, print history, motion control and
  printing from MakerWorld.

## References

- [OpenBambuAPI](https://github.com/Doridian/OpenBambuAPI): endpoints and MQTT topics
- [ha-bambulab](https://github.com/greghesp/ha-bambulab): the Home Assistant
  integration, and the source of the login flow
- [Material Design Icons](https://pictogrammers.com/library/mdi/icon/panda/): the
  panda, Apache License 2.0
