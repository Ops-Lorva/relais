package menu

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// moteurFaux is a test scripts engine: it records the requests and, when
// followed, replays etapes then lignes; reading the end signals fini (see
// apresOutil).
type moteurFaux struct {
	mu        sync.Mutex
	liste     []scripts.Script
	demandes  []scripts.Demande
	annulees  []string
	deposes   []string
	acceptees []string
	cles      []scripts.Cle
	etapes    []agentproto.ExecutionEtat
	lignes    []string
	fin       agentproto.ExecutionFin
	hist      []agentproto.ExecutionLocale
	fini      chan struct{}
	uneFois   sync.Once
}

var _ scripts.Moteur = (*moteurFaux)(nil)

func (f *moteurFaux) Lister(bool) []scripts.Script { return f.liste }

func (f *moteurFaux) Lancer(_ context.Context, d scripts.Demande) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The menu erases the secrets once the start has returned: copy.
	d.Secrets = maps.Clone(d.Secrets)
	f.demandes = append(f.demandes, d)
	return "l-1", nil
}

func (f *moteurFaux) Suivre(string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error) {
	etapes, lignes := make(chan agentproto.ExecutionEtat), make(chan string)
	go func() {
		defer close(lignes)
		defer close(etapes)
		for _, e := range f.etapes {
			etapes <- e
		}
		for _, l := range f.lignes {
			lignes <- l
		}
	}()
	return etapes, lignes, func() agentproto.ExecutionFin {
		f.uneFois.Do(func() {
			if f.fini != nil {
				close(f.fini)
			}
		})
		return f.fin
	}, nil
}

func (f *moteurFaux) Annuler(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.annulees = append(f.annulees, id)
	return nil
}

func (f *moteurFaux) Historique() []agentproto.ExecutionLocale { return f.hist }

func (f *moteurFaux) Valeurs(context.Context, string, string, string) ([]json.RawMessage, error) {
	return nil, nil
}

func (f *moteurFaux) DeposerLocal(identifiant string, zip io.Reader) (scripts.Script, error) {
	b, _ := io.ReadAll(zip)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deposes = append(f.deposes, identifiant+" : "+string(b))
	return scripts.Script{Slug: "maison", Version: "0.2", Nom: "Script maison", Local: true, Public: "technicien"}, nil
}

func (f *moteurFaux) ClesEnAttente() []scripts.Cle { return f.cles }

func (f *moteurFaux) AccepterCle(identifiant, empreinte string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acceptees = append(f.acceptees, identifiant+" : "+empreinte)
	return nil
}

var (
	scriptVLAN = scripts.Script{Slug: "vlan-ajout", Version: "1.0", Nom: "Ajouter un VLAN", Public: "technicien",
		Manifeste: manifeste.Manifeste{Nom: "Ajouter un VLAN", Public: "technicien", Besoin: []string{"equipement"},
			Etapes: []string{"Créer le VLAN"},
			Parametres: []manifeste.Parametre{
				{ID: "vlan", Type: "vlan", Libelle: "VLAN", Requis: true},
				{ID: "nom", Type: "texte", Libelle: "Nom du VLAN"},
				{ID: "mode", Type: "choix", Libelle: "Mode", Options: []string{"access", "trunk"}, Requis: true},
			}}}
	scriptConfig = scripts.Script{Slug: "recuperer-config", Version: "1.2", Nom: "Récupérer la config", Public: "client",
		Manifeste: manifeste.Manifeste{Nom: "Récupérer la config", Public: "client", Besoin: []string{"console"}, Depose: true,
			Parametres: []manifeste.Parametre{
				{ID: "acces", Type: "identifiant", Libelle: "Accès", Requis: true},
				{ID: "cle", Type: "mot_de_passe", Libelle: "Clé d'archive"},
			}}}
	scriptMaison = scripts.Script{Slug: "maison", Version: "0.1", Nom: "Script maison", Public: "technicien", Local: true,
		Manifeste: manifeste.Manifeste{Nom: "Script maison", Public: "technicien", Besoin: []string{"aucun"}}}
)

