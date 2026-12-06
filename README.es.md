<p align="center"><a href="README.md">English</a> · <a href="README.fr.md">Français</a> · <b>Español</b></p>

# Relais

**Un hub autoalojado y un pequeño agente para una caja Debian, que permiten a un técnico a distancia llegar a los equipos de un sitio del cliente (consola serie, SSH/Telnet, red) mediante una caja instalada in situ.**

Una caja Relais se instala in situ, por cualquier persona, y se conecta a la red del cliente y a los puertos de consola serie de sus conmutadores y routers. Llama a su hub. Desde un navegador, sus técnicos trabajan a distancia: abren esas consolas, guardan un registro de cada sesión y comparten los archivos y scripts necesarios — sin VPN hacia la red del cliente y sin abrir ningún puerto entrante en ella.

---

## Funcionamiento

Relais consta de dos piezas:

| | Función |
|---|---|
| **El hub** (`relais-hub`) | Un contenedor Docker en un servidor que usted controla. Interfaz web, cuentas, sitios, biblioteca de archivos, catálogo de scripts, grabaciones de sesiones. Todo lo que almacena se cifra con una clave maestra que usted proporciona. |
| **El agente** (`relais-agent`) | Un paquete Debian (arm64, armhf, amd64) en la caja. Se empareja una vez con el hub, mantiene después un túnel WireGuard saliente hacia él, retransmite las consolas serie USB conectadas a ella y sirve a los equipos los archivos preparados. In situ, ofrece una Wi‑Fi de gestión, una página web local y un menú SSH. |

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
  │  (caja Debian)   │──── Ethernet  ──► red del cliente
  └──────────────────┘
