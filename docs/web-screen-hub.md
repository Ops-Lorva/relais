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
   `agentproto.CibleWeb` (canonical literal address, private or public); the size is
   brought within `agentproto.TailleWeb`; the token is 64 lowercase hex
   characters, drawn by the hub for this session.
2. relais-screen answers one JSON line: `{}` when the screen is ready,
   otherwise `{"error": "<reason>"}` and closes.
3. The raw RFB stream follows in both directions. Closing either end ends
   the session: processes killed, directory thrown away, uid released.

Reasons: `busy` (every slot taken, see `RELAIS_SCREEN_MAX`), `invalid
request`, `browser unavailable`, `start failed`.

A ready answer may announce features: `{"features": ["control"]}`. An
older relais-screen answers `{}`; an older hub ignores the field.

## Control channel (feature `control`)

The hub opens a second connection to `screen.sock` whose request line
is `{"control": "<token>", "long_url": true}`, the token of a running
session (an older relais-screen ignores `long_url`). Answer:
`{"features": ["long-url", "http-auth", "auth-release"]}`, or `{"error": "invalid request"}` for an
unknown token. Then JSON lines both ways (16 KiB at most from the hub,
64 KiB from relais-screen) until either end closes; the channel ends
with its session.

relais-screen to hub:

- `{"state": {"url": "...", "cut": false, "back": true, "forward": false,
  "loading": false, "unverified": true}}`: the page in front (the last
  tab opened that is still there), sent at once and at each change:
  navigation, redirection, history API, anchor, loading, certificate.
  `url` is cut to 2048 bytes, or 8 KiB for a hub whose control request
  carried `"long_url": true` (an event line is then 64 KiB at most);
  `cut`: it was cut; `unverified`: an https page whose certificate failed
  verification (accepted, see `--ignore-certificate-errors`); `auth`,
  `realm` (feature `http-auth`): the origin and the realm (256 bytes at
  most) of the HTTP authentication (Basic, Digest) the page asks for.
- `{"fill": "done" | "origin" | "nofield"}`: result of the last fill or
  auth.

Hub to relais-screen: `{"op": "back" | "forward" | "reload" | "stop"}`,
`{"op": "navigate", "url": "..."}` (canonical `agentproto.CibleWeb`
address), `{"op": "fill", "origin": "https://192.168.1.1", "user":
"...", "password": "..."}`, `{"op": "auth", "origin":
"http://192.168.1.1:9091", "user": "...", "password": "..."}`. A
malformed or refused command ends the channel.

relais-screen drives Chromium through `--remote-debugging-pipe`
(descriptors 3 and 4, held by relais-screen only: no port, nothing a
page or another session reaches). A fill runs in an isolated world of
the page in front: it checks `location.origin` against `origin`, then
types into the focused or first visible password field and the text
field before it, of the page or of a frame of the same origin.

