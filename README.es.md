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
| **El agente** (`relais-agent`) | Un binario Linux estático (arm64, armv7, amd64) en la caja. Se empareja una vez con el hub, mantiene después un túnel WireGuard saliente hacia él, retransmite las consolas serie USB conectadas a ella y sirve a los equipos los archivos preparados. |

**Siempre es la caja la que llama al hub, nunca al revés.** No se abre nada en entrada en la red del cliente.

```
   Técnico (navegador)
          │  HTTPS
          ▼
  ┌──────────────────┐      proxy inverso (TLS)
  │    relais-hub    │◄──── :8470  interfaz web, /api/v1/pairing, /agent/v1
  │  (Docker, SQLite,│
  │  datos cifrados, │◄──── :51820/udp  WireGuard, servido por el proceso del hub
  │  WireGuard)      │
  └──────────────────┘
          ▲
          │  túnel WireGuard abierto por la caja (solo saliente);
          │  WebSocket por la URL pública como respaldo
  ┌───────┴──────────┐   sitio del cliente
  │   relais-agent   │──── serie USB ──► puertos de consola conmutador / router
  │  (Raspberry Pi)  │──── Ethernet  ──► red del cliente
  └──────────────────┘
```

El protocolo entre el agente y el hub se describe en [`docs/protocole-agent.md`](docs/protocole-agent.md) (en francés).

## Funcionalidades

Lo que se entrega hoy (hub 0.2, agente 0.2):

| Ámbito | Descripción |
|---|---|
| **Parque** | Lista de cajas con estado en línea, sitio, direcciones detectadas, puerta de enlace y perfil de red; ficha por caja con el estado del túnel; revocación de una caja |
| **Emparejamiento** | Código de un solo uso creado en el hub (válido 24 h); la caja recibe su dirección de túnel y su configuración WireGuard |
| **Túnel WireGuard** | Servido dentro del proceso del hub (un puerto UDP publicado, sin privilegios, sin módulo del núcleo en el anfitrión). Red del túnel propuesta sin solaparse con las del anfitrión, modificable después con renumeración de las cajas una a una. Si el UDP está bloqueado, la caja pasa por la URL pública y reintenta el túnel cada 5 minutos |
| **Consolas serie en el navegador** | Terminal (xterm.js) en cualquier adaptador serie USB de una caja; identificadores de puerto estables (`console1`…) que siguen al adaptador, no a la toma USB; 9600 baudios 8N1. Abrir un terminal pide un segundo factor reciente |
| **Grabación de sesiones** | Cada sesión de consola se graba, se cifra, se lista y se puede reproducir en el navegador |
| **Autenticación de dos factores** | Obligatoria para todas las cuentas: aplicaciones TOTP y passkeys (varias por cuenta), códigos de respaldo, inicio de sesión solo con passkey. Revalidación cada 15 minutos, por pestaña, antes de un terminal y de las acciones sensibles. Restablecimiento por un admin o con `relais-hub reset-2fa` |
| **Cuentas e invitaciones** | Roles `admin` y `technicien`; nuevos usuarios invitados con un enlace de un solo uso (72 h), enviado por correo; claves SSH públicas e idioma en el perfil |
| **Sitios y permisos** | Cajas agrupadas por sitio del cliente; cuentas de técnico limitadas a algunos sitios, o a todos |
| **Modo técnico en la caja** | Cada técnico tiene un identificador corto y un PIN personal (sorteado al azar, o elegido). Las cajas reciben la lista de técnicos autorizados en su sitio; en la caja, `relais-agent technicien` verifica el PIN localmente, con límite de intentos, y el hub registra quién entró |
| **Notificaciones** | Correo SMTP y webhooks (Discord, Slack, JSON firmado con HMAC), con botón de prueba, cola persistente y reintentos; cada usuario elige sus eventos |
| **Biblioteca de archivos** | Carpetas y archivos (firmwares, configuraciones…), cifrados en reposo, procesados en flujo al subir |
| **Archivos hacia los equipos** | Un archivo de la biblioteca se prepara en una caja durante un tiempo elegido; la caja lo descarga por el túnel, verifica SHA-512 y MD5, y lo sirve a los equipos por TFTP (puerto 69, con una carpeta de depósito) y HTTP (puerto 8069, solo lectura) |
| **Fuentes de scripts y configuraciones** | Repositorios GitHub públicos o privados (token de solo lectura) y archivos `tar.gz` por HTTPS, sincronizados a petición y periódicamente; mostrados en solo lectura en el catálogo de scripts y la biblioteca, con «Copiar a mi biblioteca». La fuente oficial de Relais está declarada por defecto |
| **Catálogo de scripts** | Importación de scripts con manifiesto, versionados y almacenados cifrados (solo catálogo: la ejecución aún no se entrega) |
| **Ajustes de las cajas** | Zona horaria, NTP, DNS de respaldo y Wi-Fi de gestión, versionados y enviados a las cajas conectadas (guardados en la caja, aún no aplicados) |
| **Copia de seguridad y restauración** | Archivo ZIP completo y autónomo del hub (base de datos, biblioteca, grabaciones, fuentes), programado con retención, descargable (sellado con AES-256 si se desea), `relais-hub backup`, `backups` y `restore`; la clave maestra nunca está en él |
| **Idiomas** | Interfaz en francés, inglés y español, elegida en el perfil; antes de iniciar sesión, el idioma del navegador |
| **Registro de auditoría** | Inicios de sesión, emparejamientos, modo técnico, cambios de ajustes y acciones de administración |

