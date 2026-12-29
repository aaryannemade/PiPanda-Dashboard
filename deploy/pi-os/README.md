# Raspberry Pi OS Lite deployment

PiPanda targets a Raspberry Pi Zero 2 W running **64-bit Raspberry Pi OS Lite**.
The installer contains a static ARM64 binary with the web app inside, go2rtc, the
camera scripts and the systemd units.

```text
browser -> pipanda :80 -> /camera/ -> go2rtc 127.0.0.1:1984 -> rpicam-vid
browser <- WebRTC video, port 8555 <- go2rtc
```

| Service | Purpose |
| --- | --- |
| `pipanda.service` | Dashboard, API, database and printer connections |
| `pipanda-camera.service` | go2rtc and the Camera Module 3 |

The Pi's H.264 hardware encodes the video. Nothing transcodes it.

## Install

```sh
curl -fsSL --proto '=https' --proto-redir '=https' https://git.hellish.dev/adg/pipanda-dashboard/releases/download/latest/install.sh | bash
sudo pipanda setup
```

The script downloads as your normal user, checks the installer's checksum, and
only then asks for sudo. The checksum protects the installer, not the script
itself; to read that first, download `install.sh`, look at it, and run
`bash install.sh`.

`pipanda setup` creates the admin account. It runs on the Pi so that nobody else on
your network can claim a new installation. Run it again with the same email to
reset a forgotten password.

To install one particular version, such as a pre-release:

```sh
VERSION=0.2.0
base="https://git.hellish.dev/adg/pipanda-dashboard/releases/download/v$VERSION"
curl -fLO "$base/pipanda-$VERSION-aarch64.run" && \
curl -fLO "$base/pipanda-$VERSION-aarch64.run.sha256" && \
sha256sum --check "pipanda-$VERSION-aarch64.run.sha256" && \
sudo bash "./pipanda-$VERSION-aarch64.run"
```

Installer options: `--no-start` installs without starting the services,
`--no-packages` skips apt, and `--root PATH` stages the files somewhere else.

## Update

```sh
pipanda update          # install the latest release
pipanda update --check  # only look
```

Updates keep `/etc/pipanda/pipanda.env`, `/etc/pipanda/camera.env` and the
database. They skip pre-releases.

### From 0.1

Version 0.2 replaced the backend and no longer needs nginx or Node.js. The
installer:

- removes PiPanda's nginx site, and stops nginx if that was its only site
- moves the old settings to `/etc/pipanda/pipanda.env.old`
- moves the old credentials to `/var/lib/pipanda-old.*`

Afterwards run `sudo pipanda setup`, then sign in to Bambu Lab and enter your Home
Assistant details again. When everything works, delete the old credentials, and
remove nginx and Node.js with apt if nothing else uses them.

## Configuration

`/etc/pipanda/pipanda.env` holds the two settings the service needs before the
dashboard is up. Printers and the Bambu Lab sign-in are in the dashboard's Settings.

```sh
PIPANDA_HTTP_ADDR=:80
PIPANDA_CAMERA_UPSTREAM=http://127.0.0.1:1984
```

Restart after a change with `sudo systemctl restart pipanda.service`.

PiPanda speaks plain HTTP. For anything beyond a trusted network, set
`PIPANDA_HTTP_ADDR=127.0.0.1:8080` and put a TLS reverse proxy in front.

### Users and Home Assistant

These are managed in PocketBase, at `http://<hostname>.local/_/`. Use the sign-in
that `pipanda setup` created.

| Collection | What to do there |
| --- | --- |
| `users` | Add people, choose `admin` or `member`, set passwords |
| `home_assistant` | Add one record with the address and a long-lived access token |
| `home_assistant_entities` | Add one record per light, temperature or fan |

Saving the `home_assistant` record tests the connection. PocketBase blurs the token
until you click it, and shows it encrypted once it is saved.

### Sign in with Authentik or another provider

People can sign in through any OpenID Connect provider. Whoever the provider lets
in gets an account at the first sign-in, so limit access there: in Authentik, bind
your groups to the application.

