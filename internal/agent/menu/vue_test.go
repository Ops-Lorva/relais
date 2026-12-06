package menu

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// essaiStyle joue touches dans un terminal de taille et de style donnés.
func essaiStyle(t *testing.T, f *local.Faux, touches string, cols, lignes int, st style) string {
	t.Helper()
	var sortie bytes.Buffer
	m := nouveauMenu(f, strings.NewReader(touches), &sortie, "fr")
	m.st, m.e.st = st, st
	m.version = "1.0.1"
	m.taille = func() (int, int) { return cols, lignes }
	m.lancer = (&lancements{}).lancer
	if err := m.boucle(); err != nil {
		t.Fatal(err)
	}
	return sortie.String()
}

var sequenceANSI = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// pages découpe la sortie en écrans (un par effacement) sans séquences.
func pages(sortie string) [][]string {
	var p [][]string
	for _, e := range strings.Split(sortie, ansiEffacer)[1:] {
		var l []string
		for _, x := range strings.Split(strings.TrimSuffix(sequenceANSI.ReplaceAllString(e, ""), "\r\n"), "\r\n") {
			// \r ramène en début de ligne : seul le dernier tracé reste.
			l = append(l, x[strings.LastIndex(x, "\r")+1:])
		}
		p = append(p, l)
	}
	return p
}

// TestMenuPrincipalCharte : en-tête au nom du boîtier et version, trois
// lignes d'état, entrées groupées et repères, pied de page.
func TestMenuPrincipalCharte(t *testing.T) {
	f := faux()
	f.EtatBoitier.Ports[0].Repond = true
	f.EtatBoitier.Ports[0].Hostname = "SW-ATELIER"
	f.LesScripts = &moteurFaux{liste: []scripts.Script{scriptVLAN, scriptConfig}, cles: []scripts.Cle{{Empreinte: "SHA256:x"}}}
	p := pages(essaiStyle(t, f, "q", 80, 24, style{utf8: true}))
	ecran := strings.Join(p[0], "\n")
	attendu := []string{
		" relais-04 ", "v1.0.1",
		" + Hub      en ligne · tunnel",
		" + Réseau   atelier 192.0.2.3",
		" + Console  console1 SW-ATELIER",
		" Équipement",
		" ▌1 Console", "1 port",
		"  2 Scripts", "2 · 1 clé",
		"  3 Fichiers",
		" Réseau",
		"  4 Profils", "atelier",
		"  5 Scan", "  6 Capture",
		" Boîtier", "  7 Hub", "  8 Shell",
		" ↑↓ Entrée · 1-8 · q quitter",
	}
	for _, s := range attendu {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent :\n%s", s, ecran)
		}
	}
	// L'ordre des groupes et des entrées.
	ordre := []string{"Équipement", "1 Console", "2 Scripts", "3 Fichiers", "4 Profils", "5 Scan", "6 Capture", "Boîtier", "7 Hub", "8 Shell", "q quitter"}
	for i := 1; i < len(ordre); i++ {
		if strings.Index(ecran, ordre[i-1]) > strings.Index(ecran, ordre[i]) {
			t.Errorf("%q avant %q :\n%s", ordre[i], ordre[i-1], ecran)
		}
	}
}

// TestLignesEtat : mêmes mots et mêmes seuils que la page locale.
func TestLignesEtat(t *testing.T) {
	cas := []struct {
		nom     string
		regler  func(*local.Faux)
		attendu []string
	}{
		{"non rattaché", func(f *local.Faux) { f.EtatHub = local.EtatHub{Nom: "relais-04"} }, []string{"- Hub      non rattaché"}},
		{"hors ligne", func(f *local.Faux) { f.EtatHub.EnLigne = false }, []string{"x Hub      hors ligne"}},
		{"secours", func(f *local.Faux) { f.EtatHub.Chemin = "secours" }, []string{"+ Hub      en ligne · secours HTTPS"}},
		{"essai", func(f *local.Faux) {
			f.ListeProfils = agentproto.Profils{Liste: []agentproto.Profil{{Nom: "chantier"}}}
			f.EtatProfil = agentproto.ProfilEtat{Nom: "chantier", Etat: "essai"}
		}, []string{"! Réseau   chantier 192.0.2.3 · en essai"}},
		{"sans adresse", func(f *local.Faux) { f.EtatBoitier.Reseau = agentproto.Reseau{} }, []string{"x Réseau   sans adresse"}},
		{"sans adaptateur", func(f *local.Faux) { f.EtatBoitier.Ports = nil }, []string{"- Console  aucun adaptateur"}},
		{"adaptateur absent", func(f *local.Faux) { f.EtatBoitier.Ports[0].Adaptateur = false }, []string{"- Console  aucun adaptateur"}},
		{"muet", func(f *local.Faux) {}, []string{"x Console  console1 équipement muet"}},
		{"deux ports", func(f *local.Faux) {
			f.EtatBoitier.Ports[0].Repond, f.EtatBoitier.Ports[0].Hostname = true, "SW-A"
			f.EtatBoitier.Ports = append(f.EtatBoitier.Ports, agentproto.Port{ID: "console2", Adaptateur: true, Repond: true})
		}, []string{"+ Console  console1 SW-A · console2", "2 ports"}},
	}
	for _, c := range cas {
		f := faux()
		c.regler(f)
		ecran := strings.Join(pages(essaiStyle(t, f, "q", 80, 24, style{utf8: true}))[0], "\n")
		for _, s := range c.attendu {
			if !strings.Contains(ecran, s) {
				t.Errorf("%s : %q absent :\n%s", c.nom, s, ecran)
			}
		}
	}
}

