#!/usr/bin/env bash
# Teste le paquet relais-agent, le dépôt APT signé et deploy/install.sh dans
# un conteneur Debian 13 jetable (sans systemd) :
#   - construction des .deb (amd64, et arm64/armhf si les binaires existent),
#     dpkg-deb --info, lintian (erreurs refusées, avertissements affichés) ;
#   - reprise d'une installation manuelle J1/J2 (/usr/local/bin, règle sudo
#     du J2), comptes, dossiers, sshd -t, visudo -c, secrets affichés une
#     seule fois ;
#   - module wireguard chargé, ou absence signalée ;
#   - « relais-agent technicien » par sudo, sous relais, pour relais-tech
#     seulement (--technicien) ;
#   - deuxième passage sans aucun changement ;
#   - code d'appairage jamais affiché, passé à l'agent par l'entrée standard
#     (--code ou RELAIS_PAIRING_CODE) ;
#   - paquet téléchargé depuis une Release, authentifié par l'index signé du
#     dépôt APT (tags hub-* ignorés, SHA256SUMS seul refusé) ;
#   - dépôt APT signé par une clé de test, servi en local : signature acceptée,
#     empreinte fausse ou dépôt altéré refusés ;
#   - garde du Wi‑Fi de gestion (table inet relais-garde) : chargée seule,
#     avant NetworkManager, elle ne laisse sortir wlan0 que vers internet ;
#   - pare-feu (table inet relais) rejoué après un restart de nftables ;
#   - désinstallation et purge qui gardent /var/lib/relais, Wi‑Fi de gestion
#     descendu et plus monté au démarrage, jamais supprimé.
#
#   make agent && deploy/tests/install-conteneur.sh
#
# Demande docker et l'accès au miroir Debian. Le conteneur reçoit
# CAP_NET_ADMIN pour charger les règles nftables dans son propre espace
# réseau. RELAIS_TEST_LINTIAN=0 saute
# lintian (long à installer).
set -euo pipefail

if [[ "${1:-}" != --dans-conteneur ]]; then
	racine="$(cd "$(dirname "$0")/../.." && pwd)"
	[[ -x "$racine/bin/relais-agent-linux-amd64" ]] || {
		echo "bin/relais-agent-linux-amd64 absent : lancer make agent" >&2
		exit 2
	}
	scripts=(deploy/install.sh deploy/test-install.sh deploy/tests/install-conteneur.sh
		deploy/debian/postinst deploy/debian/prerm deploy/debian/postrm
		scripts/paquet.sh scripts/depot-apt.sh)
	if command -v shellcheck >/dev/null; then
		(cd "$racine" && shellcheck "${scripts[@]}")
	else
		docker run --rm -v "$racine:/mnt:ro" -w /mnt koalaman/shellcheck:stable "${scripts[@]}"
	fi
	echo "ok    shellcheck"
	exec docker run --rm --cap-add NET_ADMIN -e RELAIS_TEST_LINTIAN -v "$racine:/src:ro" debian:trixie \
		bash /src/deploy/tests/install-conteneur.sh --dans-conteneur
fi

