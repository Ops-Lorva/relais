package nm

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// attenteActivation bounds nmcli connection up (seconds): without a
// cable, the activation fails instead of waiting.
const attenteActivation = "15"

// pasRadio separates two reads of wlan0's state after the radio is
// switched on; a variable for the tests.
var pasRadio = 500 * time.Millisecond

// NetworkManager device states (GENERAL.STATE, numeric value, the same in
// every language).
const (
	etatIndisponible = 20 // ethernet without carrier
	etatDeconnecte   = 30
)

// PrioriteAuto is the autoconnect priority of the relais-* connections,
// NetworkManager's highest: at boot, the confirmed profile goes before a
// foreign connection (installer) left automatic on the same interface,
// without touching that one.
const PrioriteAuto = "999"

func horsPrefixe(nom string) bool { return !strings.HasPrefix(nom, Prefixe) }

func (n *nmcli) Connexions(ctx context.Context) ([]Connexion, error) {
	sortie, err := n.x.Lancer(ctx, "nmcli", "-t", "-f", "NAME,TYPE,DEVICE,ACTIVE", "connection", "show")
	if err != nil {
		return nil, err
	}
	var l []Connexion
	for _, champs := range lignesTerse(sortie) {
		if len(champs) < 4 || horsPrefixe(champs[0]) {
			continue
		}
		l = append(l, Connexion{Nom: champs[0], Type: champs[1], Interface: champs[2], Active: champs[3] == "yes"})
	}
	return l, nil
}

func (n *nmcli) Etrangeres(ctx context.Context) ([]Connexion, error) {
	sortie, err := n.x.Lancer(ctx, "nmcli", "-t", "-f", "NAME,UUID,TYPE,DEVICE", "connection", "show", "--active")
	if err != nil {
		return nil, err
	}
	var l []Connexion
	for _, champs := range lignesTerse(sortie) {
		if len(champs) < 4 || !horsPrefixe(champs[0]) || champs[1] == "" {
			continue
		}
		l = append(l, Connexion{Nom: champs[0], UUID: champs[1], Type: champs[2], Interface: champs[3], Active: true})
	}
	return l, nil
}

func (n *nmcli) Reprendre(ctx context.Context, uuid string) error {
	if uuid == "" {
		return errors.New("connexion sans UUID")
	}
	_, err := n.x.Lancer(ctx, "nmcli", "--wait", attenteActivation, "connection", "up", "uuid", uuid)
	return err
}

func (n *nmcli) existe(ctx context.Context, nom string) (bool, error) {
	sortie, err := n.x.Lancer(ctx, "nmcli", "-t", "-f", "NAME", "connection", "show")
	if err != nil {
		return false, err
	}
	for _, champs := range lignesTerse(sortie) {
		if len(champs) > 0 && champs[0] == nom {
			return true, nil
		}
	}
	return false, nil
}

func (n *nmcli) Poser(ctx context.Context, s Spec) error {
	if horsPrefixe(s.Nom) {
		return ErrHorsPrefixe
	}
	existe, err := n.existe(ctx, s.Nom)
	if err != nil {
		return err
	}
	// Access point key: NetworkManager keeps the already recorded secret when
	// a modification brings none, and then asks for nothing at activation
	// (the passwd-file is ignored). A key that changes therefore only applies
	// by recreating the connection.
	if existe && s.Type == "wifi-ap" && !n.cleEnregistree(ctx, s.Nom, s.MotDePasse) {
		if _, err = n.x.Lancer(ctx, "nmcli", "connection", "delete", s.Nom); err != nil {
			return err
		}
		existe = false
	}
	if _, err = n.x.Lancer(ctx, "nmcli", argumentsPoser(s, existe)...); err != nil {
		return err
	}
	if s.Type == "wifi-ap" {
		n.mu.Lock()
		n.cles[s.Nom] = s.MotDePasse
		n.mu.Unlock()
	}
	return nil
}