// TestCouleursMenu : pastilles aux couleurs du hub, ligne choisie en
// accent (barre et texte), sans pavé inverse, fond du terminal intact.
func TestCouleursMenu(t *testing.T) {
	f := faux()
	f.EtatProfil = agentproto.ProfilEtat{Nom: "atelier", Etat: "essai"}
	sortie := essaiStyle(t, f, "q", 80, 24, style{couleurs: 24, utf8: true})
	vert, orange, rouge := "\x1b[38;2;53;191;110m●", "\x1b[38;2;240;179;58m●", "\x1b[38;2;232;98;98m●"
	for _, s := range []string{vert, orange, rouge, "\x1b[38;2;76;168;224m▌1 Console", "\x1b[48;2;244;210;60m"} {
		if !strings.Contains(sortie, s) {
			t.Errorf("%q absent :\n%q", s, sortie)
		}
	}
	if strings.Contains(sortie, ansiInverse) {
		t.Errorf("vidéo inverse en couleur :\n%q", sortie)
	}
	// Seul le ruban porte un fond.
	if n := strings.Count(sortie, "\x1b[48;"); n != 1 {
		t.Errorf("%d fonds colorés, 1 attendu (ruban)", n)
	}
}

// TestMenuSansCouleur : NO_COLOR ; aucune couleur, sélection en vidéo
// inverse comme avant, pastilles en signes.
func TestMenuSansCouleur(t *testing.T) {
	sortie := essaiStyle(t, faux(), "q", 80, 24, styleDepuis(envDe(map[string]string{"TERM": "xterm-256color", "NO_COLOR": "1", "LANG": "fr_FR.UTF-8"})))
	if regexp.MustCompile(`\x1b\[(3|4|9)[0-9;]*m`).MatchString(sortie) {
		t.Errorf("couleur émise :\n%q", sortie)
	}
	for _, s := range []string{ansiInverse + "1 Console", " + Hub"} {
		if !strings.Contains(sortie, s) {
			t.Errorf("%q absent :\n%q", s, sortie)
		}
	}
}

// TestMenuASCII : locale non UTF-8 ; aucun symbole hors ASCII ajouté
// par le menu.
func TestMenuASCII(t *testing.T) {
	sortie := essaiStyle(t, faux(), "\x1b[B2\x1b[B\rq", 80, 24, styleDepuis(envDe(map[string]string{"TERM": "xterm", "LANG": "C"})))
	for _, s := range []string{"●", "▌", "·", "↑", "↓", "›", "…"} {
		if strings.Contains(sortie, s) {
			t.Errorf("%q dans la sortie ASCII :\n%s", s, sortie)
		}
	}
	for _, s := range []string{" >1 Console", "^v Entrée - 1-8 - q quitter", "* Hub      en ligne - tunnel"} {
		if !strings.Contains(sequenceANSI.ReplaceAllString(sortie, ""), s) {
			t.Errorf("%q absent :\n%s", s, sequenceANSI.ReplaceAllString(sortie, ""))
		}
	}
}

// TestLargeur40 : à 40 colonnes, aucune ligne du menu ni des sous-écrans
// ne dépasse ; à 12 lignes, le menu tient sans déborder.
func TestLargeur40(t *testing.T) {
	f, _ := fauxScripts()
	f.EtatBoitier.Ports[0].Hostname = "SW-COEUR-BATIMENT-B-ETAGE-3"
	f.EtatHub.Nom = "relais-du-batiment-principal-04"
	f.ListeProfils = agentproto.Profils{Liste: []agentproto.Profil{{Nom: "atelier"}}}
	for _, haut := range []int{12, 24} {
		// Menu, chaque sous-écran à liste, retour.
		for _, touches := range []string{"q", "1q", "2q", "4q", "5q", "6q", "7q"} {
			for i, p := range pages(essaiStyle(t, f, touches+"q", 40, haut, style{utf8: true})) {
				if len(p) > haut {
					t.Errorf("%dx%d %q page %d : %d lignes\n%s", 40, haut, touches, i, len(p), strings.Join(p, "\n"))
				}
				for _, l := range p {
					if largeur(l) > 40 {
						t.Errorf("%dx%d %q page %d : %q dépasse (%d)", 40, haut, touches, i, l, largeur(l))
					}
				}
			}
		}
	}
	// À 12 lignes, les huit entrées restent visibles sur le menu.
	p := pages(essaiStyle(t, faux(), "q", 40, 12, style{utf8: true}))[0]
	ecran := strings.Join(p, "\n")
	for _, s := range []string{"1 Console", "8 Shell", "q quitter"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent à 40x12 :\n%s", s, ecran)
		}
	}
}