## Instalación

### Hub (Docker)

Requisitos: Docker con Compose v2, un nombre de dominio servido por HTTPS mediante un proxy inverso (Traefik, Caddy, nginx…) que alcance el puerto 8470 del contenedor, y un puerto UDP (51820) abierto hacia el anfitrión para el túnel.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.2.0/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-0.2.0/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# editar .env: RELAIS_PUBLIC_URL, RELAIS_WG_ENDPOINT, RELAIS_AGENT_URL
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Abra después `https://relais.example.com/setup`, pegue el token de instalación y siga el asistente: primer administrador, segundo factor, red del túnel, Wi-Fi de gestión. La imagen `ghcr.io/ops-lorva/relais-hub` es pública.

**Guarde la clave maestra fuera del servidor.** Sin ella, la biblioteca, las grabaciones, los scripts y los secretos de los ajustes ya no se pueden leer.

Procedimiento completo, proxy inverso, actualización desde la 0.1, copias de seguridad: [`INSTALL.md`](INSTALL.md) (en francés).

### Agente (en la caja)

En la caja, como root, con un código de emparejamiento creado en el hub (Cajas, Añadir):

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-0.2.0/deploy/install.sh \
  | sudo sh -s -- --version 0.2.0 --hub https://relais.example.com --code XXXX-XXXX