```

El protocolo entre el agente y el hub se describe en [`docs/protocole-agent.md`](docs/protocole-agent.md) (en francés).

## Funcionalidades

Lo que se entrega hoy (hub 1.0.0, agente 1.0.0). El hub es un punto de acceso para el mantenimiento a distancia a través de una caja: no guarda ningún inventario del material del cliente. La interfaz tiene cinco secciones (Equipos, Sitios, Scripts, Biblioteca, Actividad), más Ajustes y Mi cuenta.

### Hub

| Ámbito | Descripción |
|---|---|
| **Cajas** | Lista de cajas con estado en línea, sitio, consolas, lado cliente y versión del agente, filtros (en línea, fuera de línea, por actualizar) y filtro por sitio, panel lateral; ficha por caja en pestañas Resumen, Terminal, Scripts, Herramientas, Red e Historial, con el estado del túnel y una comprobación «lista para enviar» que indica lo que falta; revocación de una caja |
| **Emparejamiento** | Código de un solo uso creado en el hub (válido 24 h); la caja recibe su dirección de túnel y su configuración WireGuard |
| **Túnel WireGuard** | Servido dentro del proceso del hub (un puerto UDP publicado, sin privilegios, sin módulo del núcleo en el anfitrión). Red del túnel propuesta sin solaparse con las del anfitrión, modificable después con renumeración de las cajas una a una. Si el UDP está bloqueado, la caja pasa por la URL pública y reintenta el túnel cada 5 minutos |
| **Terminal** | Un terminal por caja, en el navegador, sobre una consola serie, la shell de la caja o una dirección SSH declarada. Identificadores de puerto estables (`console1`…) que siguen al adaptador, no a la toma USB; velocidad detectada por la caja; nombre de host leído en el prompt del equipo, renombrable, nunca sobrescrito. SSH desde el hub a través de la caja (agente 0.7.0): clave de host retenida en el primer uso, clave cambiada rechazada hasta que un admin la acepte, algoritmos antiguos de equipos de red viejos tolerados como último recurso y registrados. Desde el terminal: Guardar la configuración, Actualizar el IOS, Ejecutar un script. Abrir un terminal pide un segundo factor reciente. Ver [`docs/en/box-usage.md`](docs/en/box-usage.md) |
| **Trabajo a distancia** | Shell de la caja en el navegador (cuenta dedicada `relais-shell`), salto `ssh -J` a través del hub (puerto 2222), herramientas lanzadas desde la ficha de la caja (ping, traceroute, DNS, escaneo, captura; capturas guardadas cifradas). Todo funciona también por el enlace de respaldo HTTPS. Shell y salto se cierran en cuanto se pierde un permiso |
| **Grabación de sesiones** | Cada sesión de consola se graba, se cifra, se lista y se puede reproducir en el navegador, incluidas las sesiones abiertas en la propia caja |
| **Perfiles de red** | Plantillas por sitio y perfiles propios de una caja: varias direcciones por interfaz, VLAN, rutas, puerta de enlace, DNS, MTU, velocidad y dúplex. Activación desde el hub con vuelta atrás automática; perfil previsto para la llegada al sitio |
| **Ajustes de las cajas** | Zona horaria, NTP, DNS de respaldo, Wi‑Fi de gestión, SSH con contraseña y acceso a la página web local desde la red del cliente; enviados a las cajas y aplicados en ellas, con el estado de aplicación por caja. Nueva contraseña Wi‑Fi para todo el parque con un clic |
| **Autenticación de dos factores** | Obligatoria para todas las cuentas: aplicaciones TOTP y passkeys (varias por cuenta), códigos de respaldo, inicio de sesión solo con passkey. Revalidación cada 15 minutos, por pestaña, antes de un terminal y de las acciones sensibles. Restablecimiento por un admin o con `relais-hub reset-2fa` |
| **Cuentas e invitaciones** | Roles `admin` y `technicien`; nuevos usuarios invitados mediante un enlace de un solo uso (72 h), enviado por correo en el idioma del admin que invita; cada uno elige su idioma en Mi cuenta |
| **Claves SSH** | Claves públicas en Mi cuenta, distribuidas a las cajas de los sitios que el usuario ve; retiradas en menos de un minuto cuando pierde el acceso |
| **Sitios y permisos** | Cajas agrupadas por sitio del cliente; ficha del sitio en pestañas Resumen, Archivos, Perfiles de red, Credenciales y Acceso. Un sitio por defecto, creado en la instalación, recibe las cajas que aún no están en un cliente: renombrable, nunca eliminado. Cuentas de técnico limitadas a algunos sitios, directamente o mediante grupos de sitios, o abiertas a todos; un permiso perdido cierra al instante terminales y saltos |
| **Identificador y PIN de los técnicos** | Cada técnico tiene un identificador corto y un PIN personal de 8 a 12 cifras (sorteado al azar con 8, o elegido); las cajas reciben la lista de técnicos autorizados en su sitio |
| **Notificaciones** | Correo SMTP y webhooks (dos formatos de mensajería, o JSON firmado con HMAC), con botón de prueba, cola persistente y reintentos; cada usuario elige sus eventos, entre ellos la vuelta atrás de un perfil de red y una conexión SSH a una caja |
| **Biblioteca de archivos** | Carpetas y archivos (firmwares, imágenes…), cifrados en reposo, procesados en flujo al subirlos, arrastrar y soltar. Los archivos de cada sitio viven en su ficha (pestaña Archivos), aislados: la biblioteca no muestra ninguna carpeta de sitio, y un archivo de un sitio solo va a una caja de ese sitio |
| **Archivos hacia los equipos** | Un archivo de la biblioteca se prepara en una caja durante un tiempo elegido; la caja lo descarga por el túnel, verifica SHA-512 y MD5, y lo sirve a los equipos por TFTP (puerto 69; depósitos de los equipos aceptados solo durante una acción que los espera) y HTTP (puerto 8069, solo lectura) |
| **Fuentes de scripts y configuraciones** | Repositorios GitHub públicos o privados (token de solo lectura) y archivos `tar.gz` por HTTPS, sincronizados a petición y periódicamente; mostrados en solo lectura en el catálogo de scripts y en Scripts › Archivos, con «Copiar a mi biblioteca». La fuente oficial de Relais está declarada por defecto |
| **Catálogo de scripts** | Importación de scripts con manifiesto, versionados y almacenados cifrados; firmados en Ed25519 por una clave de publicación (cifrada en el hub, frase de contraseña en cada publicación, o sin conexión con `relais-sign`), y luego publicados en todo el parque o en una selección de cajas |
| **Ejecuciones** | Lanzamiento de un script en una caja mediante un formulario generado a partir de su manifiesto; seguimiento en directo por etapas, salida guardada con los secretos enmascarados, cancelación, historial; resultados guardados en la biblioteca o en la carpeta del sitio |
| **Almacén de credenciales** | Credenciales de los equipos, solo por sitio, gestionadas por los admins en la ficha del sitio; cifradas, elegidas al lanzar, enviadas a la caja solo en memoria. Quien ve el sitio puede mostrar los valores a petición (con elevación, registrado, ocultos de nuevo a los 30 s); nunca están en una página. Una credencial del almacén solo va hacia una conexión declarada |
| **Conexiones** | Consolas de una caja y direcciones SSH declaradas por un admin (solo IPv4 privada), con el nombre de host leído en el prompt y un nombre elegido; únicos destinos de una credencial del almacén |
| **Configuraciones guardadas** | Archivos con el nombre de host y la fecha (`sw-01_2026-12-05_1430.cfg`, running y startup) en los Archivos del sitio, carpeta «Configurations»; sensibles: descarga, envío a una caja, subida y traslado piden una confirmación de identidad y quedan registrados |
| **Operaciones preparadas** | Actualización de IOS asistida sobre una conexión, preparada por un técnico y lanzada por el cliente con un botón en la caja, las credenciales solo salen al lanzarla; compatibilidad y espacio comprobados por el script en el equipo al lanzarla. Requieren el agente 0.6.0: un agente más antiguo se marca «por actualizar» |
| **Actualización del agente** | Versión elegida entre las Releases publicadas, o paquete subido, verificada y luego firmada; despliegue progresivo (`auto`) o caja por caja (`manuel`). Un agente anterior a 0.5.0 queda excluido y señalado en su ficha |
| **Copia de seguridad y restauración** | Archivo ZIP completo y autónomo del hub (base, biblioteca, grabaciones, fuentes), programado por ritmo, hora, día o expresión cron (nombres y alias admitidos) en la zona horaria del hub, 7 archivos conservados por defecto, nombres de archivo en UTC; descargable (sellado con AES-256 opcional), `relais-hub backup`, `backups` y `restore`; la clave maestra nunca está dentro |
| **Idiomas** | Interfaz en francés, inglés y español, elegida en Mi cuenta; antes de iniciar sesión, el idioma del navegador |
| **Registro de auditoría** | En Actividad, con las grabaciones de sesiones: inicios de sesión, emparejamientos, modo técnico, conexiones SSH a las cajas, descargas de archivos sensibles, cambios de perfiles y de ajustes, acciones de administración |

### Caja

| Ámbito | Descripción |
|---|---|
| **Paquete e instalación** | Paquete Debian `relais-agent` (arm64, armhf, amd64) e `install.sh`: paquete del repositorio APT firmado, ajustes locales antes de la vinculación, secretos generados una vez, emparejamiento. Solo actualizaciones de seguridad de Debian, aplicadas automáticamente |
| **Ajustes del sistema aplicados** | Cortafuegos (`nftables`), SSH con contraseña, zona horaria y NTP, aplicados por un ayudante root de un solo uso que vuelve a validar cada petición; el agente no es root |
| **Wi‑Fi de gestión** | Punto de acceso WPA2 en `wlan0` (`10.42.0.1`, DHCP para los clientes); Wi‑Fi propia de la caja antes de la vinculación, la del hub después (entonces de solo lectura en la caja). Desactivable desde el hub, para todo el parque o una sola caja; vuelve si la caja es revocada. Nada se reenvía de la Wi‑Fi a la red del cliente |
| **Página web local** | Pensada para el móvil. Por HTTP en la Wi‑Fi de gestión, por HTTPS en la red del cliente (huella del certificado impresa en la etiqueta). Modo cliente: indicadores, perfiles preparados; modo técnico: identificador y PIN verificados en la caja |
| **Menú SSH** | Cuenta `tech`, acceso con las claves distribuidas por el hub; menú Red, Consola, Archivos, Captura, Escaneo, Hub y Shell; `scp`/`sftp` pasan; nunca encierra al usuario |
| **Perfiles de red en la caja** | Editados y activados desde la página web o el menú, traducidos a conexiones NetworkManager; vuelta al perfil anterior tras 90 s sin enlace ni puerta de enlace, incluso tras un reinicio |
| **Consola compartida** | Una consola por puerto, compartida entre el hub, la página web y el menú, con un solo titular del teclado; sesiones locales grabadas y enviadas al hub |
| **Herramientas locales** | Captura (`dumpcap`), escaneo (`nmap`, tres perfiles), ping, traceroute, DNS, con duración, tamaño y destinos acotados; vecinos CDP/LLDP escuchados en eth0 |
| **Archivos** | Carpeta de intercambio de los técnicos (página web, `scp`), depósitos TFTP de los equipos, capturas |
| **Operaciones y depósitos TFTP** | Operación preparada en el hub, iniciada in situ; mientras dura, la caja no acepta ninguna otra acción. Los archivos que los equipos escriben por TFTP durante una acción que los espera suben al hub, y se conservan mientras no esté accesible; fuera de una acción, la escritura TFTP se rechaza |
| **Etiqueta** | PDF imprimible: nombre de la caja, nombre y contraseña de la Wi‑Fi, código QR de la Wi‑Fi, dirección, huella del certificado |
| **Revocación** | Una caja revocada renombra su identidad y los datos del hub (no se borra nada), vuelve a sus ajustes de instalación y se puede emparejar de nuevo desde la página web, el menú o la línea de comandos |
| **Scripts** | Scripts firmados verificados con la clave de confianza de la caja (primera clave recibida, luego rotación firmada o aceptada in situ); ejecutados con la cuenta `relais-script`, sin root ni acceso directo al puerto serie; biblioteca de ayuda en shell y Python (consola, SSH, telnet, depósito de archivos); lanzamiento desde la página web o el menú SSH, también sin conexión; scripts locales sin firmar para los técnicos |
| **Actualización del agente** | Paquete recibido del hub, firma verificada de nuevo como root, instalación y vuelta automática a la versión anterior si la nueva no arranca |

Documentación completa, en inglés y en francés: [`docs/en/index.md`](docs/en/index.md). La caja in situ: [`docs/en/box-usage.md`](docs/en/box-usage.md).

## Instalación

### Hub (Docker)

Requisitos: Docker con Compose v2, un nombre de dominio servido por HTTPS mediante un proxy inverso que alcance el puerto 8470 del contenedor, y un puerto UDP (51820) abierto hacia el anfitrión para el túnel.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.0.0/.env.example
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# editar .env: RELAIS_PUBLIC_URL, RELAIS_WG_ENDPOINT, RELAIS_AGENT_URL
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Abra después `https://relais.example.com/setup`, pegue el token de instalación y siga el asistente: primer administrador, segundo factor, red del túnel, Wi-Fi de gestión. La imagen `ghcr.io/ops-lorva/relais-hub` es pública.