HTTP authentication: relais-screen enables the `Fetch` domain on each
page for documents and the scripts' calls only (`resourceType:
Document`, `XHR`, `Fetch`, request stage, `handleAuthRequests`): such a
request waits for one round trip on the pipe, no other request is
paused, and the proxy filters every request as before. A server challenge (`Fetch.authRequired`, source `Server`)
stays paused, for 20 seconds at most: the state carries `auth` and
`realm`, the previous page stays shown, loading. `auth` for that origin
answers it (`ProvideCredentials`): the request goes on, a form's POST
included, and no history entry is added; a refused credential is asked
again, paused again. Past the 20 seconds the challenge is answered
`Default`: Chromium shows its own sign-in box, which the technician may
fill or cancel (the 401 page then shows); the same challenge met again
(box cancelled, a typed credential refused) stays the browser's. The
state still carries `auth`: `auth` then keeps the credential for that
origin 30 seconds (dropped after, used or not), asks the page again in
place (`location.replace` of its address from an isolated world: no
entry added; a reload for a frame's challenge) and answers the next
challenge of that origin with it, once. That second way asks again with
a GET: a form's POST refused past the 20 seconds is not posted again.
`origin` when the page no longer asks for that origin. The state forgets
the challenge once the page is of another origin, or of that origin
with a status other than 401, or stopped. A proxy's challenge never
waits nor gets a credential, and ends the page's challenge. A frame's
challenge (another origin of the page's site included) is named the same
way and answered for that origin only; a frame of another site runs in
a process of its own, not followed: its challenge is the browser's. A
call's challenge (a page that loads freely and whose scripts' requests
ask, an Axis camera's API) is the page's when of the page's origin: the
calls that meet it while it waits are paused with it and `auth` answers
them all; the credential is then kept 30 seconds for the page's next
calls of that origin, each once, a call it answered that is asked again
(refused) ending it; asked again past the 20 seconds, the page is
reloaded. Another origin's call is the browser's. The
technician who has no credential to choose gets the browser's box at once: the hub sends `auth-release` (feature
`auth-release`) as soon as the state names a challenge for which the
account has nothing to offer (no `identifiants.voir`, or no credential
attached to the challenge's host, as the filtered menu), and the
Credentials menu's "Type it myself" sends it too; closing the menu does
not. `{"op": "auth-release", "origin": "..."}` answers the paused
challenge of that origin `Default` at once, the state still naming it.
An older relais-screen, which does not announce the feature, gets no
such command (it would end the channel): its box comes after the wait.
The first page may meet its challenge before relais-screen follows it
(the browser's sign-in box then over an error page, or the 401 page):
a first document refused with a 401 is asked again once, in place, so
that the challenge goes through `Fetch`; a network error is not (its
request may have acted).

On the hub, the Web tab names each screen with a random id (`?screen=`
of `/ws/web`) and opens `/ws/web/nav?device=<id>&screen=<id>` (same
account, same tab), which relays the states and the buttons; a typed
address follows the opening's rules. `POST /devices/{id}/web/fill`
(`identifiants.voir`, `web.ouvrir`, elevation) types a credential of the
box's site into the page, if its origin is still the one the technician
confirmed; journal `journal.web_credential_filled` (credential, site,
origin, box), never the value. `POST /devices/{id}/web/auth` (same
rights) answers the HTTP authentication the page asks for, if its origin
is the one confirmed; journal `journal.web_credential_http_auth`
(credential, site, origin, realm quoted and cut to 100 characters, box).
A credential relais-screen did not take (the page changed meanwhile, the
screen closed) gets a second line, `journal.web_credential_not_sent`,
with the reason. The Credentials menu shows the
credentials attached to the page's host (device sheet addresses, the
boxes' declared connections), with All for the others; only All when
none is attached.

What is guaranteed: the hub never sends the password to the technician's
browser, nor writes it to the journal or the logs. The page itself may
show it (a "show password" toggle, an echo of a form), and the screen
then shows it. As defence in depth, the hub masks the passwords typed in a
screen in the addresses it reports: raw, percent-encoded (any case, a
space as `+` or `%20`) once, twice or three times, anywhere in the
address, in the host whatever its case, or, from 6 bytes, in standard or
URL base64 at any alignment. A password under 8 bytes is not looked for
in the scheme nor in the host:port, where a few characters turn up by
chance. Not masked: any other transformation by the page (hash,
encryption, other encodings, a password in pieces, a name in punycode);
a space and a `+` are taken for one another, which may mask a little
more. The hub asks for addresses up to 8 KiB (`long_url`, feature
`long-url`), masks them, then cuts them to 2048 bytes for the bar; an
address that was cut before the masking (beyond 8 KiB, or an older
relais-screen) ends before its last parameter or path segment. A screen
keeps every password typed in it masked until it ends: past 64, a fill
is refused (`{"fill": "limit"}`). The origin a fill is checked against
comes from the real address, never from the masked one. A screen without the feature (box
engine, older relais-screen) keeps the plain bar.

A connection closed before its request line gets no answer and leaves no
log: the hub opens one to check that relais-screen answers.

## On the hub

With `RELAIS_SCREEN_SOCKET` set, the hub listens on `proxy.sock` and the
Web tab of every box goes through relais-screen when it answers and the
box relays tcp streams to a device (a lite box announcing `tcp`, a full
box from agent 0.7.0). Otherwise a full box renders the screen itself, as
before, and a lite box has none (409). The rights, the elevation, the
journal line, the `terminal.ouvert` event (its detail says `engine: hub`
or `box`), the closing on loss of access and the inactivity and duration
limits are the same for both. One screen per box, kept by the hub; the
screen ends when the box goes offline.

## proxy.sock

Chromium's `--proxy-server` points at a loopback relay of its own session
inside relais-screen. The relay checks, through `/proc/net/tcp` and
`tcp6`, that each incoming connection belongs to the session's uid, then
opens `proxy.sock` and writes the session's token followed by `\n`.

The hub binds each token to one box. On a known token it serves HTTP
proxying: plain `http://` requests and `CONNECT` (https, WebSocket). Every
host must pass `agentproto.HoteWebPermis` (literal address, private or
public; no name, no loopback, no link-local, no multicast), then is reached by a `tcp`
stream opened on the session's box, and on no other. The box applies its
own rule on top (never loopback nor its tunnels; its own LAN addresses on a lite host only). Answers: `403`
when the hub or the box refuses the host (an agent older than 1.7.0
refuses a public address), `502` when the device does not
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
- Its profile is new for each session and thrown away with the directory:
  nothing persists from one screen to the next (cookies, storage,
  history, tabs). Its `Preferences` and the image's managed policy turn
  the password manager and autofill off.
