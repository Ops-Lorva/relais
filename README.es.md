<p align="center"><a href="README.md">English</a> · <a href="README.fr.md">Français</a> · <b>Español</b></p>

# Relais

**Acceso remoto autoalojado a los equipos de red de sus clientes: consola serie, SSH y páginas web de los equipos, gracias a una pequeña caja instalada en el sitio, o a un agente lite en un servidor que ya está allí.**

Para proveedores de servicios informáticos y técnicos de red que atienden muchos sitios de clientes.

Relais es autoalojado y se compone de dos piezas: un **hub**, que usted instala en su servidor, y un **agente** en el sitio del cliente. El agente existe en dos formas: una **caja** (Raspberry Pi) que cualquiera puede conectar, o el **agente lite**, instalado en un servidor que el sitio ya tiene, cuando no se puede enviar una caja. Uno y otro llaman a su hub, y sus técnicos trabajan desde el navegador. Sin VPN hacia la red del cliente, nada que abrir en su lado.

<p align="center"><img src="docs/img/schema-es.svg" alt="Esquema: el técnico llega al hub por HTTPS; la caja, en el sitio del cliente, abre un túnel saliente hacia el hub y alcanza las consolas y la red del cliente." width="900"></p>

Siempre es el agente el que llama al hub, nunca al revés.

## Caja o agente lite

| | Caja | Agente lite |
|---|---|---|
| Funciona en | una Raspberry Pi dedicada | un servidor que ya tiene una función (amd64, arm64) |
| Enlace con el hub | túnel WireGuard, HTTPS de respaldo | solo HTTPS saliente |
| SSH y telnet hacia los equipos del sitio, shell, herramientas de red, vecinos | sí | sí |
| Interfaz web de los equipos | sí | sí, generada por el hub |
| Sondeo de la red para la documentación del sitio | sí | sí |
| Consola serie | sí | no |
| Scripts, servidor de archivos (TFTP/HTTP), perfiles de red, actualización automática | sí | no |
| Wi-Fi de gestión, página local, modos cliente y técnico | sí | no |
| Cambios en su host | es su propio sistema | ninguno: ningún puerto a la escucha, nada pedido a root |

En lo que sigue, «caja» designa también un servidor con el agente lite, dentro de estos límites.

## Capturas de pantalla

<table>
<tr><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/topology-dark.png"><img src="docs/img/screens/topology-light.png" alt="Topología de un sitio, racks por niveles" width="440"></picture><br><sub>La topología de un sitio, rack por rack</sub></td><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/terminal-dark.png"><img src="docs/img/screens/terminal-light.png" alt="Terminal en el navegador en una caja" width="440"></picture><br><sub>Terminal en el navegador, a través de la caja</sub></td></tr>
<tr><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/site-overview-dark.png"><img src="docs/img/screens/site-overview-light.png" alt="Vista general de un sitio" width="440"></picture><br><sub>Un sitio: redes, equipos, racks</sub></td><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/networks-dark.png"><img src="docs/img/screens/networks-light.png" alt="Plan de direcciones de una red" width="440"></picture><br><sub>Una red y su plan de direcciones</sub></td></tr>
<tr><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/rack-dark.png"><img src="docs/img/screens/rack-light.png" alt="Vista frontal de un rack" width="440"></picture><br><sub>Un rack, vista frontal</sub></td><td align="center" valign="top"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/screens/mcp-request-dark.png"><img src="docs/img/screens/mcp-request-light.png" alt="Orden solicitada por un asistente de IA, pendiente de aprobación" width="440"></picture><br><sub>Una orden solicitada por un asistente de IA, a la espera de una persona</sub></td></tr>
</table>

## Qué se hace con él

**Desde el hub, a distancia**