**Guarde la clave maestra fuera del servidor.** Sin ella, la biblioteca, las grabaciones, los scripts y los secretos de los ajustes ya no se pueden leer.

Procedimiento completo, proxy inverso, copias de seguridad, restauración, actualizaciones: [`docs/en/hub-install.md`](docs/en/hub-install.md) (en inglés).

### Agente (en la caja)

En una caja Debian 13 o Raspberry Pi OS 13, como root, con un código de emparejamiento creado en el hub (Cajas, Añadir):

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.0.0/deploy/install.sh \
  | sudo sh -s -- --version 1.0.0 --hub https://relais.example.com --code XXXX-XXXX
```

El script añade el repositorio APT firmado de Relais (`https://ops-lorva.github.io/relais/apt/`, suite `stable`; la clave de firma se comprueba con una huella fijada en el script) e instala desde él el paquete `relais-agent` con sus dependencias (NetworkManager, nftables, wireguard-tools, tshark, nmap, OpenSSH…). Pregunta el nombre de host, la zona horaria, el SSH con contraseña y el acceso a la página web desde la red del cliente, genera la Wi‑Fi de gestión y la contraseña de `tech`, escribe el certificado y la etiqueta (`/root/relais-etiquette.pdf`), empareja la caja e inicia el servicio. Las contraseñas de la Wi‑Fi y de `tech` solo se muestran una vez, al final: anótelas. Volver a ejecutarlo actualiza; una instalación del agente 0.2 se retoma sin perder su emparejamiento. Para que el código no aparezca en `ps`, páselo en `RELAIS_PAIRING_CODE` en lugar de `--code`. Opciones no interactivas, resolución de problemas: [`docs/en/box-install.md`](docs/en/box-install.md) (en inglés).