// TestLargeurPlafonnee : un grand terminal n'étire pas le menu.
func TestLargeurPlafonnee(t *testing.T) {
	for _, p := range pages(essaiStyle(t, faux(), "q", 140, 40, style{utf8: true})) {
		if len(p) == 1 && p[0] == "" {
			continue // effacement final
		}
		for _, l := range p {
			if largeur(l) > largeurMax {
				t.Errorf("%q dépasse %d", l, largeurMax)
			}
		}
		if !strings.Contains(p[0], "v1.0.1") || largeur(p[0]) != largeurMax {
			t.Errorf("en-tête : %q", p[0])
		}
	}
}

// TestDefilement : une longue liste défile autour de la ligne choisie.
func TestDefilement(t *testing.T) {
	f := faux()
	var liste []scripts.Script
	for i := range 30 {
		s := scriptMaison
		s.Slug, s.Nom = s.Slug+string(rune('a'+i)), "Script "+string(rune('A'+i%26))+string(rune('a'+i))
		liste = append(liste, s)
	}
	f.LesScripts = &moteurFaux{liste: liste}
	bas := strings.Repeat("\x1b[B", 20)
	p := pages(essaiStyle(t, f, "2"+bas+"qq", 80, 24, style{utf8: true}))
	vue := false
	for _, e := range p {
		if strings.Contains(strings.Join(e, "\n"), "▌21 ") {
			vue = true
			if len(e) > 24 {
				t.Errorf("%d lignes :\n%s", len(e), strings.Join(e, "\n"))
			}
		}
	}
	if !vue {
		t.Fatalf("ligne 21 jamais visible :\n%s", strings.Join(p[len(p)-3], "\n"))
	}
}

// tamponSur est un tampon partagé entre le menu et le test.
type tamponSur struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *tamponSur) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.Write(p)
}

func (t *tamponSur) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.String()
}

