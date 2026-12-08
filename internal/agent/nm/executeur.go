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

// attenteActivation borne nmcli connection up (secondes) : sans câble,
// l'activation échoue au lieu d'attendre.
const attenteActivation = "15"

// pasRadio sépare deux lectures de l'état de wlan0 après l'allumage de la
// radio ; une variable pour les tests.
var pasRadio = 500 * time.Millisecond

// États de périphérique NetworkManager (GENERAL.STATE, valeur numérique,
// la même dans toutes les langues).
const (
	etatIndisponible = 20 // ethernet sans porteuse
	etatDeconnecte   = 30
)

// PrioriteAuto est la priorité de montage automatique des connexions
// relais-*, la plus haute de NetworkManager : au démarrage, le profil
// confirmé passe devant une connexion étrangère (installateur) restée
// automatique sur la même interface, sans qu'on touche à celle-ci.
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
	// Clé d'un point d'accès : NetworkManager garde le secret déjà
	// enregistré quand une modification n'en apporte pas, et ne redemande
	// alors rien à l'activation (le passwd-file est ignoré). Une clé qui
	// change ne s'applique donc qu'en recréant la connexion.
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

// cleEnregistree dit si NetworkManager tient déjà la clé cle pour la
// connexion nom. La clé lue ne passe que par la sortie de nmcli, jamais
// par ses arguments ; une lecture impossible vaut « non ».
func (n *nmcli) cleEnregistree(ctx context.Context, nom, cle string) bool {
	sortie, err := n.x.Lancer(ctx, "nmcli", "-s", "-g", "802-11-wireless-security.psk", "connection", "show", nom)
	if err != nil {
		return false
	}
	// -g échappe « : » et « \ » par une barre oblique inverse.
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

// service D-Bus de wpa_supplicant et son objet racine.
const (
	supplicant       = "fi.w1.wpa_supplicant1"
	objetSupplicant  = "/fi/w1/wpa_supplicant1"
	gestionWPA2Seule = "WPA-PSK"
)

var (
	cheminDBus  = regexp.MustCompile(`^o "(/[^"]+)"`)
	gestionCles = regexp.MustCompile(`"key_mgmt" s "([^"]*)"`)
)

// wpa2Seul fait annoncer au point d'accès la seule gestion de clés
// WPA-PSK. NetworkManager y ajoute toujours WPA-PSK-SHA256, même sans
// protection des trames (pmf disable) ; sur une puce qui ne la gère pas
// (brcmfmac du Pi 3), iOS abandonne l'échange WPA au troisième message
// et affiche « mot de passe incorrect ». NetworkManager n'a pas de réglage
// pour l'enlever : le réseau est corrigé chez wpa_supplicant, par D-Bus
// (groupe netdev), puis repris. Sans effet si l'annonce est déjà bonne.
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

// allumerWifi allume la radio Wi‑Fi avant un point d'accès : éteinte
// (image fraîche, nmcli radio wifi off), NetworkManager ne trouve aucun
// appareil pour lui. wlan0 reste indisponible un instant après : attendu
// jusqu'à 10 s ; un état illisible n'est pas attendu.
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

// ecrireCle écrit la clé WPA d'un point d'accès dans un passwd-file
// (0600, dossier privé 0700) pour nmcli connection up ; effacer l'écrase
// puis le retire. NetworkManager garde la clé reçue ainsi (secret du
// système, utilisateur autorisé à modifier les connexions).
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
	// nmcli lit « \\ » comme une barre oblique inverse et retire les
	// espaces non échappés en début et fin de valeur.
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
	// Une passerelle qui ne répond pas au ping répond quand même à l'ARP
	// que le ping a déclenché.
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

// argumentsPoser rend les arguments de nmcli connection add (existe faux)
// ou modify. Toutes les propriétés sont reposées : une modification
// n'hérite de rien. La clé d'un point d'accès est vidée : elle ne passe
// jamais en argument, Activer la remet par passwd-file.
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
			// brcmfmac (Raspberry Pi) refuse PMF en point d'accès.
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

// lignesTerse découpe la sortie de nmcli -t : champs séparés par « : »,
// « \: » et « \\ » échappés.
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