## Configuración

El hub lee su configuración del entorno (`.env` con Docker Compose).

| Variable | Por defecto | Descripción |
|---|---|---|
| `RELAIS_MASTER_KEY` | — | Clave maestra, 32 bytes en base64. Obligatoria, salvo si se define `RELAIS_MASTER_KEY_FILE` |
| `RELAIS_MASTER_KEY_FILE` | — | Archivo que contiene la clave maestra (secreto Docker). No definir ambas |
| `RELAIS_PUBLIC_URL` | esquema y host de `RELAIS_AGENT_URL` si es `https` | URL pública del hub. Obligatoria detrás de un proxy: los enlaces de invitación y de las notificaciones y el comando de emparejamiento de los equipos dependen de ella |
| `RELAIS_WEBAUTHN_RP_ID` | host de `RELAIS_PUBLIC_URL` | Identificador de las passkeys (nombre de dominio). Vacío: passkeys desactivadas |
| `RELAIS_WG_ENDPOINT` | vacío | `host:puerto` UDP público del túnel, tal como lo alcanzan las cajas (DNS directo, sin proxy HTTP ni CDN). Vacío: túnel desactivado, las cajas usan `RELAIS_AGENT_URL` |
| `RELAIS_WG_PORT` | `51820` | Puerto UDP del túnel dentro del contenedor |
| `RELAIS_HOST_NETWORKS` | vacío | Redes del anfitrión (CIDR, separadas por comas), para que la red de túnel propuesta no se solape con ellas |
| `RELAIS_AGENT_URL` | `http://relais-hub:8444/agent/v1` | URL de respaldo entregada a las cajas, cuando el túnel no se establece; detrás de un proxy, `https://<hub>/agent/v1`. Las cajas nunca prueban una URL de respaldo en `http://` salvo emparejadas con `--insecure-http` (bancos de pruebas) |
| `RELAIS_TRUSTED_PROXIES` | vacío | CIDR o direcciones de los proxies inversos de confianza, separados por comas. `X-Forwarded-For` solo se lee si viene de ellos, tomando la dirección más a la derecha que no sea un proxy de confianza. Vacío: la cabecera se ignora |
| `RELAIS_AGENT_APT_URL` | `https://ops-lorva.github.io/relais/apt` | Repositorio APT HTTPS cuyo índice firmado (`InRelease`, luego `Packages`) autentica los paquetes del agente obtenidos de las Releases de GitHub. Cambiarlo solo para publicar sus propios paquetes del agente |
| `RELAIS_AGENT_APT_KEY_FILE` | clave oficial, integrada | Archivo con la clave pública armada de ese repositorio |
| `RELAIS_COOKIE_SECURE` | `true` | Cookies de sesión solo por HTTPS. `false` únicamente para una prueba en HTTP |
| `RELAIS_LISTEN` | `:8470` | Escucha de la interfaz web y de la API de emparejamiento |
| `RELAIS_AGENT_LISTEN` | `:8444` | Escucha de los agentes, dentro del túnel; nunca se publica |
| `RELAIS_DATA_DIR` | `/data` | Carpeta de datos (base de datos, archivos cifrados) |
| `RELAIS_BACKUP_DIR` | `/backup` | Archivos de copia de seguridad (volumen propio); la clave maestra nunca está en ellos. Restauración con `relais-hub restore`, ver [`docs/en/hub-install.md`](docs/en/hub-install.md) |
| `RELAIS_MAX_UPLOAD` | `4294967296` | Tamaño máximo de una subida a la biblioteca, en bytes |
| `TZ` | `Europe/Paris` | Zona horaria de los registros del contenedor. Las horas mostradas siguen la zona horaria del hub, ajustada en Ajustes › Equipos (`Europe/Paris` por defecto) |