1. In the provider, allow the redirect URI `http://<hostname>.local/api/oauth2-redirect`,
   and one more for every other address you open PiPanda at.
2. In PocketBase, open the settings of the `users` collection, then **Options** and
   **OAuth2**, and add **OpenID Connect**. For Authentik the URLs are
   `https://<authentik>/application/o/authorize/`, `.../application/o/token/` and
   `.../application/o/userinfo/`.

- **Admins** are the members of the provider's group `pipanda-admins`; everyone else
  is a member. The role is updated at every sign-in, from the `groups` claim that
  Authentik sends with the `profile` scope. A provider without that claim creates
  members and leaves existing roles alone.
- **The email must be verified** by the provider (`email_verified`). An existing user
  with the same email is linked and keeps their password.
- **Provider only:** turn off password sign-in in the same Options tab. PocketBase
  itself, at `/_/`, always keeps its own password.
- **Removing someone** from the provider stops new sign-ins, but not a session that is
  already open. Delete their record in `users` as well to end it at once.

The other collections belong to PiPanda. Use Settings in the dashboard for those.

### Backups

Everything is in `/var/lib/pipanda`: the database in `pb_data` and, next to it,
`secret.key`, which encrypts the stored Bambu Lab and Home Assistant credentials.
Backups made in PocketBase contain only the database. Without the key you have to
sign in to both again.

## Camera setup

Shut the Pi down before connecting the Camera Module 3 to the Zero 2 W's narrow
22-pin CSI connector. A standard module needs the correct 15-to-22-pin cable.
Current Raspberry Pi OS detects official cameras automatically; do not enable
the legacy camera stack or add `start_x=1`.

Defaults are 1920x1080 at 30 fps, H.264 baseline at 4 Mbit/s, one-second
keyframes and continuous autofocus. Tune `/etc/pipanda/camera.env`:

```sh
WIDTH=1920
HEIGHT=1080
FRAMERATE=30
BITRATE=4000000
AUTOFOCUS_MODE=continuous
ROI=0.108,0.108,0.892,0.892
HORIZONTAL_FLIP=0
VERTICAL_FLIP=0
```

Restart after editing:

```sh
sudo systemctl restart pipanda-camera.service
```

`ROI` crops at capture time and scales the selected region to the unchanged
1920x1080 output, without software video transcoding. Its four values are
`x,y,width,height`, fractions of the full sensor frame before flips. The
default retains the marked print area with a little extra left margin to
preserve 16:9 rather than stretching the image. Use `ROI=0,0,1,1` for the full
field of view; older configurations without `ROI` also remain uncropped.
Cropping keeps the output pixel dimensions, not the original field of view
or amount of image detail.

## Diagnose

```sh
systemctl status pipanda.service pipanda-camera.service
journalctl -u pipanda.service -f
journalctl -u pipanda-camera.service -f
curl http://127.0.0.1/api/v1/health
sudo pipanda watch          # live printer reports
sudo pipanda-camera-test    # with no browser showing the camera
rpicam-hello --list-cameras
```

| Port | Protocol | Purpose |
| --- | --- | --- |
| 80 | TCP | Dashboard, API and camera signalling |
| 8555 | TCP and UDP | WebRTC video |

## Uninstall

```sh
sudo pipanda-uninstall
```

It keeps your configuration and database, and prints the commands that delete
those too.

## Make a release

In Forgejo, open **Actions**, pick **Build Raspberry Pi installer**, choose **Run
workflow** and enter a version such as `0.2.0`. The workflow tests everything,
builds the installer and publishes it with a changelog from the commits since the
last tag.

Releases are **pre-releases** by default. `pipanda update` ignores those, so you
can try one on your own Pi first. Then run the workflow again with the final
version and pre-release switched off.

Existing releases are never overwritten. If publishing fails halfway, delete the
incomplete draft in Forgejo before trying the same version again.

## Development

`install.sh` in this directory installs only the camera part from a checkout, for
camera work. `just deploy-check` checks the scripts and stages the installer
without root.