```

El script descarga el agente de la Release `agent-0.2.0`, lo verifica con `SHA256SUMS`, instala `wireguard-tools` y carga el módulo `wireguard`, crea el usuario `relais` y la unidad systemd, empareja la caja e inicia el servicio. Volver a ejecutarlo actualiza el agente. Para que el código no aparezca en `ps`, páselo en `RELAIS_PAIRING_CODE` en lugar de `--code`. Opciones e instalación manual: [`docs/agent-installation.md`](docs/agent-installation.md) (en francés).

## Configuración

El hub lee su configuración del entorno (`.env` con Docker Compose).

| Variable | Por defecto | Descripción |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | Clave maestra, 32 bytes en base64. Obligatoria, salvo si se define `RELAIS_MASTER_KEY_FILE` |
| `RELAIS_MASTER_KEY_FILE` | — | Archivo que contiene la clave maestra (secreto Docker). No definir ambas |
| `RELAIS_PUBLIC_URL` | esquema y host de `RELAIS_AGENT_URL` si es `https` | URL pública del hub. Obligatoria detrás de un proxy: los enlaces de invitación y de las notificaciones dependen de ella |
| `RELAIS_WEBAUTHN_RP_ID` | host de `RELAIS_PUBLIC_URL` | Identificador de las passkeys (nombre de dominio). Vacío: passkeys desactivadas |
| `RELAIS_WG_ENDPOINT` | vacío | `host:puerto` UDP público del túnel, tal como lo alcanzan las cajas (DNS directo, sin proxy HTTP ni CDN). Vacío: túnel desactivado, las cajas usan `RELAIS_AGENT_URL` |
| `RELAIS_WG_PORT` | `51820` | Puerto UDP del túnel dentro del contenedor |
| `RELAIS_HOST_NETWORKS` | vacío | Redes del anfitrión (CIDR, separadas por comas), para que la red de túnel propuesta no se solape con ellas |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | URL de respaldo entregada a las cajas, cuando el túnel no se establece; detrás de un proxy, `https://<hub>/agent/v1` |
| `RELAIS_TRUSTED_PROXIES` | vacío | CIDR o direcciones de los proxies inversos de confianza, separados por comas. `X-Forwarded-For` solo se lee si viene de ellos, tomando la dirección más a la derecha que no sea un proxy de confianza. Vacío: la cabecera se ignora |
| `RELAIS_COOKIE_SECURE` | `true` | Cookies de sesión solo por HTTPS. `false` únicamente para una prueba en HTTP |
| `RELAIS_LISTEN` | `:8470` | Escucha de la interfaz web y de la API de emparejamiento |
| `RELAIS_AGENT_LISTEN` | `:8444` | Escucha de los agentes, dentro del túnel; nunca se publica |
| `RELAIS_DATA_DIR` | `/data` | Carpeta de datos (base de datos, archivos cifrados) |
| `RELAIS_BACKUP_DIR` | `/backup` | Archivos de copia de seguridad (volumen propio); la clave maestra nunca está en ellos. Restauración con `relais-hub restore`, ver [`INSTALL.md`](INSTALL.md) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | Tamaño máximo de una subida a la biblioteca, en bytes |
| `TZ` | `Europe/Paris` | Zona horaria para mostrar las horas |

En la caja, el agente lee `RELAIS_AGENT_STATE_DIR` (la unidad systemd fija `/var/lib/relais`): donde guarda su identidad, la configuración del túnel, la lista de técnicos, los archivos preparados y los ajustes recibidos.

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
- La autenticación de dos factores es obligatoria; abrir un terminal, descargar una copia de seguridad y las demás acciones sensibles piden un segundo factor reciente.
- Los PIN de técnico nunca se guardan en claro: las cajas solo reciben una huella argon2id con sal por usuario, y limitan los intentos por identificador y por caja.
- Inicio de sesión, instalación y emparejamiento tienen límite de frecuencia por dirección del cliente (por /64 en IPv6). Detrás de un proxy inverso, defina `RELAIS_TRUSTED_PROXIES`; si no, todos los clientes comparten el contador del proxy.
- La caja solo abre conexiones salientes; los agentes se autentican con un token propio de cada caja, emitido al emparejarse, y por el túnel el hub comprueba además que la dirección de origen es la de esa caja. Una caja revocada pierde al instante su token y su par WireGuard.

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

Aún no disponible:

- Ejecución de scripts desde el hub (formularios, biblioteca de ayuda en la caja); los scripts solo se catalogan
- Página web local y menú SSH de la caja (el modo técnico pasa por ahora por `relais-agent technicien`)
- Salto SSH a través del hub hasta la caja, y distribución de claves SSH
- Ajustes de las cajas aplicados en la caja (solo se guardan)
- Publicación del catálogo oficial de scripts y configuraciones
- Respaldo del túnel por TCP/443 (hoy, el respaldo es el WebSocket por la URL pública)

## Licencia

MIT, véase [`LICENSE`](LICENSE).