En la caja, el agente lee `RELAIS_AGENT_STATE_DIR` (la unidad systemd fija `/var/lib/relais`): donde guarda su identidad, la configuración del túnel, la lista de técnicos, las claves SSH, los perfiles, los archivos preparados y los ajustes recibidos. Los valores fijados por `install.sh` antes de la vinculación están en `/etc/relais/installation.json`.

## Versiones

El hub y el agente se publican por separado, cada uno con su tag:

| Tag | Publica |
|---|---|
| `hub-X.Y.Z` | Imagen Docker `ghcr.io/ops-lorva/relais-hub:X.Y.Z` |
| `agent-X.Y.Z` | Binarios del agente, paquetes `relais-agent_X.Y.Z_<arch>.deb` y `SHA256SUMS` en la Release de GitHub |

La versión que muestran `relais-hub version` y `relais-agent version` procede del tag, inyectada en la compilación (`-ldflags`). No hay imagen `latest`: fije la versión en `docker-compose.yml`.

## Seguridad

- Todos los datos almacenados por el hub (biblioteca, grabaciones, scripts, secretos de los ajustes) se cifran con la clave maestra.
- Las contraseñas se derivan con argon2id; las verificaciones simultáneas están limitadas para acotar la memoria.
- La autenticación de dos factores es obligatoria; abrir un terminal, descargar una copia de seguridad y las demás acciones sensibles piden un segundo factor reciente. El token de confirmación de identidad viaja en una cabecera o un campo de formulario, nunca en la dirección. Las configuraciones guardadas son archivos sensibles: descargarlas, enviarlas, subirlas o moverlas pide esa confirmación y queda registrado.
- Los PIN de técnico (8 a 12 cifras) nunca se guardan en claro: cada caja recibe un verificador que solo vale para ella, y limita los intentos por identificador y por puesto.
- Inicio de sesión, instalación y emparejamiento tienen límite de frecuencia por dirección del cliente (por /64 en IPv6). Detrás de un proxy inverso, defina `RELAIS_TRUSTED_PROXIES`; si no, todos los clientes comparten el contador del proxy.
- En la caja, el cortafuegos acepta todo desde la Wi‑Fi de gestión, solo SSH, TFTP, el HTTP de archivos y (si el ajuste lo abre) la página web desde las direcciones privadas de la red del cliente, nada desde una dirección pública, y nunca reenvía entre interfaces.
- Las conexiones SSH a una caja usan la cuenta compartida `tech` y se notifican al hub de forma anónima, como «tech (SSH)»; solo el modo técnico (identificador y PIN) nombra a la persona.
- La caja solo abre conexiones salientes; los agentes se autentican con un token propio de cada caja, emitido al emparejarse, y por el túnel el hub comprueba además que la dirección de origen es la de esa caja. Una caja revocada pierde al instante su token y su par WireGuard.

