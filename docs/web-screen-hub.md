# Web screen on the hub side

The web screen of a device (a browser opened on its page, streamed to the
technician as RFB) is rendered next to the hub instead of on the box. The
box only relays TCP: no change of agent is needed.

## Pieces

- `relais-screen`: a container next to the hub, with `network_mode: none`.
  It runs one Xvnc and one Chromium per session, each session under its own
  uid, in a fresh directory thrown away at the end.
- The hub: it opens the screen for the technician, and serves as the only
  way out of every Chromium, through a stream of type `tcp` to the box of
  the session.

The two only share the volume `/run/relais-screen` and two Unix sockets on
it. The contract is `internal/screenproto`.

| Socket | Listens | Connects | Carries |
|---|---|---|---|
| `screen.sock` | relais-screen | hub | one session per connection |
| `proxy.sock` | hub | relais-screen | the HTTP proxy traffic of one session per connection |

Both are `0660`, group `10001` (the hub's). Session uids are never in that
group.

## screen.sock

One connection is one session:

1. The hub writes one JSON line: `{"url": "...", "width": 1280,
   "height": 800, "token": "..."}`. The address follows
   `agentproto.CibleWeb` (canonical, private literal address); the size is
   brought within `agentproto.TailleWeb`; the token is 64 lowercase hex
   characters, drawn by the hub for this session.
2. relais-screen answers one JSON line: `{}` when the screen is ready,
   otherwise `{"error": "<reason>"}` and closes.
3. The raw RFB stream follows in both directions. Closing either end ends
   the session: processes killed, directory thrown away, uid released.

Reasons: `busy` (every slot taken, see `RELAIS_SCREEN_MAX`), `invalid
request`, `browser unavailable`, `start failed`.

## proxy.sock

Chromium's `--proxy-server` points at a loopback relay of its own session
inside relais-screen. The relay checks, through `/proc/net/tcp` and
`tcp6`, that each incoming connection belongs to the session's uid, then
opens `proxy.sock` and writes the session's token followed by `\n`.

The hub binds each token to one box. On a known token it serves HTTP
proxying: plain `http://` requests and `CONNECT` (https, WebSocket). Every
host must pass `agentproto.HoteWebPermis` (private literal address, no
name, no loopback, no link-local, no Internet), then is reached by a `tcp`
stream opened on the session's box, and on no other. The box applies its
own rule on top (never its own addresses nor its tunnels). Answers: `403`
when the hub or the box refuses the host, `502` when the device does not
answer. An unknown token gets the connection closed. Ending the session
cuts all its connections.

## Settings

| Variable | Default |
|---|---|
| `RELAIS_SCREEN_SOCKET` | `/run/relais-screen/screen.sock` |
| `RELAIS_SCREEN_PROXY` | `/run/relais-screen/proxy.sock` |
| `RELAIS_SCREEN_MAX` | `4` (1 to 64) |

## Limits of a session

- Chromium keeps its sandbox: never `--no-sandbox`.
- Its profile is new for each session and thrown away with the directory.
- A session whose processes use more than 768 MiB of resident memory is
  killed.
