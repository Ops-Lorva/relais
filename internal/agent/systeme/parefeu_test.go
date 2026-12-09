package systeme

import (
	"flag"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var majDoree = flag.Bool("maj", false, "réécrire testdata/*.nft")

func valider_(t *testing.T, d Demande) validee {
	t.Helper()
	v, err := valider(d, nouvelleRacine(t))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// variantes : de quoi passer le générateur sur plusieurs demandes.
func variantes() map[string]Demande {
	defaut := demandeType()
	webNon := demandeType()
	webNon.WebReseauClient = "non"
	webNon.ReseauxPrives = []string{"100.64.0.0/24", "10.1.0.0/16", "fe80::/10"}
	return map[string]Demande{"defaut": defaut, "web-non": webNon}
}

func TestRegleDoree(t *testing.T) {
	for nom, d := range variantes() {
		obtenu := reglesParefeu(valider_(t, d))
		chemin := filepath.Join("testdata", nom+".nft")
		if *majDoree {
			os.WriteFile(chemin, []byte(obtenu), 0o644)
		}
		attendu, err := os.ReadFile(chemin)
		if err != nil {
			t.Fatal(err)
		}
		if obtenu != string(attendu) {
			t.Errorf("%s : règles différentes de %s :\n%s", nom, chemin, obtenu)
		}
	}
}

// chaine rend les lignes de la chaîne nom.
func chaine(t *testing.T, regles, nom string) []string {
	t.Helper()
	var lignes []string
	dedans := false
	for _, l := range strings.Split(regles, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case l == "chain "+nom+" {":
			dedans = true
		case dedans && l == "}":
			return lignes
		case dedans && l != "" && !strings.HasPrefix(l, "#"):
			lignes = append(lignes, l)
		}
	}
	t.Fatalf("chaîne %s absente :\n%s", nom, regles)
	return nil
}

// TestForwardInternetSeul : le Wi‑Fi de gestion sort sur internet ; ni le
// réseau du client (privé), ni les tunnels, ni rien d'entrant.
func TestForwardInternetSeul(t *testing.T) {
	for nom, d := range variantes() {
		regles := reglesParefeu(valider_(t, d))
		f := chaine(t, regles, "forward")
		veut := []string{
			"type filter hook forward priority filter; policy drop;",
			"ct state invalid drop",
			"ct state established,related accept",
			`oifname "relais0" drop`,
			`oifname "wg*" drop`,
			`iifname "wlan0" oifname != "wlan0" ip saddr 10.42.0.0/24 ip daddr != { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/3 } accept`,
		}
		if !slices.Equal(f, veut) {
			t.Errorf("%s : forward %q", nom, f)
		}
		if !strings.HasPrefix(regles, enTete+"table inet relais\ndelete table inet relais\n") {
			t.Errorf("%s : la table n'est pas remplacée d'un bloc", nom)
		}
		if strings.Count(regles, "table inet") != 3 || strings.Contains(regles, "flush ruleset") {
			t.Errorf("%s : touche à d'autres tables", nom)
		}
	}
}

// TestPublicRefuse : en entrée, hors de lo, du Wi‑Fi de gestion, du tunnel,
// des réponses et des messages de lien local, rien n'est accepté qui ne
// vienne d'un réseau privé ; et les ensembles privés ne contiennent rien de
// public.
func TestPublicRefuse(t *testing.T) {
	horsReseau := regexp.MustCompile(`^(iif "lo" accept|ct state established,related accept|iifname "wlan0" accept|iifname "relais0" tcp dport 22 accept|iifname "wg\*" tcp dport 22 accept|icmpv6 type \{ [a-z, -]+ \} ip6 hoplimit 255 accept|udp sport 67 udp dport 68 accept|ip6 saddr fe80::/10 udp sport 547 udp dport 546 accept)$`)
	for nom, d := range variantes() {
		regles := reglesParefeu(valider_(t, d))
		entree := chaine(t, regles, "input")
		if entree[0] != "type filter hook input priority filter; policy drop;" {
			t.Errorf("%s : politique d'entrée %q", nom, entree[0])
		}
		for _, l := range entree[1:] {
			if !strings.HasSuffix(l, "accept") || horsReseau.MatchString(l) {
				continue
			}
			if !strings.Contains(l, "ip saddr @prives4 ") && !strings.Contains(l, "ip6 saddr @prives6 ") {
				t.Errorf("%s : règle ouverte à tous : %q", nom, l)
			}
		}
		// Le tunnel est fermé après le port 22 : ses adresses privées
		// n'ouvrent rien d'autre.
		i := indexDe(entree, `iifname "relais0" tcp dport 22 accept`)
		if i < 0 || i+1 >= len(entree) || entree[i+1] != `iifname "relais0" drop` {
			t.Errorf("%s : tunnel pas fermé après le 22 : %q", nom, entree)
		}
		for _, e := range elements(t, regles) {
			p := netip.MustParsePrefix(e)
			if !nonPublic(p) {
				t.Errorf("%s : %s dans un ensemble privé", nom, e)
			}
		}
	}
}

// TestSSHParTunnelAdministration : les adresses des tunnels ne sont plus
// dans les réseaux privés ; SSH reste ouvert par un tunnel d'administration
// (wg*), et rien d'autre.
func TestSSHParTunnelAdministration(t *testing.T) {
	for nom, d := range variantes() {
		entree := chaine(t, reglesParefeu(valider_(t, d)), "input")
		if indexDe(entree, `iifname "wg*" tcp dport 22 accept`) < 0 {
			t.Errorf("%s : SSH fermé aux tunnels d'administration : %q", nom, entree)
		}
		n := 0
		for _, l := range entree {
			if strings.Contains(l, `"wg*"`) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s : %d règles wg* : %q", nom, n, entree)
		}
	}
}

func indexDe(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

func elements(t *testing.T, regles string) []string {
	t.Helper()
	var tout []string
	for _, m := range regexp.MustCompile(`elements = \{ ([^}]*) \}`).FindAllStringSubmatch(regles, -1) {
		tout = append(tout, strings.Split(m[1], ", ")...)
	}
	if len(tout) == 0 {
		t.Fatal("aucun élément")
	}
	return tout
}

func TestWebInterdit(t *testing.T) {
	d := demandeType()
	d.WebReseauClient = "non"
	regles := reglesParefeu(valider_(t, d))
	web := regexp.MustCompile(`dport (\{ )?[0-9, ]*\b(80|443)\b`)
	for _, l := range chaine(t, regles, "input") {
		if web.MatchString(l) {
			t.Errorf("80/443 ouvert sans le réglage : %q", l)
		}
	}
	d.WebReseauClient = "technicien"
	regles = reglesParefeu(valider_(t, d))
	if !strings.Contains(regles, "ip saddr @prives4 tcp dport { 80, 443 } accept") ||
		!strings.Contains(regles, "ip6 saddr @prives6 tcp dport { 80, 443 } accept") {
		t.Errorf("80/443 fermés en mode technicien :\n%s", regles)
	}
}

// TestReseauxAbsorbes : un réseau déjà couvert n'est pas répété (nft refuse
// les intervalles qui se chevauchent).
func TestReseauxAbsorbes(t *testing.T) {
	d := demandeType()
	d.ReseauxPrives = []string{"10.1.0.0/16", "10.1.2.0/24", "100.64.0.0/24", "100.64.0.0/24"}
	el := elements(t, reglesParefeu(valider_(t, d)))
	vus := map[string]int{}
	for _, e := range el {
		vus[e]++
	}
	if vus["10.1.0.0/16"] != 0 || vus["10.1.2.0/24"] != 0 || vus["100.64.0.0/24"] != 1 {
		t.Fatalf("éléments %v", el)
	}
}