- **Terminal en el navegador**: consola serie, shell de la caja, SSH hacia una dirección del sitio. Las sesiones de consola se graban y se pueden reproducir.
- **Interfaz web de los equipos**: la página de un switch o cortafuegos del sitio, abierta en un navegador que corre en el hub, a través de la caja, y mostrada en el suyo. Sin VPN, y sin guardar nada en la caja.
- **Mantenimiento desde el terminal**: guardar la configuración, actualizar el IOS, ejecutar un script.
- **Scripts firmados**: un catálogo oficial ([`relais-library`](https://github.com/Ops-Lorva/relais-library)) y los suyos, ejecutados en la caja con un formulario generado y seguimiento en directo.
- **Herramientas de red**: ping, traceroute, DNS, escaneo, captura, lanzadas desde la ficha de la caja.
- **Sitios**: archivos y configuraciones guardadas del sitio, credenciales de los equipos (cifradas, consultables tras un segundo factor, cada consulta registrada), acceso por sitio o por grupo de sitios.
- **Documentación del sitio**: redes y Wi-Fi con su carga, direcciones reservadas, equipos y sus puertos con VLAN nativa y VLAN etiquetadas, enlaces entre puertos a través de los paneles de parcheo, vista de la topología, racks con vista frontal y fotos. Introducida a mano; un sondeo de la red desde la caja, a petición o programado cada noche, lista lo que ve, y usted elige lo que se convierte en ficha.
- **Cuentas de cliente**: invite a un cliente por correo desde la pestaña Acceso de un sitio. Lee la documentación y la topología de los sitios que se le conceden, y nada más: ni credenciales, ni cajas, ni archivos, ni sesiones, ni ajustes.
- **Servidor MCP para asistentes de IA**: una clave de API por usuario, que lleva sus derechos. El asistente lee la documentación del sitio y la escribe (redes, equipos, puertos y VLAN, enlaces, archivos), y ejecuta comandos en los equipos del sitio a través de la caja: los de solo lectura enseguida, los demás tras la aprobación de una persona en el hub, o directamente en modo Go activado por el propietario de la clave; reload, borrado y similares siempre esperan a una persona. Nunca obtiene el valor de una credencial. Vea (en inglés) [`docs/en/mcp.md`](docs/en/mcp.md).
- **Biblioteca**: sus documentos e imágenes, enviados a una caja con un clic.
- **Modelos de equipo**: siga una marca en los ajustes y sus modelos llegan con sus puertos, su altura en rack y sus imágenes frontal y trasera, desde la biblioteca comunitaria [NetBox Device Type Library](https://github.com/netbox-community/devicetype-library).
- **Parque**: perfiles de red, ajustes y actualizaciones de las cajas dirigidos desde el hub.
- **Salto SSH**: `ssh -J` por el hub hasta la caja, con sus claves.
- **Notificaciones** por correo o webhook: caja desconectada y de nuevo en línea, orden pendiente de aprobación, derechos modificados, copia de seguridad fallida, y más.
- **Copias de seguridad**: un archivo completo cada día, 7 conservados por defecto, cada uno releído después de escribirse.

**En el sitio, en la caja**

- **Wi-Fi de gestión y página web local**, pensada para el teléfono.
- **Modo cliente**: la persona presente sigue unos pasos e inicia una operación preparada (una actualización de IOS, por ejemplo) sin ver ninguna credencial.
- **Modo técnico**: usuario y PIN personales, verificados en la caja incluso sin hub; o, sin PIN, una llave de seguridad (YubiKey) registrada como passkey en el hub, conectada a la caja y tocada.
- **Menú SSH**: red, consola, archivos, scripts, captura, escaneo.

**Seguridad**

- Segundo factor obligatorio (TOTP o passkeys), pedido de nuevo antes de las acciones sensibles: revelar una credencial, añadir una clave SSH, cambiar derechos o los ajustes de copia de seguridad.
- Las contraseñas erróneas se ralentizan por cuenta; los límites sobreviven a un reinicio.
- Sus sesiones abiertas aparecen en su perfil y pueden cerrarse; una sesión inactiva termina al cabo de 2 horas, con sus terminales y pantallas web.
- Restablecer la contraseña o el segundo factor, o desactivar una cuenta, revoca sus claves SSH, sus claves de API y sus tokens de configuración SSH. Las claves de API pueden caducar.
- Contraseña olvidada: un enlace de un solo uso enviado por correo, válido una hora, cuando el SMTP y la URL pública están configurados.
- Grupos de derechos: usted decide lo que puede hacer cada cuenta, derecho por derecho.
- Registro de los inicios de sesión, los rechazos, las elevaciones y cada consulta de credencial, escrito también en JSON en la salida estándar para un recolector de registros externo.
- Datos del hub cifrados con una clave maestra que usted guarda; `relais-hub rotate-key` la cambia.
- El contenedor del hub se ejecuta sin capacidades, sobre una raíz de solo lectura; el navegador de las pantallas web no tiene red.
- Scripts y actualizaciones del agente verificados por firma.
- La caja no guarda ninguna contraseña de equipo.

El modelo de confianza, lo que protege cada mecanismo y lo que no (en inglés): [`docs/en/security.md`](docs/en/security.md).

## Instalación

### 1. El hub

Hace falta Docker con Compose v2, un nombre de dominio servido en HTTPS por un proxy inverso, el puerto UDP 51820 (túnel de las cajas) y el puerto TCP 2222 (salto SSH) abiertos.

```sh
mkdir relais && cd relais
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.33.10/docker-compose.yml
curl -fLO https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.33.10/.env.example
curl -fL --create-dirs -o deploy/hub/screen-seccomp.json https://raw.githubusercontent.com/Ops-Lorva/relais/hub-1.33.10/deploy/hub/screen-seccomp.json
cp .env.example .env && chmod 600 .env
echo "RELAIS_MASTER_KEY=$(openssl rand -base64 32)" >> .env
# editar .env: RELAIS_PUBLIC_URL y RELAIS_TRUSTED_PROXIES
# proxy en esta máquina: descomentar "127.0.0.1:8470:8470" en docker-compose.yml
docker compose up -d
docker compose logs relais-hub | grep "jeton d'installation" | tail -n 1
```

Abra `https://relais.example.com/setup`, pegue el token de instalación (la línea del registro dice « jeton d'installation ») y siga el asistente.

**Guarde la clave maestra fuera del servidor.** Sin ella, nada de lo que el hub almacena se puede volver a leer.

Proxy inverso, variables, copias de seguridad, restauración: [`docs/en/hub-install.md`](docs/en/hub-install.md).

### 2. Una caja

En Debian 13 o Raspberry Pi OS 13, con un código de emparejamiento creado en el hub (Equipos › Añadir un equipo):

```sh
curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.6.2/deploy/install.sh \
  | sudo sh -s -- --version 1.6.2 --hub https://relais.example.com --code XXXX-XXXX
```

El script añade el repositorio APT firmado de Relais e instala el paquete `relais-agent`.

Preparar una caja y enviarla a un cliente: [`docs/en/box-install.md`](docs/en/box-install.md).

### 3. O el agente lite, en un servidor que ya tiene

Para un servidor que ya tiene una función: amd64 o arm64, Debian 12 o 13, Ubuntu 22.04 a 26.04. Solo HTTPS saliente, ningún puerto a la escucha, nada cambiado en el host. Lo que hace y lo que no: la tabla de más arriba.

Instalación (en inglés): [`docs/en/lite-install.md`](docs/en/lite-install.md).

## Documentación

La documentación está en inglés y en francés.

| Quiero… | Página |
|---|---|
| instalar mi hub | [Install the hub](docs/en/hub-install.md) |
| preparar una caja | [Install a box](docs/en/box-install.md) |
| trabajar en un sitio | [Use a box](docs/en/box-usage.md) |
| documentar un sitio | [Documenting a site](docs/en/site-doc.md) |
| conectar un asistente de IA | [API keys and MCP server](docs/en/mcp.md) |
| usar un servidor que ya tengo | [Lite agent](docs/en/lite-install.md) |
| escribir y publicar mis scripts | [Scripts](docs/en/scripts.md), [Signing](docs/en/signing.md) |
| entender qué protege Relais | [Security](docs/en/security.md) |
| actualizar | [Upgrade](docs/en/upgrade.md) |

## Versiones

El hub y el agente se publican por separado:

| Tag | Publica |
|---|---|
| `hub-X.Y.Z` | las imágenes `ghcr.io/ops-lorva/relais-hub:X.Y.Z` y `ghcr.io/ops-lorva/relais-screen:X.Y.Z` |
| `agent-X.Y.Z` | el paquete `relais-agent` (arm64, armhf, amd64), el paquete `relais-agent-lite` (amd64, arm64), los binarios y `relais-sign` |

No hay imagen `latest`: fije la versión en `docker-compose.yml`. Un agente más antiguo sigue funcionando con un hub más reciente; actualice primero el hub.

## Desarrollo

```sh
make test    # go vet y go test
make build   # bin/relais-hub
make image   # imagen Docker del hub
make agent   # binarios del agente
```

Go 1.27 o posterior.

## Créditos

Los modelos de equipo, sus puertos y sus imágenes proceden de la [NetBox Device Type Library](https://github.com/netbox-community/devicetype-library), mantenida por la comunidad NetBox y publicada bajo CC0 1.0. El hub los descarga de ese repositorio para las marcas que usted decide seguir. Gracias a sus colaboradores.

## Seguridad y licencia

Para informar de una vulnerabilidad, vea [`SECURITY.md`](SECURITY.md); por favor, no abra una incidencia pública.

MIT, vea [`LICENSE`](LICENSE).