// cleEnregistree says whether NetworkManager already holds key cle for
// connection nom. The key read only goes through nmcli's output, never
// through its arguments; an impossible read counts as "no".
func (n *nmcli) cleEnregistree(ctx context.Context, nom, cle string) bool {
	sortie, err := n.x.Lancer(ctx, "nmcli", "-s", "-g", "802-11-wireless-security.psk", "connection", "show", nom)
	if err != nil {
		return false
	}
	// -g escapes ":" and "\" with a backslash.
	lue := strings.NewReplacer(`\:`, ":", `\\`, `\`).Replace(strings.TrimRight(string(sortie), "\r\n"))
	return lue == cle
}

func (n *nmcli) Activer(ctx context.Context, nom string) error {
	if horsPrefixe(nom) {
		return ErrHorsPrefixe
	}
	args := []string{"--wait", attenteActivation, "connection", "up", nom}
	n.mu.Lock()
	cle, ok := n.cles[nom]
	n.mu.Unlock()
	if ok {
		if err := n.allumerWifi(ctx); err != nil {
			return err
		}
		fichier, effacer, err := ecrireCle(cle)
		if err != nil {
			return err
		}
		defer effacer()
		args = append(args, "passwd-file", fichier)
	}
	if _, err := n.x.Lancer(ctx, "nmcli", args...); err != nil {
		return err
	}
	if ok {
		if err := n.wpa2Seul(ctx); err != nil {
			log.Printf("Wi‑Fi de gestion : annonce WPA2 seule non posée : %v", err)
		}
	}
	return nil
}

// wpa_supplicant's D-Bus service and its root object.
const (
	supplicant       = "fi.w1.wpa_supplicant1"
	objetSupplicant  = "/fi/w1/wpa_supplicant1"
	gestionWPA2Seule = "WPA-PSK"
)

var (
	cheminDBus  = regexp.MustCompile(`^o "(/[^"]+)"`)
	gestionCles = regexp.MustCompile(`"key_mgmt" s "([^"]*)"`)
)

// wpa2Seul makes the access point advertise WPA-PSK key management only.
// NetworkManager always adds WPA-PSK-SHA256, even without frame protection
// (pmf disable); on a chip that does not support it (the Pi 3's
// brcmfmac), iOS abandons the WPA exchange at the third message and shows
// "incorrect password". NetworkManager has no setting to remove it: the
// network is fixed in wpa_supplicant, through D-Bus (netdev group), then
// resumed. No effect if the advertisement is already right.
func (n *nmcli) wpa2Seul(ctx context.Context) error {
	bus := func(args ...string) (string, error) {
		sortie, err := n.x.Lancer(ctx, "busctl", args...)
		return strings.TrimSpace(string(sortie)), err
	}
	objet := func(sortie string) string {
		if m := cheminDBus.FindStringSubmatch(sortie); m != nil && m[1] != "/" {
			return m[1]
		}
		return ""
	}
	sortie, err := bus("call", supplicant, objetSupplicant, supplicant, "GetInterface", "s", InterfaceWifi)
	if err != nil {
		return err
	}
	iface := objet(sortie)
	if iface == "" {
		return errors.New("interface inconnue de wpa_supplicant")
	}
	if sortie, err = bus("get-property", supplicant, iface, supplicant+".Interface", "CurrentNetwork"); err != nil {
		return err
	}
	reseau := objet(sortie)
	if reseau == "" {
		return errors.New("pas de réseau courant")
	}
	if sortie, err = bus("get-property", supplicant, reseau, supplicant+".Network", "Properties"); err != nil {
		return err
	}
	if m := gestionCles.FindStringSubmatch(sortie); m != nil && m[1] == gestionWPA2Seule {
		return nil
	}
	if _, err = bus("set-property", supplicant, reseau, supplicant+".Network", "Properties", "a{sv}", "1", "key_mgmt", "s", gestionWPA2Seule); err != nil {
		return err
	}
	if _, err = bus("call", supplicant, iface, supplicant+".Interface", "Disconnect"); err != nil {
		return err
	}
	_, err = bus("call", supplicant, iface, supplicant+".Interface", "SelectNetwork", "o", reseau)
	return err
}

// allumerWifi switches the Wi‑Fi radio on before an access point: when
// off (fresh image, nmcli radio wifi off), NetworkManager finds no device
// for it. wlan0 stays unavailable for a moment afterwards: waited for up
// to 10 s; an unreadable state is not waited for.
func (n *nmcli) allumerWifi(ctx context.Context) error {
	if _, err := n.x.Lancer(ctx, "nmcli", "radio", "wifi", "on"); err != nil {
		return err
	}
	for range 20 {
		sortie, err := n.x.Lancer(ctx, "nmcli", "-g", "GENERAL.STATE", "device", "show", InterfaceWifi)
		if err != nil {
			return nil
		}
		etat, _, _ := strings.Cut(strings.TrimSpace(string(sortie)), " ")
		if e, err := strconv.Atoi(etat); err != nil || e != etatIndisponible {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pasRadio):
		}
	}
	return nil
}