ok() { printf 'ok    %s\n' "$1"; }
ko() {
	printf 'ÉCHEC %s\n' "$1" >&2
	[[ -f /tmp/sortie ]] && sed 's/^/    | /' /tmp/sortie >&2
	exit 1
}
# installer <args…> : lance install.sh, sortie dans /tmp/sortie, rend son code.
installer() {
	local rc=0
	sh "${SCRIPT:-/src/deploy/install.sh}" "$@" </dev/null >/tmp/sortie 2>&1 || rc=$?
	return "$rc"
}
# champ <clé> : valeur de /etc/relais/installation.json.
champ() {
	python3 -c 'import json,sys; print(json.load(open("/etc/relais/installation.json"))[sys.argv[1]])' "$1"
}
droits() { stat -c '%U:%G %a' "$1"; }
version_installee() { dpkg-query -W -f='${Version}' relais-agent 2>/dev/null || true; }
installe() { [[ "$(dpkg-query -W -f='${Status}' relais-agent 2>/dev/null)" == "install ok installed" ]]; }
# instantane : ce qu'un deuxième passage ne doit pas changer.
instantane() {
	{
		sha256sum /etc/relais/installation.json /etc/hostname /etc/hosts \
			/etc/ssh/sshd_config.d/50-relais.conf /etc/sudoers.d/relais
		grep '^tech:' /etc/shadow
		dpkg-query -W -f='${Version} ${Status}\n' relais-agent
		ls -l /usr/local/bin/*.avant-paquet* /etc/systemd/system/*.avant-paquet*
		[[ -e /root/relais-etiquette.pdf ]] && sha256sum /root/relais-etiquette.pdf
		true
	} 2>&1
}

echo "      préparation du conteneur (apt-get)…"
outils=(ca-certificates curl gpg gpg-agent apt-utils python3 nftables)
[[ "${RELAIS_TEST_LINTIAN:-1}" == 0 ]] || outils+=(lintian)
DEBIAN_FRONTEND=noninteractive apt-get update -q >/dev/null
DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends "${outils[@]}" >/dev/null

# --- paquet ------------------------------------------------------------------

mkdir -p /tmp/paquets
bin=/src/bin/relais-agent-linux-amd64
/src/scripts/paquet.sh 0.9.0 amd64 "$bin" /tmp/paquets >/tmp/sortie 2>&1 || ko "paquet.sh amd64"
deb=/tmp/paquets/relais-agent_0.9.0_amd64.deb
[[ -f "$deb" ]] || ko "paquet amd64 absent"
for a in arm64:arm64 armhf:armv7; do
	if [[ -x "/src/bin/relais-agent-linux-${a#*:}" ]]; then
		/src/scripts/paquet.sh 0.9.0 "${a%%:*}" "/src/bin/relais-agent-linux-${a#*:}" /tmp/paquets >/tmp/sortie 2>&1 ||
			ko "paquet.sh ${a%%:*}"
		[[ "$(dpkg-deb --field "/tmp/paquets/relais-agent_0.9.0_${a%%:*}.deb" Architecture)" == "${a%%:*}" ]] ||
			ko "architecture du paquet ${a%%:*}"
		ok "paquet ${a%%:*} construit"
	fi
done
if /src/scripts/paquet.sh 0.9.0 i386 "$bin" /tmp/paquets >/tmp/sortie 2>&1; then
	ko "architecture i386 acceptée"
fi

dpkg-deb --info "$deb" >/tmp/info || ko "dpkg-deb --info"
for d in network-manager nftables wireguard-tools tshark nmap iputils-ping traceroute \
	openssh-server sudo polkitd iw unattended-upgrades python3-minimal; do
	grep -q "Depends:.*\b$d\b" /tmp/info || ko "dépendance $d absente"
done
grep -q 'Recommends:.*\bsystemd-timesyncd\b' /tmp/info || ko "systemd-timesyncd non recommandé"
grep -q 'Recommends:.*\bdnsmasq-base\b' /tmp/info || ko "dnsmasq-base non recommandé"
grep -q 'Recommends:.*\bchromium\b.*\btigervnc-standalone-server\b' /tmp/info || ko "chromium et tigervnc-standalone-server non recommandés"
grep -q '^ Version: 0.9.0$' /tmp/info || ko "version du paquet"
dpkg-deb --contents "$deb" >/tmp/contenu
for f in ./usr/bin/relais-agent ./usr/lib/systemd/system/relais-agent.service \
	./usr/lib/systemd/system/relais-systeme.service ./usr/lib/systemd/system/relais-systeme.path \
	./usr/lib/systemd/system/relais-garde.service ./usr/lib/relais/garde.nft \
	./usr/lib/systemd/system/relais-parefeu.service \
	./usr/lib/systemd/system/relais-shell.socket ./usr/lib/systemd/system/relais-shell@.service \
	./usr/lib/systemd/system/relais-web.socket ./usr/lib/systemd/system/relais-web@.service \
	./usr/lib/systemd/system/relais-script@.service ./usr/lib/systemd/system/relais-maj.path \
	./usr/lib/systemd/system/relais-maj.service \
	./usr/share/polkit-1/rules.d/50-relais.rules ./usr/lib/udev/rules.d/70-relais-console.rules ./usr/lib/udev/rules.d/71-relais-cle.rules \
	./etc/ssh/sshd_config.d/50-relais.conf ./etc/sudoers.d/relais \
	./etc/apt/apt.conf.d/52relais-unattended ./usr/lib/modules-load.d/relais.conf \
	./usr/share/doc/relais-agent/copyright; do
	grep -q " $f\$" /tmp/contenu || ko "$f absent du paquet"
done
grep -q '^-r--r----- root/root .* ./etc/sudoers.d/relais$' /tmp/contenu || ko "droits de sudoers.d/relais"
grep -q '^-rwxr-xr-x root/root .* ./usr/bin/relais-agent$' /tmp/contenu || ko "droits du binaire"
mkdir -p /tmp/deplie && dpkg-deb -x "$deb" /tmp/deplie
grep -q '^ExecStart=/usr/bin/relais-agent$' /tmp/deplie/usr/lib/systemd/system/relais-agent.service ||
	ko "l'unité du paquet ne lance pas /usr/bin/relais-agent"
cmp -s /src/deploy/relais-agent.service /tmp/deplie/usr/lib/systemd/system/relais-agent.service ||
	ko "unité du paquet différente de deploy/relais-agent.service"
grep -q '^%relais-tech ALL=(relais) NOPASSWD: /usr/bin/relais-agent technicien' /tmp/deplie/etc/sudoers.d/relais ||
	ko "règle sudo de relais-tech absente du paquet"
# Le point d'accès WPA2 du Wi‑Fi de gestion est une connexion partagée :
# NetworkManager exige wifi.share.protected (refus vu sur le Pi).
for action in settings.modify.system network-control enable-disable-wifi wifi.share.protected; do
	grep -q "\"org.freedesktop.NetworkManager.$action\"" /tmp/deplie/usr/share/polkit-1/rules.d/50-relais.rules ||
		ko "polkit : $action non accordée à relais"
done
ok "paquet amd64 : dépendances, contenu, droits"

# Garde du Wi‑Fi de gestion : NetworkManager (point d'accès partagé) met
# ip_forward à 1 et accepte le transfert dans nm-shared-wlan0. Une table à
# part, chargée avant lui sans l'aide système, le refuse toujours.
garde=/tmp/deplie/usr/lib/systemd/system/relais-garde.service
grep -q '^ExecStart=/usr/sbin/nft -f /usr/lib/relais/garde.nft$' "$garde" || ko "garde : ExecStart"
grep -q '^Before=.*NetworkManager.service' "$garde" || ko "garde : pas avant NetworkManager"
grep -q '^After=.*nftables.service' "$garde" || ko "garde : pas après nftables (flush ruleset)"
grep -q '^PartOf=nftables.service' "$garde" || ko "garde : non rechargée avec nftables"
grep -q '^Wants=.*relais-garde.service' /tmp/deplie/usr/lib/systemd/system/relais-agent.service ||
	ko "relais-agent ne tire pas la garde"
grep -q '^After=.*relais-garde.service' /tmp/deplie/usr/lib/systemd/system/relais-agent.service ||
	ko "relais-agent pas après la garde"
grep -q 'relais-garde' /src/internal/agent/systeme/parefeu.go && ko "l'aide système touche à la garde"
nft -c -f /tmp/deplie/usr/lib/relais/garde.nft || ko "garde.nft refusé par nft -c"
nft -f /tmp/deplie/usr/lib/relais/garde.nft || ko "garde.nft non chargé"
nft -f /tmp/deplie/usr/lib/relais/garde.nft || ko "garde.nft non rechargeable"
nft list table inet relais-garde >/tmp/garde
grep -q 'hook forward' /tmp/garde || ko "garde : pas de chaîne forward"
grep -q 'iifname "wlan0" drop' /tmp/garde || ko "garde : transfert depuis wlan0 non jeté"
grep -q 'oifname "wlan0" drop' /tmp/garde || ko "garde : transfert vers wlan0 non jeté"
grep -q 'iifname "wlan0" oifname != "wlan0" ip saddr 10.42.0.0/24 ip daddr != { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/3 } accept' /tmp/garde || ko "garde : sortie du Wi‑Fi vers internet absente"
grep -q 'iifname "wlan0" oifname "relais0" drop' /tmp/garde || ko "garde : Wi‑Fi vers le tunnel non jeté"
[[ "$(nft list tables | grep -c relais-garde)" == 1 ]] || ko "garde chargée deux fois"
ok "garde du Wi‑Fi de gestion : chargée seule, avant NetworkManager"

# Pare-feu de l'aide système (table inet relais) : « systemctl restart
# nftables » rejoue /etc/nftables.conf, qui commence par flush ruleset.
# relais-parefeu.service, PartOf nftables, recharge la dernière demande
# appliquée (/etc/relais/parefeu.nft) ; sans demande encore, rien.
parefeu=/tmp/deplie/usr/lib/systemd/system/relais-parefeu.service
grep -q '^After=.*nftables.service' "$parefeu" || ko "pare-feu : pas après nftables"
grep -q '^PartOf=nftables.service' "$parefeu" || ko "pare-feu : non rechargé avec nftables"
grep -q '^ReloadPropagatedFrom=nftables.service' "$parefeu" || ko "pare-feu : reload de nftables non propagé"
grep -q '^RemainAfterExit=yes' "$parefeu" || ko "pare-feu : inactif après démarrage (PartOf sans effet)"
grep -q '^ConditionPathExists' "$parefeu" && ko "pare-feu : une condition le laisse inactif, PartOf sans effet"
# lancer_unite <unité> <Exec…> : joue ses lignes comme systemd (« - » : échec
# ignoré).
lancer_unite() {
	local l rc=0
	while IFS= read -r l; do
		l=${l#"$2"=}
		if [[ "$l" == -* ]]; then
			${l#-} 2>/dev/null || true
		else
			$l || rc=1
		fi
	done < <(grep "^$2=" "$1")
	return "$rc"
}
lancer_unite "$parefeu" ExecStart || ko "pare-feu : démarrage sans demande appliquée"
nft list table inet relais >/dev/null 2>&1 && ko "pare-feu : table chargée sans demande"
install -d /etc/relais
cp /src/internal/agent/systeme/testdata/defaut.nft /etc/relais/parefeu.nft
nft -f /etc/relais/parefeu.nft || ko "parefeu.nft de référence refusé"
nft -f /etc/nftables.conf || ko "restart de nftables simulé"
nft list table inet relais >/dev/null 2>&1 && ko "flush ruleset n'a pas effacé inet relais"
lancer_unite "$parefeu" ExecStart || ko "pare-feu non rejoué"
nft list table inet relais >/dev/null 2>&1 || ko "pare-feu non rechargé après restart de nftables"
nft -f /etc/nftables.conf
lancer_unite "$parefeu" ExecReload || ko "pare-feu : reload"
nft list table inet relais >/dev/null 2>&1 || ko "pare-feu non rechargé après reload de nftables"
[[ "$(nft list tables | grep -c 'inet relais$')" == 1 ]] || ko "pare-feu chargé deux fois"
mv /etc/relais/parefeu.nft /tmp/parefeu.nft.essai
rmdir /etc/relais
nft -f /etc/nftables.conf
ok "pare-feu rejoué après un restart ou un reload de nftables"

if [[ "${RELAIS_TEST_LINTIAN:-1}" != 0 ]]; then
	lintian --fail-on error --tag-display-limit 0 "$deb" >/tmp/sortie 2>&1 || ko "lintian : erreurs"
	sed 's/^/      lintian | /' /tmp/sortie
	ok "lintian sans erreur"
fi

# --- reprise d'une installation manuelle (J1/J2) -------------------------------

useradd --system --user-group --home-dir /var/lib/relais --no-create-home \
	--shell /usr/sbin/nologin relais
install -d -o relais -g relais -m 0700 /var/lib/relais
printf '{\n  "boitier_id": 42,\n  "nom": "Relais-42",\n  "jeton": "x"\n}\n' >/var/lib/relais/agent.json
echo garde >/var/lib/relais/temoin
chown relais:relais /var/lib/relais/agent.json /var/lib/relais/temoin
install -m 0755 "$bin" /usr/local/bin/relais-agent
install -m 0644 /src/deploy/relais-agent.service /etc/systemd/system/relais-agent.service
mkdir -p /etc/systemd/system/multi-user.target.wants
ln -s /etc/systemd/system/relais-agent.service /etc/systemd/system/multi-user.target.wants/relais-agent.service
# install.sh du J2 : règle sudo et module wireguard déclaré au démarrage.
mkdir -p /etc/sudoers.d /etc/modules-load.d
printf '%%relais-tech ALL=(relais) NOPASSWD: /usr/local/bin/relais-agent technicien\n' >/etc/sudoers.d/relais-agent
chmod 0440 /etc/sudoers.d/relais-agent
printf 'wireguard\n' >/etc/modules-load.d/relais.conf
# Pas de module wireguard dans ce noyau : l'installation continue.
printf '#!/bin/sh\nexit 1\n' >/usr/local/sbin/modprobe
chmod 0755 /usr/local/sbin/modprobe

installer --deb "$deb" --non-interactif --nom-hote relais-essai --fuseau Europe/Paris ||
	ko "première installation (reprise J1)"
installe || ko "paquet non installé"
[[ -x /usr/bin/relais-agent ]] || ko "/usr/bin/relais-agent absent"
[[ ! -e /usr/local/bin/relais-agent && -f /usr/local/bin/relais-agent.avant-paquet ]] ||
	ko "ancien binaire non renommé .avant-paquet"
[[ ! -e /etc/systemd/system/relais-agent.service && -f /etc/systemd/system/relais-agent.service.avant-paquet ]] ||
	ko "ancienne unité non renommée .avant-paquet"
lien=/etc/systemd/system/multi-user.target.wants/relais-agent.service
[[ "$(readlink "$lien")" == /usr/lib/systemd/system/relais-agent.service ]] ||
	ko "relais-agent non activé sur l'unité du paquet : $(readlink "$lien")"
[[ -e /etc/systemd/system/multi-user.target.wants/relais-systeme.path ]] || ko "relais-systeme.path non activé"
[[ -e /etc/systemd/system/multi-user.target.wants/relais-maj.path ]] || ko "relais-maj.path non activé"
[[ -e /etc/systemd/system/sysinit.target.wants/relais-garde.service ]] || ko "relais-garde.service non activé"
[[ -e /etc/systemd/system/multi-user.target.wants/relais-parefeu.service ]] || ko "relais-parefeu.service non activé"
[[ -e /etc/systemd/system/sockets.target.wants/relais-shell.socket ]] || ko "relais-shell.socket non activé"
[[ -e /etc/systemd/system/sockets.target.wants/relais-web.socket ]] || ko "relais-web.socket non activé"
grep -q '"jeton": "x"' /var/lib/relais/agent.json || ko "agent.json modifié"
[[ "$(cat /var/lib/relais/temoin)" == garde ]] || ko "état /var/lib/relais touché"
[[ "$(droits /var/lib/relais)" == "relais:relais 700" ]] || ko "droits de /var/lib/relais : $(droits /var/lib/relais)"
grep -q 'déjà appairé' /tmp/sortie || ko "« déjà appairé » non annoncé"
[[ ! -e /etc/sudoers.d/relais-agent && -f /etc/sudoers.d/relais-agent.avant-paquet ]] ||
	ko "règle sudo du J2 non renommée .avant-paquet"
[[ "$(cat /etc/modules-load.d/relais.conf)" == wireguard ]] || ko "déclaration du module du J2 touchée"
grep -q 'wireguard absent' /tmp/sortie || ko "module wireguard absent non signalé"
ok "reprise d'une installation manuelle, état gardé"

[[ " $(id -nG relais) " == *" dialout "* ]] || ko "relais hors de dialout"
[[ " $(id -nG relais) " == *" netdev "* ]] || ko "relais hors de netdev"
[[ " $(id -nG relais) " == *" relais-tech "* ]] || ko "relais hors de relais-tech"
[[ " $(id -nG tech) " == *" relais-tech "* ]] || ko "tech hors de relais-tech"
[[ "$(getent passwd tech | cut -d: -f7)" == /bin/bash ]] || ko "shell de tech"
[[ "$(getent passwd relais-script | cut -d: -f7)" == /usr/sbin/nologin ]] || ko "shell de relais-script"
# Shell du navigateur : ni relais ni relais-tech, état de l'agent illisible.
[[ "$(getent passwd relais-shell | cut -d: -f7)" == /usr/sbin/nologin ]] || ko "shell de relais-shell"
[[ " $(id -nG relais-shell) " == " relais-shell " ]] || ko "groupes de relais-shell : $(id -nG relais-shell)"
[[ "$(droits /var/lib/relais-shell)" == "relais-shell:relais-shell 700" ]] || ko "droits de /var/lib/relais-shell"
su -s /bin/sh relais-shell -c 'cat /var/lib/relais/agent.json' >/dev/null 2>&1 && ko "relais-shell lit agent.json"
su -s /bin/sh relais-shell -c 'relais-agent shell-pty' 2>/dev/null && ko "shell-pty sans socket"
[[ "$(getent passwd relais-web | cut -d: -f7)" == /usr/sbin/nologin ]] || ko "shell de relais-web"
[[ " $(id -nG relais-web) " == " relais-web " ]] || ko "groupes de relais-web : $(id -nG relais-web)"
su -s /bin/sh relais-web -c 'cat /var/lib/relais/agent.json' >/dev/null 2>&1 && ko "relais-web lit agent.json"
su -s /bin/sh relais-web -c 'relais-agent ecran-web' 2>/dev/null && ko "ecran-web sans socket"
grep -q "état de l'agent" <<<"$(su -s /bin/sh relais -c 'relais-agent shell-pty' 2>&1)" || ko "shell-pty accepté sous relais"
[[ "$(droits /srv/relais/echange)" == "relais:relais-tech 2770" ]] || ko "droits de l'échange : $(droits /srv/relais/echange)"
[[ "$(readlink "$(getent passwd tech | cut -d: -f6)/echange")" == /srv/relais/echange ]] || ko "lien ~tech/echange"
[[ "$(droits /var/lib/relais/systeme)" == "relais:relais 700" ]] || ko "droits de systeme/"
[[ "$(droits /var/lib/relais/maj)" == "relais:relais 700" ]] || ko "droits de maj/"
[[ "$(droits /var/lib/relais/executions)" == "relais:relais 700" ]] || ko "droits de executions/"
[[ "$(droits /var/lib/relais-script)" == "relais:relais-script 750" ]] || ko "droits de /var/lib/relais-script"
# Parent à root : l'agent n'y pose rien à la place de systemd (postinst).
[[ "$(droits /var/lib/relais-script/executions)" == "root:relais-script 750" ]] || ko "droits de /var/lib/relais-script/executions"
[[ " $(id -nG relais-script) " == " relais-script " ]] || ko "groupes de relais-script : $(id -nG relais-script)"
su -s /bin/sh relais-script -c 'cat /var/lib/relais/agent.json' >/dev/null 2>&1 && ko "relais-script lit agent.json"
ok "comptes, groupes et dossiers"

mkdir -p /run/sshd
sshd -t 2>/tmp/sshd || { cat /tmp/sshd; ko "sshd -t"; }
sshd -T -C user=tech,host=x,addr=192.0.2.1 >/tmp/sshd
grep -qi '^forcecommand /usr/bin/relais-agent menu$' /tmp/sshd || ko "ForceCommand du menu pour tech"
grep -qi '^passwordauthentication no$' /tmp/sshd || ko "PasswordAuthentication"
grep -qi '^authorizedkeyscommand /usr/bin/relais-agent cles-ssh %u$' /tmp/sshd || ko "AuthorizedKeysCommand"
for o in 'allowtcpforwarding no' 'allowstreamlocalforwarding no' 'permittunnel no' 'x11forwarding no' 'allowagentforwarding no'; do
	grep -qi "^$o\$" /tmp/sshd || ko "tech : $o"
done
visudo -c >/tmp/visudo 2>&1 || { cat /tmp/visudo; ko "visudo -c"; }
ok "sshd -t et visudo -c"

[[ "$(droits /etc/relais/installation.json)" == "root:relais 640" ]] ||
	ko "droits d'installation.json : $(droits /etc/relais/installation.json)"
[[ "$(champ fuseau)" == Europe/Paris ]] || ko "fuseau"
[[ "$(champ ssh_mot_de_passe)" == False ]] || ko "SSH par mot de passe (non par défaut)"
[[ "$(champ web_reseau_client)" == technicien ]] || ko "page web depuis le réseau client (technicien par défaut)"
wifi=$(champ wifi_mdp)
[[ "$wifi" =~ ^[A-HJ-NP-Za-km-z2-9]{16}$ ]] || ko "mot de passe Wi-Fi : $wifi"
[[ "$(champ wifi_ssid)" =~ ^Relais-[A-Z2-9]{4}$ ]] || ko "SSID : $(champ wifi_ssid)"
grep -qF "$wifi" /tmp/sortie || ko "mot de passe Wi-Fi non affiché"
mdp=$(sed -n 's/^  mot de passe de tech (SSH, sudo) : //p' /tmp/sortie)
[[ "$mdp" =~ ^[A-HJ-NP-Za-km-z2-9]{16}$ ]] || ko "mot de passe de tech non affiché"
empreinte=$(grep '^tech:' /etc/shadow | cut -d: -f2)
[[ "$(perl -e 'print crypt($ARGV[0], $ARGV[1])' "$mdp" "$empreinte")" == "$empreinte" ]] ||
	ko "mot de passe de tech affiché différent de celui posé"
[[ "$(cat /etc/hostname)" == relais-essai ]] || ko "nom d'hôte"
grep -q '^127\.0\.1\.1[[:space:]].*relais-essai' /etc/hosts || ko "/etc/hosts"
grep -q 'etiquette' /tmp/sortie || ko "étiquette non mentionnée"
ok "installation.json, secrets affichés, nom d'hôte"

avant=$(instantane)
installer --deb "$deb" --non-interactif --nom-hote relais-essai --fuseau Europe/Paris || ko "deuxième passage"
[[ "$(instantane)" == "$avant" ]] || { diff <(echo "$avant") <(instantane) || true; ko "le deuxième passage a changé quelque chose"; }
grep -qF "$wifi" /tmp/sortie && ko "secret réaffiché au deuxième passage"
grep -qF "$mdp" /tmp/sortie && ko "mot de passe de tech réaffiché"
installer --non-interactif --sans-appairage --deb "$deb" || ko "troisième passage, sans options"
[[ "$(instantane)" == "$avant" ]] || ko "un passage sans options a changé les réglages"
ok "deuxième passage identique, secrets jamais réaffichés"

# unattended-upgrades (installé par le paquet) tient le verrou de dpkg :
# install.sh attend qu'il le rende au lieu d'échouer.
rm -f /tmp/verrou-tenu
apt-get install -y -q -o DPkg::Pre-Invoke::="touch /tmp/verrou-tenu; sleep 15" --reinstall "$deb" >/dev/null 2>&1 &
tenant=$!
for _ in $(seq 300); do [[ -e /tmp/verrou-tenu ]] && break; sleep 0.2; done
[[ -e /tmp/verrou-tenu ]] || ko "verrou de dpkg non pris pour l'essai"
installer --deb "$deb" --non-interactif || ko "installation pendant qu'un autre apt-get tient le verrou"
wait "$tenant" || ko "apt-get qui tenait le verrou"
ok "verrou de dpkg tenu par un autre : install.sh attend"

# systemd-timesyncd (NTP du hub) retiré : install.sh le remet.
paquet_installe() { [[ "$(dpkg-query -W -f='${Status}' "$1" 2>/dev/null)" == "install ok installed" ]]; }
paquet_installe systemd-timesyncd || ko "systemd-timesyncd non installé avec le paquet"
DEBIAN_FRONTEND=noninteractive apt-get remove -y -q systemd-timesyncd >/dev/null 2>&1 || ko "retrait de systemd-timesyncd"
installer --deb "$deb" --non-interactif || ko "installation sans systemd-timesyncd"
grep -q "installation de systemd-timesyncd" /tmp/sortie || ko "install.sh n'installe pas systemd-timesyncd"
paquet_installe systemd-timesyncd || ko "systemd-timesyncd non réinstallé par install.sh"
ok "systemd-timesyncd recommandé, remis par install.sh s'il manque"

if installer --deb "$deb" --non-interactif --fuseau 'Europe/Paris;id'; then ko "fuseau invalide accepté"; fi
if installer --deb "$deb" --non-interactif --ssh-mot-de-passe peut-etre; then ko "--ssh-mot-de-passe invalide accepté"; fi
if installer --deb "$deb" --non-interactif --nom-hote 'a b'; then ko "nom d'hôte invalide accepté"; fi
[[ "$(instantane)" == "$avant" ]] || ko "une option refusée a changé quelque chose"
installer --deb "$deb" --non-interactif --ssh-mot-de-passe oui --web-reseau-client non || ko "changement de réglages"
[[ "$(champ ssh_mot_de_passe)" == True && "$(champ web_reseau_client)" == non ]] || ko "réglages non mis à jour"
[[ "$(champ wifi_mdp)" == "$wifi" ]] || ko "mot de passe Wi-Fi changé avec les réglages"
installer --deb "$deb" --non-interactif --ssh-mot-de-passe non --web-reseau-client technicien || ko "retour aux réglages"
ok "options validées, réglages modifiables sans toucher aux secrets"

# shellcheck disable=SC2016 # $1 est pour le faux modprobe
printf '#!/bin/sh\n[ "$1" = wireguard ]\n' >/usr/local/sbin/modprobe
installer --deb "$deb" --non-interactif || ko "installation avec module wireguard"
grep -q 'module wireguard : chargé' /tmp/sortie || ko "module wireguard chargé non annoncé"
command -v wg >/dev/null || ko "wireguard-tools non installé"
ok "module wireguard chargé, ou absence signalée"

# Mode technicien en SSH : un membre de relais-tech lance « relais-agent
# technicien » sous relais, et rien d'autre (tech, lui, est administrateur).
useradd --create-home autre
useradd --create-home intrus
if installer --deb "$deb" --non-interactif --technicien inconnu; then ko "--technicien d'un compte inconnu accepté"; fi
installer --deb "$deb" --non-interactif --technicien autre || ko "installation avec --technicien"
[[ " $(id -nG autre) " == *" relais-tech "* ]] || ko "autre hors du groupe relais-tech"
grep -q 'autre ajouté au groupe relais-tech' /tmp/sortie || ko "--technicien non annoncé"
runuser -u autre -- sudo -n -u relais /usr/bin/relais-agent technicien --liste >/tmp/liste 2>&1 ||
	ko "technicien --liste refusé : $(cat /tmp/liste)"
grep -q IDENTIFIANT /tmp/liste || ko "liste des techniciens non affichée"
runuser -u autre -- sudo -n -u relais /usr/bin/relais-agent version >/dev/null 2>&1 && ko "sudo permet une autre commande"
runuser -u autre -- sudo -n /usr/bin/relais-agent technicien --liste >/dev/null 2>&1 && ko "sudo permet la commande en root"
runuser -u intrus -- sudo -n -u relais /usr/bin/relais-agent technicien --liste >/dev/null 2>&1 &&
	ko "sudo permis hors du groupe relais-tech"
installer --deb "$deb" --non-interactif --technicien autre || ko "--technicien relancé"
[[ "$(instantane)" == "$avant" ]] || ko "--technicien a changé autre chose"
ok "relais-agent technicien par sudo, sous relais, pour relais-tech seulement"

# --- appairage -------------------------------------------------------------------

if installer --deb "$deb" --non-interactif --hub http://127.0.0.1:9 --code SECR-ETXX --reappairer; then
	ko "hub en http:// accepté sans --insecure-http"
fi
grep -q 'insecure-http' /tmp/sortie || ko "refus du hub en http:// non expliqué"
if installer --deb "$deb" --non-interactif --insecure-http --hub http://127.0.0.1:9 --code SECR-ETXX --reappairer; then
	ko "réappairage contre un hub injoignable accepté"
fi
grep -q 'SECR-ETXX' /tmp/sortie && ko "code d'appairage affiché"
grep -q 'appairage' /tmp/sortie || ko "échec d'appairage non expliqué"
grep -q '"jeton": "x"' /var/lib/relais/agent.json || ko "agent.json modifié par un appairage raté"
mv /var/lib/relais/agent.json /var/lib/relais/agent.json.essai
installer --deb "$deb" --non-interactif || ko "installation non interactive sans --hub"
grep -q -- '--hub' /tmp/sortie || ko "appairage ultérieur non expliqué"
mv /var/lib/relais/agent.json.essai /var/lib/relais/agent.json
ok "appairage : code jamais affiché, report possible"

# Le code passe à l'agent par l'entrée standard, jamais en argument (ps) :
# un faux agent le prend la place du vrai le temps de l'essai.
cp /usr/bin/relais-agent /tmp/vrai-agent
cat >/usr/bin/relais-agent <<'FIN'
#!/bin/sh
case "$1" in
version) echo "relais-agent 0.0.0-faux (amd64)" ;;
appairer) printf '%s\n' "$*" >/tmp/appel-args; cat >/tmp/appel-entree ;;
esac
FIN
installer --deb "$deb" --non-interactif --insecure-http --hub http://hub.example.test --code SECR-ETXX --reappairer ||
	ko "appairage par le faux agent"
grep -q -- '--insecure-http' /tmp/appel-args || ko "--insecure-http non passé à l'agent : $(cat /tmp/appel-args)"
grep -q -- '--code-stdin' /tmp/appel-args || ko "agent appelé sans --code-stdin : $(cat /tmp/appel-args)"
grep -q 'SECR-ETXX' /tmp/appel-args && ko "code passé en argument à l'agent"
[[ "$(cat /tmp/appel-entree)" == SECR-ETXX ]] || ko "code non reçu sur l'entrée standard"
RELAIS_INSECURE_HTTP=1 RELAIS_PAIRING_CODE=ENVI-RONX installer --deb "$deb" --non-interactif --hub http://hub.example.test --reappairer ||
	ko "appairage avec RELAIS_PAIRING_CODE"
grep -q 'ENVI-RONX' /tmp/appel-args && ko "code de l'environnement passé en argument à l'agent"
grep -q 'ENVI-RONX' /tmp/sortie && ko "code de l'environnement affiché"
[[ "$(cat /tmp/appel-entree)" == ENVI-RONX ]] || ko "code de l'environnement non reçu : $(cat /tmp/appel-entree)"
install -m 0755 /tmp/vrai-agent /usr/bin/relais-agent
ok "code passé à l'agent par l'entrée standard, ou lu dans RELAIS_PAIRING_CODE"

# --- dépôt APT signé ----------------------------------------------------------------

export GNUPGHOME=/tmp/gpg-essai
install -d -m 0700 "$GNUPGHOME"
gpg --batch --quiet --passphrase '' --quick-gen-key 'Relais essai <essai@example.invalid>' ed25519 sign 1y
fpr=$(gpg --with-colons --list-secret-keys | awk -F: '$1 == "fpr" { print $10; exit }')
APT_GPG_KEY=$(gpg --batch --armor --export-secret-keys "$fpr")
export APT_GPG_KEY
unset GNUPGHOME
/src/scripts/paquet.sh 0.9.1 amd64 "$bin" /tmp/paquets >/tmp/sortie 2>&1 || ko "paquet 0.9.1"
APT_EMPREINTE_ATTENDUE=0000 /src/scripts/depot-apt.sh /srv/www/apt /tmp/paquets/relais-agent_0.9.1_amd64.deb \
	>/tmp/sortie 2>&1 && ko "dépôt signé par une clé d'empreinte inattendue"
APT_EMPREINTE_ATTENDUE=$fpr /src/scripts/depot-apt.sh /srv/www/apt /tmp/paquets/relais-agent_0.9.1_amd64.deb \
	>/tmp/sortie 2>&1 || ko "depot-apt.sh"
APT_EMPREINTE_ATTENDUE=$fpr /src/scripts/depot-apt.sh /srv/www/apt /tmp/paquets/relais-agent_0.9.1_amd64.deb \
	>/tmp/sortie 2>&1 || ko "depot-apt.sh relancé"
grep -q 'déjà publié' /tmp/sortie || ko "paquet republié"
grep -Eq ' (In)?Release(\.gpg)?$' /srv/www/apt/dists/stable/Release && ko "Release liste un Release ou une signature"
unset APT_GPG_KEY
for f in dists/stable/InRelease dists/stable/Release dists/stable/Release.gpg \
	dists/stable/main/binary-amd64/Packages dists/stable/main/binary-arm64/Packages \
	dists/stable/main/binary-armhf/Packages relais.asc pool/main/r/relais-agent/relais-agent_0.9.1_amd64.deb; do
	[[ -f "/srv/www/apt/$f" ]] || ko "dépôt : $f absent"
done
cp -a /srv/www/apt /srv/www/apt-altere
sed -i 's/^\( [0-9a-f]\{8\}\)[0-9a-f]/\1z/' /srv/www/apt-altere/dists/stable/InRelease
python3 -m http.server -d /srv/www -b 127.0.0.1 8080 >/dev/null 2>&1 &
for _ in $(seq 50); do curl -fs -o /dev/null http://127.0.0.1:8080/apt/relais.asc && break; sleep 0.1; done

# install.sh avec l'empreinte de la clé d'essai figée à la place de la vraie.
sed "s/^EMPREINTE_APT=.*/EMPREINTE_APT=$fpr/" /src/deploy/install.sh >/tmp/install-essai.sh
grep -q "^EMPREINTE_APT=$fpr\$" /tmp/install-essai.sh || ko "EMPREINTE_APT absente d'install.sh"
sed "s/^EMPREINTE_APT=.*/EMPREINTE_APT=${fpr//?/A}/" /src/deploy/install.sh >/tmp/install-faux.sh

if SCRIPT=/tmp/install-faux.sh RELAIS_INSTALL_APT=http://127.0.0.1:8080/apt installer --non-interactif; then
	ko "clé du dépôt à l'empreinte inattendue acceptée"
fi
grep -q 'empreinte' /tmp/sortie || ko "empreinte fausse non expliquée"
if SCRIPT=/tmp/install-essai.sh RELAIS_INSTALL_APT=http://127.0.0.1:8080/apt-altere installer --non-interactif; then
	ko "dépôt altéré accepté"
fi
[[ "$(version_installee)" == 0.9.0 ]] || ko "paquet changé par un dépôt altéré"
SCRIPT=/tmp/install-essai.sh RELAIS_INSTALL_APT=http://127.0.0.1:8080/apt installer --non-interactif ||
	ko "installation depuis le dépôt APT"
[[ "$(version_installee)" == 0.9.1 ]] || ko "relais-agent 0.9.1 non installé depuis le dépôt"
grep -q '^Signed-By: /etc/apt/keyrings/relais.asc$' /etc/apt/sources.list.d/relais.sources || ko "relais.sources"
[[ "$(droits /etc/apt/keyrings/relais.asc)" == "root:root 644" ]] || ko "droits de la clé du dépôt"
avant=$(instantane)
SCRIPT=/tmp/install-essai.sh RELAIS_INSTALL_APT=http://127.0.0.1:8080/apt installer --non-interactif ||
	ko "deuxième passage depuis le dépôt"
[[ "$(instantane)" == "$avant" ]] || ko "deuxième passage depuis le dépôt : changement"
ok "dépôt APT : signature acceptée, empreinte et altération refusées"

# --- Release : paquet authentifié par l'index signé du dépôt APT -------------------

# Le .deb vient de la Release, son empreinte de l'index signé (InRelease,
# clé figée dans install.sh) ; SHA256SUMS, non signé, n'est plus lu.
export GNUPGHOME=/tmp/gpg-essai
APT_GPG_KEY=$(gpg --batch --armor --export-secret-keys "$fpr")
export APT_GPG_KEY
unset GNUPGHOME
for v in 0.9.2 0.9.3; do
	/src/scripts/paquet.sh "$v" amd64 "$bin" /tmp/paquets >/tmp/sortie 2>&1 || ko "paquet $v"
done
APT_EMPREINTE_ATTENDUE=$fpr /src/scripts/depot-apt.sh /srv/www/apt \
	/tmp/paquets/relais-agent_0.9.2_amd64.deb /tmp/paquets/relais-agent_0.9.3_amd64.deb >/tmp/sortie 2>&1 ||
	ko "depot-apt.sh 0.9.2 0.9.3"
unset APT_GPG_KEY
cp /srv/www/apt/dists/stable/InRelease /srv/www/apt-altere/dists/stable/InRelease
sed -i 's/^\( [0-9a-f]\{8\}\)[0-9a-f]/\1z/' /srv/www/apt-altere/dists/stable/InRelease
mkdir -p /srv/api
for v in 0.9.2 0.9.3 0.9.4; do
	mkdir -p "/srv/rel/agent-$v"
	cp "/tmp/paquets/relais-agent_0.9.3_amd64.deb" "/srv/rel/agent-$v/relais-agent_${v}_amd64.deb"
done
cp /tmp/paquets/relais-agent_0.9.2_amd64.deb /srv/rel/agent-0.9.2/
# Une somme non signée qui dirait vrai ne suffit plus.
(cd /srv/rel/agent-0.9.4 && sha256sum relais-agent_0.9.4_amd64.deb >SHA256SUMS)
printf 'faux' >>/srv/rel/agent-0.9.3/relais-agent_0.9.3_amd64.deb
(cd /srv/rel/agent-0.9.3 && sha256sum relais-agent_0.9.3_amd64.deb >SHA256SUMS)
cat >/srv/api/releases.json <<'FIN'
[{"tag_name": "hub-9.9.9", "name": "Hub"}, {"tag_name": "agent-0.9.2", "name": "Agent"},
 {"tag_name": "agent-0.1.0", "name": "Agent"}]
FIN
# release <args…> : install.sh d'essai, paquet de la Release, index du dépôt servi.
release() {
	SCRIPT=/tmp/install-essai.sh RELAIS_INSTALL_DEPOT=file:///srv/rel RELAIS_INSTALL_RELEASES=file:///srv/api/releases.json \
		RELAIS_INSTALL_APT="${APT_ESSAI:-http://127.0.0.1:8080/apt}" installer --source release --non-interactif "$@"
}
if release --version 0.9.3; then ko "paquet différent de l'index signé accepté"; fi
grep -q "index signé" /tmp/sortie || ko "paquet différent de l'index non expliqué"
if release --version 0.9.4; then ko "paquet absent de l'index signé accepté (SHA256SUMS seul)"; fi
grep -q "absent de l'index signé" /tmp/sortie || ko "paquet absent de l'index non expliqué"
if APT_ESSAI=http://127.0.0.1:8080/apt-altere release --version 0.9.2; then ko "index altéré accepté"; fi
grep -q "signature" /tmp/sortie || ko "index altéré non expliqué"
if SCRIPT=/tmp/install-faux.sh RELAIS_INSTALL_DEPOT=file:///srv/rel RELAIS_INSTALL_APT=http://127.0.0.1:8080/apt \
	installer --source release --version 0.9.2 --non-interactif; then
	ko "Release vérifiée par une clé à l'empreinte inattendue"
fi
[[ "$(version_installee)" == 0.9.1 ]] || ko "paquet remplacé malgré un refus : $(version_installee)"
release || ko "installation depuis la dernière Release"
grep -q 'agent-0.9.2' /tmp/sortie || ko "dernière Release agent-* non choisie"
grep -q 'index signé du dépôt APT' /tmp/sortie || ko "vérification par l'index signé non annoncée"
[[ "$(version_installee)" == 0.9.2 ]] || ko "relais-agent 0.9.2 non installé depuis la Release"
ok "Release : dernière agent-*, paquet authentifié par l'index signé du dépôt APT"

# --- désinstallation -------------------------------------------------------------------

# Faux nmcli à la place du vrai (apt-get lance les scripts du paquet avec
# PATH=/usr/sbin:/usr/bin:/sbin:/bin) : NetworkManager ne tourne pas dans le
# conteneur. Il note les appels et connaît relais-wifi, montée au démarrage.
[[ -e /usr/bin/nmcli ]] && mv /usr/bin/nmcli /usr/bin/nmcli.vrai
cat >/usr/bin/nmcli <<'FIN'
#!/bin/sh
printf '%s\n' "$*" >>/tmp/nmcli-appels
case "$*" in
*"connection show"*) printf 'relais-wifi\nrelais-site-eth0\n' ;;
esac
FIN
chmod 0755 /usr/bin/nmcli
: >/tmp/nmcli-appels
installer --desinstaller || ko "désinstallation"
installe && ko "paquet resté installé"
grep -qx 'connection modify relais-wifi connection.autoconnect no' /tmp/nmcli-appels ||
	ko "relais-wifi encore montée au démarrage sans la garde : $(cat /tmp/nmcli-appels)"
grep -qx 'connection down relais-wifi' /tmp/nmcli-appels || ko "relais-wifi non descendue au retrait"
grep -qE 'delete|relais-site' /tmp/nmcli-appels && ko "retrait : connexion supprimée ou profil touché : $(cat /tmp/nmcli-appels)"
[[ ! -e /usr/bin/relais-agent ]] || ko "binaire resté"
[[ "$(cat /var/lib/relais/temoin)" == garde ]] || ko "/var/lib/relais touché"
grep -q '/var/lib/relais' /tmp/sortie || ko "conservation de /var/lib/relais non annoncée"
dpkg --purge relais-agent >/tmp/sortie 2>&1 || ko "purge"
[[ "$(cat /var/lib/relais/temoin)" == garde ]] || ko "/var/lib/relais touché par la purge"
grep -q '"jeton": "x"' /var/lib/relais/agent.json || ko "agent.json touché par la purge"
[[ -f /etc/relais/installation.json && -d /srv/relais/echange ]] || ko "installation.json ou échange touché par la purge"
getent passwd tech >/dev/null || ko "compte tech retiré"
grep -qE 'delete|relais-site' /tmp/nmcli-appels && ko "purge : connexion supprimée ou profil touché : $(cat /tmp/nmcli-appels)"
: >/tmp/nmcli-appels
installer --deb "$deb" --non-interactif || ko "réinstallation avant le retrait sans NetworkManager"
: >/tmp/nmcli-appels
dpkg -i "$deb" >/tmp/sortie 2>&1 || ko "mise à jour sur place"
grep -q relais-wifi /tmp/nmcli-appels && ko "mise à jour : relais-wifi touchée"
mv /usr/bin/nmcli /usr/bin/nmcli.essai
dpkg --remove relais-agent >/tmp/sortie 2>&1 || ko "retrait sans nmcli"
mv /usr/bin/nmcli.essai /usr/bin/nmcli
installer --desinstaller || ko "seconde désinstallation"
installer --deb "$deb" --non-interactif || ko "réinstallation après purge"
[[ "$(champ wifi_mdp)" == "$wifi" ]] || ko "secrets régénérés après purge"
[[ "$(grep '^tech:' /etc/shadow | cut -d: -f2)" == "$empreinte" ]] || ko "mot de passe de tech changé"
ok "désinstallation et purge qui gardent /var/lib/relais, Wi‑Fi de gestion coupé sans être supprimé"

echo "paquet, dépôt APT et install.sh OK"