Quien tiene una cuenta de administrador del hub tiene las cajas como root: el modelo de confianza, lo que protege cada mecanismo y lo que no, está en [`docs/en/security.md`](docs/en/security.md) (en inglés). Para informar de una vulnerabilidad, consulte [`SECURITY.md`](SECURITY.md). Por favor, no abra una incidencia pública.

## Desarrollo

```sh
make test    # go vet y go test
make build   # bin/relais-hub
make image   # imagen Docker etiquetada con la versión del hub
make agent   # binarios del agente y SHA256SUMS en bin/
```

`make` pasa por `scripts/go`, que limita la máquina a dos compilaciones simultáneas. Go 1.27 o posterior.

## Hoja de ruta

Hitos:

1. **Trabajo a distancia** (entregado en 0.4.0): shell de la caja y herramientas locales lanzadas desde el hub, salto SSH a través del hub hasta la caja, terminales cerrados al perder un permiso.
2. **Ejecución de scripts** (entregado en 0.5.0): scripts firmados ejecutados en la caja desde el hub, la página web o el menú, formularios generados, almacén de credenciales, elección del destino del informe (biblioteca o carpeta del sitio), actualización del agente dirigida por el hub. Documentación: [`docs/en/scripts.md`](docs/en/scripts.md) y [`docs/en/signing.md`](docs/en/signing.md) (en inglés).
3. **Equipos e IOS** (entregado en 0.6.0): equipos identificados por número de serie, historial y comparación de configuraciones, operaciones preparadas, actualización de IOS asistida.
4. **Vuelta al acceso** (entregado en 0.7.0): sin inventario del material del cliente, configuraciones guardadas como archivos del sitio, acciones de mantenimiento desde el terminal, terminal SSH hacia una dirección declarada, credenciales por sitio, grupos de sitios, copias del hub programadas, nueva navegación.
5. **v1** (entregado en 1.0.0): documentación pública, auditoría de seguridad, catálogo oficial publicado.

## Licencia

MIT, véase [`LICENSE`](LICENSE).
