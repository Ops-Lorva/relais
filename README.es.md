<p align="center"><a href="README.md">English</a> · <a href="README.fr.md">Français</a> · <b>Español</b></p>

# Relais

**Un hub autoalojado y un pequeño agente para una caja Raspberry Pi, que permiten a un técnico a distancia llegar a los equipos de un sitio del cliente (consola serie, SSH/Telnet, red) mediante una caja instalada in situ.**

Una caja Relais se instala in situ, por cualquier persona, y se conecta a la red del cliente y a los puertos de consola serie de sus conmutadores y routers. Llama a su hub. Desde un navegador, sus técnicos trabajan a distancia: abren esas consolas, guardan un registro de cada sesión y comparten los archivos y scripts necesarios — sin VPN hacia la red del cliente y sin abrir ningún puerto entrante en ella.

---

## Funcionamiento

Relais consta de dos piezas:

| | Función |
|---|---|
| **El hub** (`relais-hub`) | Un contenedor Docker en un servidor que usted controla. Interfaz web, cuentas, sitios, biblioteca de archivos, catálogo de scripts, grabaciones de sesiones. Todo lo que almacena se cifra con una clave maestra que usted proporciona. |
| **El agente** (`relais-agent`) | Un binario Linux estático (arm64, armv7, amd64) en la caja. Se empareja una vez con el hub, mantiene después una conexión saliente abierta y retransmite las consolas serie USB conectadas a ella. |

**Siempre es la caja la que llama al hub, nunca al revés.** No se abre nada en entrada en la red del cliente.

```
   Técnico (navegador)
          │  HTTPS
          ▼
  ┌──────────────────┐      proxy inverso (TLS)
  │    relais-hub    │◄──── :8470  interfaz web, /api/v1/pairing, /agent/v1
  │  (Docker, SQLite,│
  │  datos cifrados) │
  └──────────────────┘
          ▲
          │  WebSocket abierto por la caja (solo saliente)
          │
  ┌───────┴──────────┐   sitio del cliente
  │   relais-agent   │──── serie USB ──► puertos de consola conmutador / router
  │  (Raspberry Pi)  │──── Ethernet  ──► red del cliente
  └──────────────────┘
```

El protocolo entre el agente y el hub se describe en [`docs/protocole-agent.md`](docs/protocole-agent.md) (en francés).

## Funcionalidades

Lo que se entrega hoy:

| Ámbito | Descripción |
|---|---|
| **Parque** | Lista de cajas con estado en línea, sitio, direcciones detectadas, puerta de enlace y perfil de red; ficha por caja |
| **Emparejamiento** | Código de un solo uso creado en el hub (válido 24 h), `relais-agent appairer` en la caja |
| **Consolas serie en el navegador** | Terminal (xterm.js) en cualquier adaptador serie USB de una caja; identificadores de puerto estables (`console1`…) que siguen al adaptador, no a la toma USB; 9600 baudios 8N1 |
| **Grabación de sesiones** | Cada sesión de consola se graba, se cifra, se lista y se puede reproducir en el navegador |
| **Sitios y permisos** | Cajas agrupadas por sitio del cliente; cuentas de técnico limitadas a algunos sitios, o a todos |
| **Cuentas** | Roles `admin` y `technicien`, correo y contraseña (argon2id), claves SSH públicas en el perfil |
| **Biblioteca de archivos** | Carpetas y archivos (firmwares, configuraciones…), cifrados en reposo, procesados en flujo al subir |
| **Catálogo de scripts** | Importación de scripts con manifiesto, versionados y almacenados cifrados (solo catálogo: la ejecución aún no se entrega) |
| **Ajustes de las cajas** | Zona horaria, NTP, DNS de respaldo, Wi-Fi de gestión y PIN del técnico, versionados y enviados a las cajas conectadas (guardados en la caja, aún no aplicados) |
| **Registro de auditoría** | Inicios de sesión, emparejamientos, cambios de ajustes y acciones de administración |

## Instalación

### Hub (Docker)

Requisitos: Docker con Compose v2, y un nombre de dominio servido por HTTPS mediante un proxy inverso (Traefik, Caddy, nginx…) que alcance el puerto 8470 del contenedor.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.1.1/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.1.1/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# editar .env: RELAIS_AGENT_URL=https://relais.example.com/agent/v1
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Abra después `https://relais.example.com/setup`, pegue el token de instalación y cree el primer administrador. La imagen `ghcr.io/ops-lorva/relais-hub` es pública.

**Guarde la clave maestra fuera del servidor.** Sin ella, la biblioteca, las grabaciones, los scripts y los secretos de los ajustes ya no se pueden leer.

Procedimiento completo, proxy inverso y actualizaciones: [`INSTALL.md`](INSTALL.md) (en francés).

### Agente (en la caja)

