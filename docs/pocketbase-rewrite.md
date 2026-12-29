# Go + PocketBase rewrite plan

Status: **Phases 0-5 done, 6 and 7 waiting for real hardware**. Branch: `pocketbase-rewrite`. The Zig backend is preserved
at the tag `archive/zig-backend` (`5fd29ff`, v0.1.6).

There is no data migration. A Pi moving to this version signs in to Bambu Lab
and enters its Home Assistant details again.

## Target

One static Go binary, `pipanda`, with PocketBase embedded as a library. It
serves the SolidJS app, the API, realtime updates, the camera proxy and the
PocketBase dashboard at `/_/`. go2rtc stays a separate service. nginx and
Node.js are no longer needed on the Pi.

```
browser -- HTTP + SSE --> pipanda (Go, :80)
                            |-- PocketBase: users, collections, /_/
                            |-- printer manager -- MQTT --> cloud broker or printer
                            |-- Home Assistant, MakerWorld, Bambu cloud (HTTPS)
                            `-- /camera/ proxy --> go2rtc 127.0.0.1:1984
browser <-- WebRTC media, :8555 --> go2rtc
```

### Measured before writing this

| Check                                                 | Result                                        |
| ----------------------------------------------------- | --------------------------------------------- |
| PocketBase 0.43.3 embedded, static arm64 build        | 24 MB (9 MB gzipped); the Zig binary is 10 MB |
| Its memory on x86-64, idle and after 500 requests     | 38 MB and 34-44 MB RSS                        |
| Cloudflare with Go's HTTP client and the Orca headers | normal 401 for a bad token, no block          |
| MakerWorld search from Go                             | 200                                           |

Not measured: anything on the Pi itself.

"Fast" here comes from pushing changes to the browser instead of polling every
second, and serving state from memory. Go will use more memory than Zig did.

## Decisions

| Topic              | Decision                                                                         | Reason                                                                                                             |
| ------------------ | -------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| PocketBase         | Embedded Go library, `ganigeorgiev.com/pocketbase/pocketbase` v0.43.3            | The MQTT sessions must share a process with the database and realtime. The old GitHub import path stops at 0.40.6. |
| MQTT               | `github.com/eclipse/paho.mqtt.golang` (MQTT 3.1.1)                               | Replaces our hand-written MQTT and TLS code. Reconnect policy stays ours, see below.                               |
| Live printer state | In memory only, never written per report                                         | Per-second SQLite writes would wear out the SD card.                                                               |
| Browser updates    | PocketBase realtime, topic `printers/<id>`, at most 2 per second                 | Replaces the 1-second poll.                                                                                        |
| API                | PocketBase's record API for stored data; `/api/v1/*` for commands and live state | Less custom code. Errors use PocketBase's shape.                                                                   |
| Frontend           | Keep SolidJS 1.9 and the current design                                          | The rewrite is about the backend.                                                                                  |
| CLI                | `serve`, `setup`, `watch`, `update`, plus PocketBase's own commands              | Bambu login moves to the web UI only. CLI login on the Pi wrote to a directory the service never read.             |

## Data model

All collections are created by Go migrations in `migrations/`. Public sign-up is
off.

| Collection            | Fields                                                                                                                        |
| --------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `users` (auth)        | name, role: `admin` or `member`                                                                                               |
| `bambu_accounts`      | label, account, region, mqtt_username, access_token (secret), expires_at                                                      |
| `printers`            | bambu_account, serial (unique), name, model, transport (`cloud` or `lan`), host, access_code (secret), camera_stream, enabled |
| `signing_credentials` | bambu_account (unique), cert, crl, cert_id, private_key (secret), expires_at                                                  |
| `ha_instances`        | name, base_url, token (secret)                                                                                                |
| `ha_entities`         | ha_instance, entity_id, group (`light`, `temperature`, `fan`), position; unique per instance                                  |

- Everyone signed in sees the same printers and devices. Admins manage accounts,
  printers and integrations; members view and control.
- Secret fields are hidden from the API and encrypted with AES-GCM. The key is a
  0600 file outside `pb_data`, so PocketBase backups do not contain it.
- Several printers can be connected at once. The UI gets a printer selector.

## Code layout

```
main.go                 PocketBase app, commands, wiring
migrations/             collections and access rules
internal/bambu/cloud    login, devices, tasks, cover download
internal/bambu/signing  command envelope and credential provisioning
internal/bambu/status   report merge, snapshot, dashboard projection
internal/bambu/printer  MQTT session, commands, acknowledgements
internal/manager        one supervised session per enabled printer
internal/homeassistant  probe, states, service calls
internal/makerworld     browse and detail
internal/secret         field encryption
internal/server         /api/v1 routes, realtime, camera proxy
web/                    the frontend, moved from frontend/ and embedded
```

## Behaviour that must survive

These come from the Zig code and have cost real debugging. Each gets a test.

1. Status reports are deep-merged JSON: objects by key, arrays replaced whole,
   unknown fields kept. Numbers may arrive as strings.
2. `pushall` is sent once per connection, never on a loop. New: at most once per
   five minutes per printer, so a flapping network cannot stall a print.
3. Signed `print` commands: the signed bytes are the sent bytes, `user_id` is
   inside the signature, sequence ids start in 20000-29999, and JSON is not
   HTML-escaped (Go does that by default).
4. `app_cert_install` runs on every connection and must be acknowledged before a
   signed command is sent.
5. Acknowledgements match on command and sequence id before the merge, with an
   8-second timeout. A timed-out command is never retried automatically.
6. Temperature and fan limits, whole numbers only, no raw G-code in the API.
7. Orca Slicer headers for the Bambu cloud; Handy headers for the certificate
   service.
8. A login that returns `verifyCode` has already sent the code. Do not send
   another.
9. TLS verification is skipped for the printer in LAN mode only.
10. Home Assistant tokens are never returned, and changing the URL requires the
    token again. Only configured entities can be controlled, in their own group.
11. MakerWorld: two different endpoints for feed and search, one request at a
    time, responses cut down before they reach the browser.
12. Response size limits on every upstream call, and secrets never logged.

## Security changes

- Every `/api/v1` route except health needs a signed-in user. Today there is no
  access control at all.
- The camera proxy needs a short-lived HttpOnly cookie, because an iframe cannot
  send an Authorization header. Today the camera is open to the LAN.
- `sudo pipanda setup` creates the first admin on the Pi, so no one else on the
  network can claim a fresh install.
- Realtime printer topics reject signed-out clients.
- The site stays plain HTTP on the LAN, as now, so passwords cross it
  unencrypted. Use a TLS reverse proxy for anything beyond a trusted network.

## Phases

Each phase ends with passing checks and its own commit. Zig stays in the tree as
the reference until phase 7.

0. **Dev environment.** Done: devenv and direnv replace the flake.
1. **Skeleton.** Go module, PocketBase app, migrations, encryption, roles,
   `setup`. _Done when_ tests prove guests and members cannot read or change
   what they should not.
2. **Protocol core.** Status, signing, provisioning, cloud client. Fixtures are
   generated from the Zig code. _Done when_ Go matches them, including
   byte-identical signed commands.
3. **Printer sessions.** MQTT, commands, manager with automatic reconnect. _Done
   when_ tests pass against a fake printer on a local broker: reconnects, lost
   and rejected acknowledgements, stale sequence ids, two printers.
4. **API.** Bambu login, printer control, realtime, thumbnails, Home Assistant,
   MakerWorld, camera proxy. _Done when_ every endpoint has success, failure and
   permission tests.
5. **Frontend.** Sign-in, PocketBase SDK, realtime instead of polling, printer
   selector, user and printer settings. _Done when_ a browser test covers
   sign-in, live updates, a light toggle and settings against the fake printer.
6. **Real printer check, with you.** On the development machine: Bambu login,
   cloud and LAN status, light, then temperature, fan, speed and pause/resume at
   a moment you choose. No heater or print command is sent without you.
7. **Pi release.** Installer, systemd unit, CI and docs; remove Zig, nginx,
   Node.js and the signing script. _Done when_ the staged installer tests pass,
   then a pre-release runs on your Pi for 24 hours within 120 MB RSS with no
   restarts.

Phase 7 details that are easy to miss:

- The workflow's `objdump` check for AES/SHA instructions must go. Go binaries
  always contain them and choose at runtime from the CPU's reported features;
  go2rtc is also Go and already runs on this Pi. Running the binary on the Pi
  replaces the check.
- `DynamicUser` needs `CAP_NET_BIND_SERVICE` to listen on port 80.
- The installer must remove its old nginx site and free port 80 without breaking
  other nginx sites.
- `pipanda update` on existing Pis installs the newest release, so this one must
  be a pre-release until you accept it. Its notes must say that you sign in
  again.
- Set `GOMEMLIMIT`, keep few PocketBase logs, and take backups off the SD card
  if wanted.

## Not included

Print history, timelapse recording, sending files to the printer, MakerWorld
downloads, motion control, OAuth sign-in and Home Assistant discovery. The data
model leaves room for them.

## Risks

| Risk                                                       | Handling                                                   |
| ---------------------------------------------------------- | ---------------------------------------------------------- |
| Signed commands fail on the real printer though tests pass | Byte-identical fixtures, then phase 6 before any release   |
| Memory on the 512 MB Pi                                    | 120 MB limit checked in phase 7; go2rtc shares the machine |
| PocketBase is pre-1.0 and changes APIs                     | Exact version pin, few places that touch it                |
| Bambu changes its private API                              | Same exposure as today                                     |
