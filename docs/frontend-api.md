# API

The browser app uses two APIs on the same origin:

- PocketBase's own API under `/api/collections` for stored data: `users`,
  `printers` and `bambu_accounts`. The [PocketBase docs](https://pocketbase.io/docs/)
  describe it.
- The routes under `/api/v1` for live printer state, commands and everything
  that needs a secret.

Both take the token from `POST /api/collections/users/auth-with-password` in the
`Authorization` header.

## Roles

There are two roles, `admin` and `member`. Every signed-in user sees and controls
every printer. Only admins manage users, printers, Bambu Lab accounts and Home
Assistant. Nobody can change their own role or delete themselves, so one admin
always remains.

Sign-up is closed. `pipanda setup` creates the first admin, together with a
PocketBase superuser for the database dashboard at `/_/`.

## Errors

Errors have PocketBase's shape. `data.code` is stable, `message` is for people:

```json
{ "status": 503, "message": "The printer is offline.", "data": { "code": "printer_offline" } }
```

Request bodies are strict JSON: an unknown field is a `422 invalid_body`.

## Routes

`A` routes need an admin, `U` any signed-in user, `C` the media cookie.

| Route | | Purpose |
| --- | --- | --- |
| `GET /health` | | `status` and `setup_required` |
| `POST /media-session` | U | Set the media cookie |
| `DELETE /media-session` | | Clear it |
| `GET /printers/{id}/dashboard` | U | What the dashboard shows |
| `GET /printers/{id}/state` | U | The printer's full status document |
| `GET /printers/{id}/thumbnail` | C | Image of the current print |
| `POST /printers/{id}/light` | U | `{"mode": "on"}`, `off` or `flashing` |
| `POST /printers/{id}/print` | U | `{"action": "pause"}`, `resume` or `stop` |
| `POST /printers/{id}/speed` | U | `{"level": "silent"}`, `standard`, `sport` or `ludicrous` |
| `POST /printers/{id}/temperature` | U | `{"heater": "nozzle", "target": 220}`; nozzle up to 300, bed up to 100, 0 is off |
| `POST /printers/{id}/fan` | U | `{"fan": "part", "percent": 50}`, also `aux` and `chamber` |
| `POST /bambu/login` | A | `account`, `password`, `region`, or `code_login` for an emailed code |
| `POST /bambu/verify` | A | `flow` and `code`, when login asks for one |
| `GET /bambu/accounts` | A | Accounts with token and signing key expiry |
| `GET /bambu/accounts/{id}/devices` | A | Printers on the account |
| `POST /bambu/accounts/{id}/printers` | A | Add one by `serial` |
| `POST /bambu/accounts/{id}/signing` | A | Renew the signing keys now |
| `GET /homeassistant` | U | Address and entities, never the token |
| `PUT /homeassistant` | A | Check the connection, then save it |
| `POST /homeassistant/test` | A | Check the saved connection |
| `DELETE /homeassistant` | A | Remove it |
| `GET /homeassistant/entities` | U | Current states of the configured entities |
| `POST /homeassistant/control` | U | `group`, `entity_id`, and `on` or `percentage` |
| `GET /makerworld/models` | U | `keyword`, `offset`, `limit` (at most 48) |
| `GET /makerworld/models/{id}` | U | One model |

A command returns `202` once the printer acknowledged it. The light is the
exception: the printer does not acknowledge it, so `202` only means it was sent.
In both cases the new value arrives with the next status report. A
`504 command_timeout` means the printer may still have carried the command out,
so nothing retries it.

`capabilities` in the dashboard says which commands can work right now. Print,
speed, temperature and fan commands need signing keys, which the backend fetches
and renews by itself.

Changing the Home Assistant address needs the token again. Otherwise the stored
token could be sent to any address.

## Live updates

Subscribe to `live/{printer id}` through PocketBase realtime. The message is the
same document as `GET /printers/{id}/dashboard`:

```ts
const stop = await pb.realtime.subscribe(`live/${id}`, (dashboard) => { … });
```

The current state arrives right after subscribing, so a reconnect needs no extra
request. After that there are at most two updates per second, and none when
nothing changed. Do not confuse the topic with `printers/{id}`, PocketBase's own
topic for changes to the stored record.

## Camera and images

An `<iframe>` or `<img>` cannot send an `Authorization` header. The app therefore
calls `POST /media-session`, which sets an HttpOnly cookie for one hour, and
renews it while it is open. That cookie opens the thumbnail and `/camera/` routes
and nothing else.

`/camera/` passes on only go2rtc's player page, its two scripts and the
signalling socket for streams named in a printer's `camera_stream`. The rest of
go2rtc's API can start programs, so it stays unreachable. Video itself goes
directly from go2rtc to the browser on port 8555.