// TestRedimensionnement : SIGWINCH redessine l'écran à la nouvelle
// taille, sans touche.
func TestRedimensionnement(t *testing.T) {
	lecture, ecriture := io.Pipe()
	var sortie tamponSur
	m := nouveauMenu(faux(), lecture, &sortie, "fr")
	var mu sync.Mutex
	cols := 80
	m.taille = func() (int, int) { mu.Lock(); defer mu.Unlock(); return cols, 24 }
	redim := make(chan os.Signal, 1)
	m.l.redim = redim
	fini := make(chan error)
	go func() { fini <- m.boucle() }()
	attendre := func(n int) {
		t.Helper()
		for delai := time.Now().Add(5 * time.Second); strings.Count(sortie.String(), ansiEffacer) < n; {
			if time.Now().After(delai) {
				t.Fatalf("%d écrans attendus :\n%q", n, sortie.String())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	attendre(1)
	mu.Lock()
	cols = 40
	mu.Unlock()
	redim <- os.Interrupt
	attendre(2)
	p := pages(sortie.String())
	if largeur(p[0][0]) != largeurMax || largeur(p[1][0]) != 40 {
		t.Errorf("en-têtes : %q puis %q", p[0][0], p[1][0])
	}
	io.WriteString(ecriture, "q")
	if err := <-fini; err != nil {
		t.Fatal(err)
	}
}

// TestMessagesAPastille : succès et erreur portent une pastille.
func TestMessagesAPastille(t *testing.T) {
	f := faux()
	f.ListeProfils = agentproto.Profils{Liste: []agentproto.Profil{{Nom: "atelier"}}}
	sortie := essaiStyle(t, f, "411\rq", 80, 24, style{couleurs: 24, utf8: true})
	if !strings.Contains(sortie, "\x1b[38;2;53;191;110m●"+ansiNormal+" Profil atelier en essai") {
		t.Errorf("succès sans pastille verte :\n%q", sortie)
	}
	sortie = essaiStyle(t, faux(), "6\rq", 80, 24, style{couleurs: 24, utf8: true})
	if !strings.Contains(sortie, "\x1b[38;2;232;98;98m●"+ansiNormal+" Erreur : ") {
		t.Errorf("erreur sans pastille rouge :\n%q", sortie)
	}
}

// TestEtapesCommeLeHub : ✓ faite, pastille orange en cours, ✗ en échec,
// ○ à venir.
func TestEtapesCommeLeHub(t *testing.T) {
	m := &menu{langue: "fr", st: style{couleurs: 24, utf8: true}}
	s := scripts.Script{Manifeste: scriptVLAN.Manifeste}
	for _, c := range []struct {
		e       agentproto.ExecutionEtat
		attendu string
	}{
		{agentproto.ExecutionEtat{Etape: 1, Statut: "ok", Message: "VLAN 20 créé"}, "\x1b[38;2;53;191;110m✓\x1b[0m 1. Créer le VLAN · VLAN 20 créé"},
		{agentproto.ExecutionEtat{Etape: 1, Statut: "encours"}, "\x1b[38;2;240;179;58m●\x1b[0m 1. Créer le VLAN · en cours"},
		{agentproto.ExecutionEtat{Etape: 1, Statut: "ko", Message: "refusé"}, "\x1b[38;2;232;98;98m✗\x1b[0m 1. Créer le VLAN · échec · refusé"},
		{agentproto.ExecutionEtat{Etape: 2}, "\x1b[38;2;147;163;174m○\x1b[0m 2. Étape 2 · à venir"},
	} {
		if got := m.ligneEtape(s, c.e); got != c.attendu {
			t.Errorf("%q, attendu %q", got, c.attendu)
		}
	}
}

// TestFichiersAlignes : noms à gauche, tailles alignées à droite.
func TestFichiersAlignes(t *testing.T) {
	f := faux()
	f.Contenus = map[string]map[string][]byte{"echange": {"a.txt": []byte("x"), "config-longue.txt": bytes.Repeat([]byte("x"), 2048)}}
	ecran := strings.Join(pages(essaiStyle(t, f, "3exit\rq", 80, 24, style{utf8: true}))[1], "\n")
	for _, s := range []string{"  a.txt                  1 o", "  config-longue.txt  2.0 Kio", "  scp … tech@192.0.2.3:echange/"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent :\n%s", s, ecran)
		}
	}
}

// TestConsoleSuitLaTaille : redimensionné pendant la console, le terminal
// de la console prend la nouvelle taille.
func TestConsoleSuitLaTaille(t *testing.T) {
	f := faux()
	term := nouveauTerminalFaux()
	f.OuvrirConsole = func(string) (local.Terminal, error) { return term, nil }
	lecture, ecriture := io.Pipe()
	var sortie tamponSur
	m := nouveauMenu(f, lecture, &sortie, "fr")
	cols := 80
	var mu sync.Mutex
	m.taille = func() (int, int) { mu.Lock(); defer mu.Unlock(); return cols, 24 }
	redim := make(chan os.Signal, 1)
	m.l.redim = redim
	fini := make(chan error)
	go func() { fini <- m.boucle() }()
	io.WriteString(ecriture, "11")
	for delai := time.Now().Add(5 * time.Second); !strings.Contains(sortie.String(), "sw-atelier#"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(delai) {
			t.Fatalf("console non ouverte :\n%q", sortie.String())
		}
	}
	mu.Lock()
	cols = 132
	mu.Unlock()
	redim <- os.Interrupt
	for delai := time.Now().Add(5 * time.Second); term.tailles() == ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(delai) {
			t.Fatal("taille non transmise")
		}
	}
	if got := term.tailles(); got != "132x24" {
		t.Errorf("tailles : %q", got)
	}
	io.WriteString(ecriture, "\r~.q")
	ecriture.Close()
	if err := <-fini; err != nil {
		t.Fatal(err)
	}
}

// TestPlier : coupe aux espaces, garde les colonnes et le retrait, coupe
// un mot trop long.
func TestPlier(t *testing.T) {
	for _, c := range []struct {
		s       string
		n       int
		attendu []string
	}{
		{"Voisin      sw-atelier.example Gi1/0/48 (lldp)", 40, []string{"Voisin      sw-atelier.example Gi1/0/48", "(lldp)"}},
		{"  un deux trois quatre cinq six", 14, []string{"  un deux", "  trois quatre", "  cinq six"}},
		{"court", 40, []string{"court"}},
		{"/var/lib/relais/captures/20261206-101500-eth0.pcapng", 20, []string{"/var/lib/relais/capt", "ures/20261206-101500", "-eth0.pcapng"}},
	} {
		if got := plier(c.s, c.n); strings.Join(got, "|") != strings.Join(c.attendu, "|") {
			t.Errorf("%q : %q", c.s, got)
		}
	}
}