func (n *nmcli) EteindreRadio(ctx context.Context) error {
	_, err := n.x.Lancer(ctx, "nmcli", "radio", "wifi", "off")
	return err
}

// ecrireCle writes an access point's WPA key into a passwd-file (0600,
// private 0700 folder) for nmcli connection up; effacer overwrites then
// removes it. NetworkManager keeps the key received this way (system
// secret, user allowed to modify connections).
func ecrireCle(cle string) (fichier string, effacer func(), err error) {
	dossier, err := os.MkdirTemp("", "relais-nm-")
	if err != nil {
		return "", nil, err
	}
	effacer = func() {
		if f, err := os.OpenFile(fichier, os.O_WRONLY, 0); err == nil {
			if info, err := f.Stat(); err == nil {
				f.Write(make([]byte, info.Size()))
				f.Sync()
			}
			f.Close()
		}
		os.RemoveAll(dossier)
	}
	fichier = filepath.Join(dossier, "cle")
	// nmcli reads "\\" as a backslash and strips unescaped spaces at the
	// start and end of a value.
	echappee := strings.NewReplacer(`\`, `\\`, " ", `\ `).Replace(cle)
	if err := os.WriteFile(fichier, []byte("802-11-wireless-security.psk:"+echappee+"\n"), 0o600); err != nil {
		effacer()
		return "", nil, err
	}
	return fichier, effacer, nil
}

func (n *nmcli) Desactiver(ctx context.Context, nom string) error {
	if horsPrefixe(nom) {
		return ErrHorsPrefixe
	}
	_, err := n.x.Lancer(ctx, "nmcli", "connection", "down", nom)
	return err
}

func (n *nmcli) Automatique(ctx context.Context, nom string, auto bool) error {
	if horsPrefixe(nom) {
		return ErrHorsPrefixe
	}
	a := []string{"connection", "modify", nom, "connection.autoconnect", oui(auto)}
	if auto {
		a = append(a, "connection.autoconnect-priority", PrioriteAuto)
	}
	_, err := n.x.Lancer(ctx, "nmcli", a...)
	return err
}

func (n *nmcli) Liens(ctx context.Context) ([]Lien, error) {
	sortie, err := n.x.Lancer(ctx, "nmcli", "-t", "-f", "GENERAL.DEVICE,GENERAL.TYPE,GENERAL.STATE,IP4.ADDRESS", "device", "show")
	if err != nil {
		return nil, err
	}
	var l []Lien
	var courant *Lien
	etat := 0
	finir := func() {
		if courant != nil && (courant.Type == "ethernet" || courant.Type == "wifi") {
			courant.Porteuse = etat >= etatDeconnecte
			l = append(l, *courant)
		}
		courant, etat = nil, 0
	}
	for _, champs := range lignesTerse(sortie) {
		if len(champs) < 2 {
			continue
		}
		cle, val := champs[0], champs[1]
		switch {
		case cle == "GENERAL.DEVICE":
			finir()
			courant = &Lien{Interface: val}
		case courant == nil:
		case cle == "GENERAL.TYPE":
			courant.Type = val
		case cle == "GENERAL.STATE":
			etat, _ = strconv.Atoi(strings.Fields(val + " ")[0])
		case strings.HasPrefix(cle, "IP4.ADDRESS"):
			courant.Adresses = append(courant.Adresses, val)
		}
	}
	finir()
	return l, nil
}

func (n *nmcli) Joindre(ctx context.Context, iface, adresse string) (bool, error) {
	if _, err := n.x.Lancer(ctx, "ping", "-n", "-q", "-c", "1", "-W", "1", "-I", iface, adresse); err == nil {
		return true, nil
	}
	// A gateway that does not answer ping still answers the ARP the ping
	// triggered.
	sortie, err := n.x.Lancer(ctx, "ip", "neigh", "show", "to", adresse, "dev", iface)
	if err != nil {
		return false, err
	}
	s := string(sortie)
	return strings.Contains(s, "lladdr") && !strings.Contains(s, "FAILED") && !strings.Contains(s, "INCOMPLETE"), nil
}

func (n *nmcli) Clients(ctx context.Context, iface string) (int, error) {
	sortie, err := n.x.Lancer(ctx, "iw", "dev", iface, "station", "dump")
	if err != nil {
		return 0, err
	}
	c := 0
	sc := bufio.NewScanner(bytes.NewReader(sortie))
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "Station ") {
			c++
		}
	}
	return c, sc.Err()
}

// argumentsPoser returns the arguments of nmcli connection add (existe
// false) or modify. All properties are set again: a modification
// inherits nothing. An access point's key is emptied: it never goes as an
// argument, Activer puts it back through passwd-file.
func argumentsPoser(s Spec, existe bool) []string {
	var a []string
	switch {
	case existe:
		a = []string{"connection", "modify", s.Nom, "connection.interface-name", s.Interface}
	case s.Type == "wifi-ap":
		a = []string{"connection", "add", "type", "wifi", "con-name", s.Nom, "ifname", s.Interface}
	default:
		a = []string{"connection", "add", "type", s.Type, "con-name", s.Nom, "ifname", s.Interface}
	}
	if s.Type == "vlan" {
		a = append(a, "vlan.parent", s.Parent, "vlan.id", strconv.Itoa(s.VLAN))
	}
	a = append(a, "connection.autoconnect", oui(s.Auto), "connection.autoconnect-priority", PrioriteAuto)
	if s.Type == "wifi-ap" {
		a = append(a, "wifi.mode", "ap", "wifi.ssid", s.SSID, "wifi.band", "bg")
	}
	methode := map[string]string{"dhcp": "auto", "fixe": "manual", "aucun": "disabled", "partage": "shared"}[s.Mode]
	var routes []string
	for _, r := range s.Routes {
		routes = append(routes, r.Reseau+" "+r.Via)
	}
	a = append(a,
		"ipv4.method", methode,
		"ipv4.addresses", strings.Join(s.Adresses, ","),
		"ipv4.gateway", s.Passerelle,
		"ipv4.never-default", oui(s.SansDefaut),
		"ipv4.dns", strings.Join(s.DNS, ","),
		"ipv4.routes", strings.Join(routes, ","),
	)
	switch s.Type {
	case "wifi-ap":
		a = append(a, "ipv6.method", "disabled",
			"wifi-sec.key-mgmt", "wpa-psk", "wifi-sec.proto", "rsn",
			"wifi-sec.pairwise", "ccmp", "wifi-sec.group", "ccmp",
			// brcmfmac (Raspberry Pi) refuses PMF in access point mode.
			"wifi-sec.pmf", "disable",
			"wifi-sec.psk-flags", "0", "wifi-sec.psk", "")
	case "vlan":
		a = append(a, "ethernet.mtu", strconv.Itoa(s.MTU))
	default:
		a = append(a, "ethernet.mtu", strconv.Itoa(s.MTU))
		if s.Vitesse == 0 {
			a = append(a, "ethernet.auto-negotiate", "yes", "ethernet.speed", "0", "ethernet.duplex", "")
		} else {
			a = append(a, "ethernet.auto-negotiate", "no", "ethernet.speed", strconv.Itoa(s.Vitesse), "ethernet.duplex", s.Duplex)
		}
	}
	return a
}

func oui(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// lignesTerse splits the output of nmcli -t: fields separated by ":",
// "\:" and "\\" escaped.
func lignesTerse(sortie []byte) [][]string {
	var l [][]string
	sc := bufio.NewScanner(bytes.NewReader(sortie))
	for sc.Scan() {
		ligne := sc.Text()
		if ligne == "" {
			continue
		}
		var champs []string
		var b strings.Builder
		for i := 0; i < len(ligne); i++ {
			switch c := ligne[i]; {
			case c == '\\' && i+1 < len(ligne):
				i++
				b.WriteByte(ligne[i])
			case c == ':':
				champs = append(champs, b.String())
				b.Reset()
			default:
				b.WriteByte(c)
			}
		}
		l = append(l, append(champs, b.String()))
	}
	return l
}