- The managed policy (`deploy/hub/screen-chromium-policy.json`) blocks
  the browser's own pages (`chrome://`, `chrome-untrusted://`), the
  developer tools (`devtools://`), page sources (`view-source:`) and the
  container's files (`file://`); it refuses file choosers
  (`AllowFileSelectionDialogs`, so no upload and no Ctrl+O or Ctrl+S),
  downloads, printing, incognito and guest windows, other profiles,
  bookmarks and a saved history. relais-screen closes any developer tools
  window and any browser page a shortcut opens (new tab or window,
  history, downloads…): no policy stops those shortcuts.
  `DeveloperToolsAvailability: 2` is not used: it also refuses the
  DevTools pipe.
- The browser quitting (its last tab closed) ends the session at once.
- A box moved to another site ends its screen at once (`web.end.moved`).
- A session whose processes use more than 768 MiB of anonymous and shared
  memory (`RssAnon` + `RssShmem`) is killed. File-backed pages are not
  counted: Chromium's binary is mapped by each of its processes.
- Its `TMPDIR` is its directory: nothing of it is left in `/tmp`.

## Container

`docker-compose.yml` runs relais-screen with `network_mode: none`,
`read_only`, `init` (orphans of the sessions are reaped), a `/tmp` tmpfs,
`no-new-privileges`, `pids_limit` and `mem_limit`. Capabilities: all
dropped, then `SETUID` and `SETGID` (each session under its uid), `KILL`
(end it), `CHOWN` (its directory, the group of `screen.sock`) and
`DAC_OVERRIDE` (its RFB socket and directory, which are its uid's, and the
hub's `proxy.sock`).

Chromium's sandbox is its user namespace sandbox (the setuid
`chrome-sandbox` would need `CAP_SYS_ADMIN`):

- `deploy/hub/screen-seccomp.json` is Docker's default profile plus
  `clone` and `unshare` of user, pid and network namespaces (never mount,
  uts, ipc nor cgroup ones) and `chroot`;
- `apparmor=unconfined`: Docker's `docker-default` AppArmor profile
  refuses user namespaces on hosts whose AppArmor mediates them (Debian 13,
  Ubuntu 24.04). Mounts stay refused by the seccomp profile.

Measured on amd64 (Chromium 142, Alpine 3.22): image 341 MB compressed;
one session on a simple page, about 180 to 230 MB of container memory and
85 tasks.
