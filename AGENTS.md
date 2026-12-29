# AGENTS.md

PiPanda: a self-hosted dashboard for Bambu Lab printers, running on a Raspberry Pi
Zero 2 W. One Go binary with PocketBase embedded, a SolidJS app inside it, and
go2rtc for the camera. The printer protocol is undocumented and reverse
engineered, so treat working protocol code as load-bearing.

## Toolchain is not on PATH

Go, bun, just and shellcheck come from devenv, which direnv loads after a one-time
`direnv allow`. Without direnv, prefix commands: `devenv shell -- just check`. The
environment also sets `CGO_ENABLED=0` and `PIPANDA_STATE_DIR=$PWD/.state`.

## Commands

| Task | Command |
| --- | --- |
| Fast check | `just check` (format, vet, Go tests, frontend types) |
| Everything | `just ci` (adds installer tests, browser test, Pi build) |
| Race detector | `just test-race` |
| Simulated printers | `just dev`, with `just web` for hot reload |
| Browser test | `just web-e2e`; `web/e2e/run.sh DIR` also saves screenshots |
| Frontend dependencies | `just install` (bun only, never npm/pnpm/yarn) |

`deploy/pi-os/release.Dockerfile` repeats these checks for releases, except for the
browser test. Keep the two in sync. `.forgejo/workflows/pi-release.yml` runs it on
the runner's shared BuildKit, which caches modules and compiled packages.

## Layout

- `internal/bambu/{cloud,signing,status,printer}`: the protocol. `printer.Session`
  is one connection; it does not reconnect by itself.
- `internal/manager`: one worker per enabled printer. Reconnects with backoff,
  renews signing keys, finds thumbnails, publishes updates.
- `internal/store`: the only code that touches our PocketBase collections, and
  the only place where secrets are encrypted and decrypted.
- `internal/server`: `/api/v1`, the realtime topic, the camera proxy and the site.
- `internal/fake`: simulated broker, printer, cloud and Home Assistant. Tests and
  `cmd/simulator` share them.
- `migrations`: collections and access rules. Released migrations never change;
  add a new file.
- `web/src`: Solid 2 with its router, not React and not Solid 1. Read
  `web/node_modules/solid-js/CHEATSHEET.md` before changing it. `router.ts` has
  the pages, `pocketbase.ts` is the session, `api.ts` the `/api/v1` client. `web/dist` is embedded, so run `just web-build` before
  building a binary; an empty `dist` builds without an error.

Two Solid 2 traps that types and builds do not catch: `aria-*` needs `"true"` or
`"false"`, because a boolean only adds or removes the attribute. A plain signal
set along with `refresh()` shows only once the refresh is done, so a busy flag
needs `createOptimistic`. `just dev` with `just web` prints Solid's warnings.

Users and Home Assistant are edited only in the PocketBase dashboard, so their
fields carry `Help` texts and `server.checkHomeAssistant` tests the connection on
save. Do not add settings pages for them to the app.

Stored data goes through PocketBase's record API and its rules. Add an `/api/v1`
route only for live state, commands, or something that needs a secret.

## Rules that look like mistakes (do not "fix" them)

- **Status is a JSON document, not structs.** P1 reports carry only changed
  fields. Objects merge by key, arrays are replaced whole, unknown fields are
  kept. `status.Dashboard` is only a view of it.
- **Never request `pushall` on a loop.** Building a full status stalls the P1's
  processor and leaves marks on the print. It is sent once per connection and at
  most every five minutes.
- **Signed bytes are the sent bytes.** Never re-encode a signed command, and never
  let Go escape HTML in it. `testdata/reference.json` holds output that
  worked with the real printer.
- **A timed-out command is never retried.** The printer may have carried it out.
- **`cloud` pretends to be Orca Slicer** to get past Cloudflare, and the
  certificate service expects Bambu Handy's headers. Do not tidy them away.
- **LAN mode skips TLS verification.** The printer's certificate is self-signed
  and not issued for its address. Cloud connections are always verified.
- **A login that returns `verifyCode` has already sent the code.** Do not send
  another.
- **The live topic is `live/{id}`**, because `printers/{id}` is PocketBase's own.
- **The realtime send has a timeout.** PocketBase's `client.Send` blocks until the
  browser reads, so one stuck phone would stop updates for everyone.
- **Sign-in uses a client without a stored session.** PocketBase answers 401 to any
  request with an ended session, even a sign-in.
- **`oauthSignIn` replaces `CreateData` and marks users verified.** The browser fills
  `CreateData`, so it could ask for the admin role. PocketBase gives an unverified
  user a random password at their first provider sign-in.
- **The camera proxy allows four paths.** go2rtc's other API can start programs.

## Security

- Tokens, access codes and private keys never reach logs or the browser. New
  secret fields must be hidden in the migration and encrypted in `store`.
- New `/api/v1` routes go into the signed-in or admin group in `server.Bind` and
  into the lists in `TestPermissions`.
- Heater targets, fan speeds and other printer values are checked in
  `printer.Session`. There is no raw G-code in the API; keep it that way.
- Never send a heater, motion or print command to a real printer without the
  user's go-ahead at that moment.

## Pi and releases

- Releases are manual: Forgejo Actions, "Build Raspberry Pi installer". They are
  pre-releases by default, because `pipanda update` installs the newest full one.
- `pipanda.service` runs as the fixed user `pipanda-web`, not `DynamicUser`, so that
  `sudo pipanda setup` can open the same database.
- The Pi has 512 MB for everything. `GOMEMLIMIT` is set in the unit.
- Changing the arguments in `pipanda-camera-source` means updating the list in
  `deploy/pi-os/tests/run.sh`, which checks them exactly.
- PocketBase is pinned and still before 1.0. Read its changelog before updating.