func fauxScripts() (*local.Faux, *moteurFaux) {
	f := faux()
	f.EtatBoitier.Reseau.Voisins = []agentproto.Voisin{{Nom: "sw-coeur", Adresse: "192.0.2.2"}}
	m := &moteurFaux{liste: []scripts.Script{scriptVLAN, scriptConfig, scriptMaison}, fini: make(chan struct{})}
	f.LesScripts = m
	return f, m
}

func (f *moteurFaux) lances() []scripts.Demande {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]scripts.Demande(nil), f.demandes...)
}

// TestFormulaireTexte: the manifest's form as text; numbered lists, input
// checked field by field, free address for the connection; the output and
// the steps arrive live, then stay until exit.
func TestFormulaireTexte(t *testing.T) {
	f, m := fauxScripts()
	m.etapes = []agentproto.ExecutionEtat{{ID: "l-1", Etape: 1, Statut: "ok", Message: "VLAN 20 créé"}}
	m.lignes = []string{"sw1(config)#vlan 20", "sw1(config-vlan)#name clients"}
	m.fin = agentproto.ExecutionFin{ID: "l-1", Code: 0}
	// Scripts, VLAN 5000 refused then 20, empty name, trunk mode, connection
	// typed, start; after the end: exit, back, quit.
	ecran, _ := essaiDepuis(t, f, &apresOutil{avant: "215000\r20\r\r24192.0.2.9\r1", apres: "exit\rqq", fini: m.fini})
	for _, s := range []string{"1 Ajouter un VLAN", "3 Script maison · local, non signé", "VLAN entre 1 et 4094",
		"1 access", "2 trunk", "1 console1", "SSH 192.0.2.2 · sw-coeur", "Saisir une adresse",
		"sw1(config)#vlan 20", "sw1(config-vlan)#name clients", "Créer le VLAN", "VLAN 20 créé", "Terminé",
		"Tapez exit puis Entrée"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	l := m.lances()
	if len(l) != 1 {
		t.Fatalf("lancés : %+v", l)
	}
	d := l[0]
	if d.Slug != "vlan-ajout" || d.Version != "1.0" || d.Local || !d.Technicien || d.Origine != agentproto.OrigineSSH ||
		d.Connexion != "ssh:192.0.2.9" || len(d.Params) != 2 || d.Params["vlan"] != "20" || d.Params["mode"] != "trunk" || d.Destination != "" {
		t.Fatalf("demande : %+v", d)
	}
	if j := f.Journaux(); len(j) != 1 || j[0] != "tech scripts.lancer vlan-ajout 1.0" {
		t.Fatalf("journal : %v", j)
	}
}

// TestSecretMasque: a credential's password, enable and the mot_de_passe
// parameter are typed without echo; they go into the secrets, never into
// the parameters nor onto the screen.
func TestSecretMasque(t *testing.T) {
	f, m := fauxScripts()
	m.fin = agentproto.ExecutionFin{ID: "l-1", Code: 1, DerniereErreur: "identifiant refusé par l'équipement"}
	// Scripts, Récupérer la config: user, password, enable, key; single
	// console chosen on its own; "execution only"; start.
	ecran, _ := essaiDepuis(t, f, &apresOutil{avant: "22admin-sw\rPa55-tres-secret\rEn4ble-secret\rMdp-cle\r31",
		apres: "q\rqq", fini: m.fini})
	for _, s := range []string{"admin-sw", "••••", "Utilisateur", "Mot de passe", "Ranger le résultat dans",
		"1 Dossier du site", "2 Bibliothèque", "3 Exécution seulement", "identifiant refusé par l'équipement", "Échec"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	for _, s := range []string{"Pa55-tres-secret", "En4ble-secret", "Mdp-cle", "Pa55", "En4b", "Mdp-"} {
		if strings.Contains(ecran, s) {
			t.Errorf("secret %q à l'écran", s)
		}
	}
	l := m.lances()
	if len(l) != 1 {
		t.Fatalf("lancés : %+v", l)
	}
	d := l[0]
	if d.Secrets["RELAIS_ACCES_USER"] != "admin-sw" || d.Secrets["RELAIS_ACCES_PASS"] != "Pa55-tres-secret" ||
		d.Secrets["RELAIS_ACCES_ENABLE"] != "En4ble-secret" || d.Secrets["RELAIS_PARAM_CLE"] != "Mdp-cle" {
		t.Fatalf("secrets : %v", d.Secrets)
	}
	if len(d.Params) != 0 || d.Connexion != "console:console1" || d.Destination != "" {
		t.Fatalf("demande : %+v", d)
	}
}

// TestDepotParSCP: a .zip copied by scp into echange/ is uploaded as a
// local script from the menu; the help documents scp and "relais-agent
// script deposer".
func TestDepotParSCP(t *testing.T) {
	f, m := fauxScripts()
	f.Contenus = map[string]map[string][]byte{"echange": {"maison.zip": []byte("PK-zip"), "notes.txt": []byte("x")}}
	// Scripts, Help (exit), Upload, maison.zip, Enter, back, quit.
	ecran, _ := essai(t, f, "26exit\r51\rqq")
	for _, s := range []string{"scp script.zip tech@192.0.2.3:echange/", "relais-agent script deposer echange/script.zip",
		"1 maison.zip", "Script local déposé : maison 0.2"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	if strings.Contains(ecran, "notes.txt") {
		t.Error("notes.txt proposé")
	}
	if len(m.deposes) != 1 || m.deposes[0] != "tech : PK-zip" {
		t.Fatalf("déposés : %v", m.deposes)
	}
	if j := f.Journaux(); len(j) != 1 || j[0] != "tech scripts.deposer maison 0.2" {
		t.Fatalf("journal : %v", j)
	}
}

// TestAccepterCleMenu: a pending key is displayed with its SHA256
// fingerprint and is accepted from the menu.
func TestAccepterCleMenu(t *testing.T) {
	f, m := fauxScripts()
	m.cles = []scripts.Cle{{ID: "a1b2c3d4e5f60718", Empreinte: "SHA256:q1w2e3r4t5y6u7i8o9p0", Recue: 1796227000}}
	// Scripts, Pending keys, the key, Accept, exit, back, quit.
	ecran, _ := essai(t, f, "2611exit\rqq")
	for _, s := range []string{"1 clé en attente", "6 Clés en attente", "SHA256:q1w2e3r4t5y6u7i8o9p0", "a1b2c3d4e5f60718", "Clé acceptée",
		"sudo relais-agent maj accepter SHA256:q1w2e3r4t5y6u7i8o9p0"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	if len(m.acceptees) != 1 || m.acceptees[0] != "tech : SHA256:q1w2e3r4t5y6u7i8o9p0" {
		t.Fatalf("acceptées : %v", m.acceptees)
	}
}

// TestHistoriqueMenu: the last executions, and the kept output of one,
// until exit.
func TestHistoriqueMenu(t *testing.T) {
	f, m := fauxScripts()
	m.hist = []agentproto.ExecutionLocale{{ID: "l-7", Slug: "vlan-ajout", Version: "1.0", Technicien: "jdupont", Code: 1, Debut: 1796227000,
		Etapes: []agentproto.ExecutionEtat{{Etape: 1, Statut: "ko", Message: "refusé"}}, Lignes: []string{"% Invalid input"}}}
	ecran, _ := essai(t, f, "241exit\rqq")
	for _, s := range []string{"Dernières exécutions", "Ajouter un VLAN", "jdupont", "% Invalid input", "refusé", "Échec"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
}

// moteurLecteur is a fake engine that keeps an inventory read.
type moteurLecteur struct {
	*moteurFaux
	lues map[string]scripts.Lecture
}

func (m *moteurLecteur) Lecture(connexion string) (scripts.Lecture, bool) {
	l, ok := m.lues[connexion]
	return l, ok
}

// TestHorsLigneDerniereLectureMenu: the menu asks for the connection
// first, then offers the (filtered) interfaces and VLANs of the last
// inventory read kept by the box for this connection, with its time.
func TestHorsLigneDerniereLectureMenu(t *testing.T) {
	f, fm := fauxScripts()
	fm.liste = []scripts.Script{{Slug: "poe", Version: "1.0", Nom: "Couper le PoE", Public: "technicien",
		Manifeste: manifeste.Manifeste{Nom: "Couper le PoE", Public: "technicien", Besoin: []string{"equipement"},
			Parametres: []manifeste.Parametre{{ID: "ports", Type: "choix", Libelle: "Ports", Source: "interfaces", Filtre: "poe", Requis: true},
				{ID: "vlan", Type: "vlan", Libelle: "VLAN", Source: "vlans"}}}}}
	le := time.Date(2026, 12, 4, 9, 30, 0, 0, time.Local)
	m := &moteurLecteur{moteurFaux: fm, lues: map[string]scripts.Lecture{"console:console1": {Connexion: "console:console1", Le: le,
		Interfaces: []formulaire.Interface{{Nom: "Gi1/0/1", Etat: "connected", PoE: "on", Description: "Caméra hall"}, {Nom: "Gi1/0/2", PoE: "off"}},
		VLANs:      []formulaire.VLAN{{ID: 30, Nom: "Caméras"}}}}}
	f.LesScripts = m
	// Scripts, Couper le PoE, connection console1, port Gi1/0/1, VLAN 30,
	// start; after the end: exit, back, quit.
	ecran, _ := essaiDepuis(t, f, &apresOutil{avant: "211121", apres: "exit\rqq", fini: fm.fini})
	for _, s := range []string{"Gi1/0/1 · Caméra hall · connected", "30 · Caméras", "04/12 09:30"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	if strings.Contains(ecran, "Gi1/0/2") {
		t.Error("port sans PoE proposé")
	}
	l := m.lances()
	if len(l) != 1 || l[0].Connexion != "console:console1" || l[0].Params["ports"] != "Gi1/0/1" || l[0].Params["vlan"] != "30" {
		t.Fatalf("demande %+v", l)
	}
}

// TestInterfaceDuBoitierMenu: a "box interface" parameter is chosen from
// the numbered list of the box's interfaces, "Toutes" for empty.
func TestInterfaceDuBoitierMenu(t *testing.T) {
	f, m := fauxScripts()
	f.EtatBoitier.Reseau.Interfaces = []agentproto.InterfaceReseau{{Nom: "eth0", Type: "ethernet", Etat: "up", Adresses: []string{"192.0.2.10/24"}}}
	m.liste = []scripts.Script{{Slug: "decouverte", Version: "1.0", Nom: "Découverte", Public: "technicien",
		Manifeste: manifeste.Manifeste{Nom: "Découverte", Public: "technicien", Besoin: []string{"reseau"},
			Parametres: []manifeste.Parametre{{ID: "iface", Type: "interface", Boitier: true, Libelle: "Interfaces"}}}}}
	m.fin = agentproto.ExecutionFin{ID: "l-1", Code: 0}
	ecran, _ := essaiDepuis(t, f, &apresOutil{avant: "2121", apres: "exit\rqq", fini: m.fini})
	for _, s := range []string{"1 Toutes", "2 eth0 — 192.0.2.10/24"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	if l := m.lances(); len(l) != 1 || l[0].Params["iface"] != "eth0" {
		t.Fatalf("lancés : %+v", l)
	}
}

// TestFinParDureeMaxMenu: a stop by duree_max is reported, without the
// last line of the killed script ("Terminated").
func TestFinParDureeMaxMenu(t *testing.T) {
	m := &menu{langue: "fr"}
	if l := m.lignesFin(agentproto.CodeDureeMax, "Terminated"); len(l) != 1 || l[0] != "Durée maximale dépassée." {
		t.Fatalf("bilan : %q", l)
	}
}
