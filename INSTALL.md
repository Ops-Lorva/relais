# Install Relais

This page has moved: [docs/en/hub-install.md](docs/en/hub-install.md) (English) · [docs/fr/hub-install.md](docs/fr/hub-install.md) (français). Boxes: [docs/en/box-install.md](docs/en/box-install.md) · [docs/fr/box-install.md](docs/fr/box-install.md).

## Web screen next to the hub

The compose file also starts `relais-screen`, which renders the web screens of devices: a Chromium per session, in a container without any network, whose every request goes through the hub to the box of the session. It needs one more file, next to `docker-compose.yml`:

```sh
curl -fL --create-dirs -o deploy/hub/screen-seccomp.json \
  https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.28.1/deploy/hub/screen-seccomp.json
```

This is Docker's default seccomp profile plus the user namespaces of Chromium's sandbox. `RELAIS_SCREEN_MAX` in `.env` sets the number of simultaneous screens (4 by default, about 250 MB each; raise `mem_limit` with it). Without `relais-screen`, full boxes render the screen themselves, as before; lite boxes have none. Details: [docs/web-screen-hub.md](docs/web-screen-hub.md).