En la caja, como root, con un código de emparejamiento creado en el hub (Cajas, Añadir):

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/main/deploy/install.sh \
  | sudo sh -s -- --hub https://relais.example.com --code XXXX-XXXX
```

El script descarga el agente de la última Release `agent-X.Y.Z`, lo verifica con `SHA256SUMS`, crea el usuario `relais` y la unidad systemd, empareja la caja e inicia el servicio. Volver a ejecutarlo actualiza el agente. Opciones e instalación manual: [`docs/agent-installation.md`](docs/agent-installation.md) (en francés).

## Configuración

El hub lee su configuración del entorno (`.env` con Docker Compose).

| Variable | Por defecto | Descripción |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | Clave maestra, 32 bytes en base64. Obligatoria, salvo si se define `RELAIS_MASTER_KEY_FILE` |
| `RELAIS_MASTER_KEY_FILE` | — | Archivo que contiene la clave maestra (secreto Docker). No definir ambas |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | URL entregada a las cajas al emparejarse; detrás de un proxy, `https://<hub>/agent/v1` |
| `RELAIS_TRUSTED_PROXIES` | vacío | CIDR o direcciones de los proxies inversos de confianza, separados por comas. `X-Forwarded-For` solo se lee si viene de ellos, tomando la dirección más a la derecha que no sea un proxy de confianza. Vacío: la cabecera se ignora |
| `RELAIS_COOKIE_SECURE` | `true` | Cookies de sesión solo por HTTPS. `false` únicamente para una prueba en HTTP |
| `RELAIS_LISTEN` | `:8470` | Escucha de la interfaz web y de la API de emparejamiento |
| `RELAIS_AGENT_LISTEN` | `:8444` | Escucha reservada al túnel de los agentes; nunca se publica |
| `RELAIS_DATA_DIR` | `/data` | Carpeta de datos (base de datos, archivos cifrados) |
| `RELAIS_BACKUP_DIR` | `/backup` | Archivos de copia de seguridad (volumen propio); la clave maestra nunca está en ellos. Restauración con `relais-hub restore`, ver [`INSTALL.md`](INSTALL.md) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | Tamaño máximo de una subida a la biblioteca, en bytes |
| `TZ` | `Europe/Paris` | Zona horaria para mostrar las horas |

En la caja, el agente lee `RELAIS_AGENT_STATE_DIR` (la unidad systemd fija `/var/lib/relais`): donde guarda su identidad y los ajustes recibidos.

## Versiones

El hub y el agente se publican por separado, cada uno con su tag:

| Tag | Publica |
|---|---|
| `hub-X.Y.Z` | Imagen Docker `ghcr.io/ops-lorva/relais-hub:X.Y.Z` |
| `agent-X.Y.Z` | Binarios del agente y `SHA256SUMS` en la Release de GitHub |

La versión que muestran `relais-hub version` y `relais-agent version` procede del tag, inyectada en la compilación (`-ldflags`). No hay imagen `latest`: fije la versión en `docker-compose.yml`.

## Seguridad

- Todos los datos almacenados por el hub (biblioteca, grabaciones, scripts, secretos de los ajustes) se cifran con la clave maestra.
- Las contraseñas se derivan con argon2id; las verificaciones simultáneas están limitadas para acotar la memoria.
- Inicio de sesión, instalación y emparejamiento tienen límite de frecuencia por dirección del cliente (por /64 en IPv6). Detrás de un proxy inverso, defina `RELAIS_TRUSTED_PROXIES`; si no, todos los clientes comparten el contador del proxy.
- La caja solo abre conexiones salientes; los agentes se autentican con un token propio de cada caja, emitido al emparejarse.

Para informar de una vulnerabilidad, consulte [`SECURITY.md`](SECURITY.md). Por favor, no abra una incidencia pública.

## Desarrollo

```sh
make test    # go vet y go test
make build   # bin/relais-hub
make image   # imagen Docker etiquetada con la versión del hub
make agent   # binarios del agente y SHA256SUMS en bin/
```

`make` pasa por `scripts/go`, que limita la máquina a dos compilaciones simultáneas. Go 1.27 o posterior.

## Hoja de ruta

Próximamente en la 0.2, aún no disponible:

- PIN de técnico personales (uno por usuario, en lugar del PIN único de los ajustes de la caja)
- Túnel WireGuard entre la caja y el hub, servido por el propio hub
- Autenticación de dos factores (TOTP, passkeys, códigos de respaldo)
- Invitaciones por correo y notificaciones (correo, Discord, Slack, JSON firmado)
- Interfaz en francés, inglés y español
- Archivos de la biblioteca enviados a una caja y servidos al equipo por TFTP y HTTP
- Fuentes de scripts y configuraciones (repositorios Git, incluido un catálogo oficial)
- Copia de seguridad y restauración del hub

Más adelante: ejecución de scripts en la caja y shell de la caja.

## Licencia

MIT, véase [`LICENSE`](LICENSE).
