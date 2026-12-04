package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/lignes"
)

// boite garde les messages remontés au hub.
type boite struct {
	mu sync.Mutex
	l  []agentproto.Message
}

func (b *boite) envoyer(m agentproto.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.l = append(b.l, m)
	return nil
}

func (b *boite) de(typ string) []agentproto.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	var r []agentproto.Message
	for _, m := range b.l {
		if m.Type == typ {
			r = append(r, m)
		}
	}
	return r
}

// banc est un moteur de test : lanceur direct, script « etapes » publié,
// clé k de confiance.
type banc struct {
	m       *moteur
	k       cleTest
	hub     *boite
	ctx     context.Context
	arreter context.CancelFunc
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	ctx, arreter := context.WithCancel(context.Background())
	hub := &boite{}
	dossier := t.TempDir()
	execs := filepath.Join(t.TempDir(), "executions")
	m, err := nouveauMoteur(ctx, Composants{Dossier: dossier, Executions: execs, Envoyer: hub.envoyer}, &lanceurDirect{dossier: execs})
	if err != nil {
		t.Fatal(err)
	}
	m.delaiArret = 300 * time.Millisecond
	k := nouvelleCle(t)
	m.conf.recevoir(k.annonce(nil), time.Unix(1, 0))
	b := &banc{m: m, k: k, hub: hub, ctx: ctx, arreter: arreter}
	t.Cleanup(func() {
		arreter()
		m.attendreTout()
	})
	b.publier(t, "etapes", archiveDe(t, "etapes", ""))
	return b
}

// publier garde une version 1.0.0 signée de slug et la rend visible.
func (b *banc) publier(t *testing.T, slug string, zip []byte) agentproto.ScriptPublie {
	t.Helper()
	_, man, err := lireArchive(zip)
	if err != nil {
		t.Fatal(err)
	}
	p := publie(b.k, slug, "1.0.0", zip, man.Public)
	if err := b.m.g.ajouterPublie(p, zip); err != nil {
		t.Fatal(err)
	}
	l := b.m.g.liste()
	l.Version++
	l.Liste = append(l.Liste, p)
	if err := b.m.g.fixerListe(l); err != nil {
		t.Fatal(err)
	}
	return p
}

// suivi est tout ce qu'a rendu Suivre.
type suivi struct {
	etapes []agentproto.ExecutionEtat
	lignes []string
	fin    agentproto.ExecutionFin
}

func suivre(t *testing.T, m Moteur, id string) suivi {
	t.Helper()
	etapes, lignes, fin, err := m.Suivre(id)
	if err != nil {
		t.Fatal(err)
	}
	var s suivi
	limite := time.After(20 * time.Second)
	for etapes != nil || lignes != nil {
		select {
		case e, ok := <-etapes:
			if !ok {
				etapes = nil
				continue
			}
			s.etapes = append(s.etapes, e)
		case l, ok := <-lignes:
			if !ok {
				lignes = nil
				continue
			}
			s.lignes = append(s.lignes, l)
		case <-limite:
			t.Fatalf("exécution %s jamais finie : %+v", id, s)
		}
	}
	s.fin = fin()
	return s
}

func lancer(t *testing.T, m Moteur, d Demande) string {
	t.Helper()
	id, err := m.Lancer(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestEtapes : les lignes @etape deviennent des étapes, le reste de la
// sortie des lignes ; code du script et dernière ligne d'erreur gardés ;
// environnement du contrat.
func TestEtapes(t *testing.T) {
	b := nouveauBanc(t)
	id := lancer(t, b.m, Demande{ID: "x-1", Slug: "etapes", Version: "1.0.0", Params: map[string]string{"cible": "sw1"},
		Connexion: "console:console1", Destination: "site", Origine: agentproto.OrigineHub, Technicien: true})
	s := suivre(t, b.m, id)
	attendues := []agentproto.ExecutionEtat{
		{ID: "x-1", Etape: 1, Statut: "encours"}, {ID: "x-1", Etape: 1, Statut: "ok", Message: "lu"},
		{ID: "x-1", Etape: 2, Statut: "ko"}, {ID: "x-1", Etape: 3, Statut: "ok"},
	}
	if len(s.etapes) != len(attendues) {
		t.Fatalf("étapes %+v", s.etapes)
	}
	for i, e := range attendues {
		if s.etapes[i] != e {
			t.Fatalf("étape %d : %+v, %+v attendue", i, s.etapes[i], e)
		}
	}
	tout := strings.Join(s.lignes, "\n")
	for _, l := range []string{"cible=sw1", "erreur intermédiaire", "dernière erreur"} {
		if !strings.Contains(tout, l) {
			t.Fatalf("%q absent : %q", l, s.lignes)
		}
	}
	if strings.Contains(tout, "@etape") {
		t.Fatalf("ligne d'étape dans la sortie : %q", s.lignes)
	}
	if s.fin.ID != "x-1" || s.fin.Code != 3 || s.fin.DerniereErreur != "dernière erreur" || s.fin.Debut == 0 || s.fin.Fin < s.fin.Debut {
		t.Fatalf("fin %+v", s.fin)
	}
	// Une seconde lecture après la fin rend tout, depuis le début.
	if s2 := suivre(t, b.m, id); len(s2.etapes) != 4 || s2.fin != s.fin {
		t.Fatalf("relu : %+v", s2)
	}
}

// TestEnvironnement : le script reçoit les variables du contrat, rien de
// l'agent, PYTHONPATH et PATH vers la bibliothèque d'aide, dans le
// dossier de son exécution (0700).
func TestEnvironnement(t *testing.T) {
	t.Setenv("RELAIS_AGENT_STATE_DIR", "/var/lib/relais")
	b := nouveauBanc(t)
	b.publier(t, "env", archive(t, map[string]string{
		"relais.yaml": "nom: Env\npublic: technicien\nexecutable: run.sh\nparametres:\n  - id: cible\n    type: texte\n",
		"run.sh":      "#!/bin/sh\nenv | sort\npwd\nstat -c %a .\n",
	}))
	id := lancer(t, b.m, Demande{Slug: "env", Version: "1.0.0", Params: map[string]string{"cible": "a b", "_connexion": "x", "Mal": "x"},
		Secrets:   map[string]string{"RELAIS_ACCES_USER": "admin", "RELAIS_EXECUTION": "volé", "PATH": "/tmp"},
		Connexion: "console:console1", Destination: "site", Origine: agentproto.OrigineWeb, Identifiant: "lea", Technicien: true})
	if !strings.HasPrefix(id, "l-") || !agentproto.IDExecutionValide(id) {
		t.Fatalf("id tiré : %q", id)
	}
	s := suivre(t, b.m, id)
	env := map[string]string{}
	for _, l := range s.lignes {
		if k, v, ok := strings.Cut(l, "="); ok {
			env[k] = v
		}
	}
	for k, v := range map[string]string{
		"RELAIS_PARAM_CIBLE": "a b", "RELAIS_ACCES_USER": Masque, "RELAIS_CONNEXION": "console:console1", "RELAIS_CONSOLE": "console1",
		"RELAIS_DESTINATION": "site", "RELAIS_EXECUTION": id, "RELAIS_SOCKET": CheminSocket,
		"RELAIS_AIDE": DossierAide + "/relais.sh", "RELAIS_AIDE_PY": DossierAide + "/relais.py",
		"PATH": DossierAide + ":/usr/bin:/bin", "PYTHONPATH": DossierAide,
	} {
		if env[k] != v {
			t.Errorf("%s = %q, %q attendu", k, env[k], v)
		}
	}
	if env["RELAIS_JETON"] != Masque {
		t.Errorf("jeton non masqué : %q", env["RELAIS_JETON"])
	}
	for _, k := range []string{"RELAIS_PARAM__CONNEXION", "RELAIS_PARAM_MAL", "RELAIS_AGENT_STATE_DIR"} {
		if _, ok := env[k]; ok {
			t.Errorf("%s transmis", k)
		}
	}
	dossier := filepath.Join(b.m.l.(*lanceurDirect).dossier, id)
	if !strings.Contains(strings.Join(s.lignes, "\n"), dossier+"\n700") {
		t.Errorf("dossier courant ou droits : %q", s.lignes)
	}
	if s.fin.Code != 0 {
		t.Fatalf("fin %+v", s.fin)
	}
}

// TestSecretsJamaisGardes : les secrets n'apparaissent ni dans la sortie
// (étapes comprises), ni dans l'historique, ni dans ce qui remonte au
// hub, ni dans l'état de l'agent ni le dossier de l'exécution après la
// fin.
func TestSecretsJamaisGardes(t *testing.T) {
	b := nouveauBanc(t)
	secret := "Tr0p-S3cret"
	b.publier(t, "fuite", archive(t, map[string]string{
		"relais.yaml": "nom: Fuite\npublic: technicien\nexecutable: run.sh\netapes: [Un]\n",
		"run.sh": "#!/bin/sh\nprintf 'mdp=%s\\n' \"$RELAIS_ACCES_PASS\"\nprintf '{\"p\":\"%s\"}\\n' \"$RELAIS_ACCES_PASS\"\n" +
			"echo \"@etape 1 ko $RELAIS_ACCES_PASS\"\necho \"refus $RELAIS_ACCES_PASS\" >&2\nexit 1\n",
	}))
	id := lancer(t, b.m, Demande{Slug: "fuite", Version: "1.0.0", Params: map[string]string{},
		Secrets: map[string]string{"RELAIS_ACCES_PASS": secret}, Origine: agentproto.OrigineSSH, Identifiant: "lea", Technicien: true})
	s := suivre(t, b.m, id)
	tout := fmt.Sprintf("%+v", s)
	if strings.Contains(tout, secret) || !strings.Contains(tout, Masque) {
		t.Fatalf("sortie : %s", tout)
	}
	if s.fin.DerniereErreur != "refus "+Masque {
		t.Fatalf("dernière erreur : %q", s.fin.DerniereErreur)
	}
	h, _ := json.Marshal(b.m.Historique())
	if strings.Contains(string(h), secret) {
		t.Fatalf("historique : %s", h)
	}
	remontees := b.hub.de(agentproto.TExecutionLocale)
	if len(remontees) != 1 || strings.Contains(string(remontees[0].Data), secret) {
		t.Fatalf("remonté : %+v", remontees)
	}
	for _, d := range []string{b.m.dossier, b.m.l.(*lanceurDirect).dossier} {
		filepath.WalkDir(d, func(p string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				if c, _ := os.ReadFile(p); strings.Contains(string(c), secret) {
					t.Errorf("secret dans %s", p)
				}
			}
			return nil
		})
	}
}

// TestDureeMax : un script plus long que duree_max est arrêté (SIGTERM
// puis SIGKILL s'il l'ignore), code -2.
func TestDureeMax(t *testing.T) {
	b := nouveauBanc(t)
	b.publier(t, "long", archive(t, map[string]string{
		"relais.yaml": "nom: Long\npublic: technicien\nexecutable: run.sh\nduree_max: 300ms\n",
		"run.sh":      "#!/bin/sh\ntrap '' TERM\necho début\nsleep 30 &\nwait\nwait\n",
	}))
	debut := time.Now()
	s := suivre(t, b.m, lancer(t, b.m, Demande{Slug: "long", Version: "1.0.0", Origine: agentproto.OrigineHub, Technicien: true}))
	if s.fin.Code != agentproto.CodeDureeMax || time.Since(debut) > 10*time.Second {
		t.Fatalf("fin %+v après %v", s.fin, time.Since(debut))
	}
}

// TestAnnulation : Annuler arrête le script, code -1 ; une exécution
// inconnue ou finie est refusée.
func TestAnnulation(t *testing.T) {
	b := nouveauBanc(t)
	b.publier(t, "attente", archive(t, map[string]string{
		"relais.yaml": "nom: Attente\npublic: technicien\nexecutable: run.sh\n",
		"run.sh":      "#!/bin/sh\necho prêt\nexec sleep 30\n",
	}))
	id := lancer(t, b.m, Demande{Slug: "attente", Version: "1.0.0", Origine: agentproto.OrigineHub, Technicien: true})
	_, lignes, _, err := b.m.Suivre(id)
	if err != nil {
		t.Fatal(err)
	}
	if l := <-lignes; l != "prêt" {
		t.Fatalf("première ligne %q", l)
	}
	if err := b.m.Annuler(id); err != nil {
		t.Fatal(err)
	}
	if s := suivre(t, b.m, id); s.fin.Code != agentproto.CodeAnnulee {
		t.Fatalf("fin %+v", s.fin)
	}
	if err := b.m.Annuler(id); !errors.Is(err, ErrInconnu) {
		t.Fatalf("annuler une exécution finie : %v", err)
	}
	if err := b.m.Annuler("x-inconnue"); !errors.Is(err, ErrInconnu) {
		t.Fatalf("annuler l'inconnue : %v", err)
	}
}

// TestUneExecutionParConnexion : une seconde exécution sur la même
// connexion est refusée tant que la première tourne ; une autre
// connexion, ou aucune, passe.
func TestUneExecutionParConnexion(t *testing.T) {
	b := nouveauBanc(t)
	b.publier(t, "attente", archive(t, map[string]string{
		"relais.yaml": "nom: Attente\npublic: technicien\nexecutable: run.sh\n",
		"run.sh":      "#!/bin/sh\nexec sleep 30\n",
	}))
	d := Demande{Slug: "attente", Version: "1.0.0", Connexion: "ssh:192.0.2.1", Origine: agentproto.OrigineHub, Technicien: true}
	id := lancer(t, b.m, d)
	if _, err := b.m.Lancer(context.Background(), d); !errors.Is(err, ErrOccupe) {
		t.Fatalf("même connexion : %v", err)
	}
	d.ID = id
	d.Connexion = ""
	if _, err := b.m.Lancer(context.Background(), d); !errors.Is(err, ErrOccupe) {
		t.Fatalf("même id : %v", err)
	}
	d.ID = ""
	autre := lancer(t, b.m, d)
	d.Connexion = "console:console1"
	console := lancer(t, b.m, d)
	for _, x := range []string{id, autre, console} {
		b.m.Annuler(x)
		suivre(t, b.m, x)
	}
	d.Connexion = "ssh:192.0.2.1"
	b.m.Annuler(lancer(t, b.m, d))
}

// TestRefusAuLancement : script inconnu, mode client, connexion ou
// destination mal formées, secrets aux noms réservés.
func TestRefusAuLancement(t *testing.T) {
	b := nouveauBanc(t)
	b.publier(t, "tech", archive(t, map[string]string{"relais.yaml": "nom: Tech\npublic: technicien\nexecutable: run.sh\n", "run.sh": "#!/bin/sh\n"}))
	ok := Demande{Slug: "etapes", Version: "1.0.0", Origine: agentproto.OrigineWeb}
	for nom, c := range map[string]struct {
		d   Demande
		err error
	}{
		"inconnu":           {Demande{Slug: "absent", Version: "1.0.0", Technicien: true}, ErrInconnu},
		"technicien client": {Demande{Slug: "tech", Version: "1.0.0"}, ErrRefuse},
		"connexion":         {func() Demande { d := ok; d.Connexion = "série:x"; return d }(), ErrDemande},
		"destination":       {func() Demande { d := ok; d.Destination = "ailleurs"; return d }(), ErrDemande},
		"id":                {func() Demande { d := ok; d.ID = "../x"; return d }(), ErrDemande},
		"local client":      {func() Demande { d := ok; d.Local = true; return d }(), ErrInconnu},
	} {
		if _, err := b.m.Lancer(context.Background(), c.d); !errors.Is(err, c.err) {
			t.Errorf("%s : %v, %v attendu", nom, err, c.err)
		}
	}
	if id := lancer(t, b.m, ok); suivre(t, b.m, id).fin.Code != 3 {
		t.Fatal("lancement client permis refusé")
	}
}

// TestHorsLigneRemonte : une exécution lancée sur le boîtier (page web,
// menu) remonte au hub par execution.locale (file du boîtier, donc aussi
// hors ligne) ; l'historique garde les 50 dernières, relu au
// redémarrage ; une exécution du hub ne remonte pas ainsi.
func TestHorsLigneRemonte(t *testing.T) {
	b := nouveauBanc(t)
	d := Demande{Slug: "etapes", Version: "1.0.0", Params: map[string]string{"cible": "sw2"}, Connexion: "console:console1",
		Origine: agentproto.OrigineWeb, UtilisateurID: 7, Identifiant: "lea", Technicien: true}
	id := lancer(t, b.m, d)
	suivre(t, b.m, id)
	l := b.hub.de(agentproto.TExecutionLocale)
	if len(l) != 1 {
		t.Fatalf("remontées %d", len(l))
	}
	var e agentproto.ExecutionLocale
	if err := l[0].Lire(&e); err != nil {
		t.Fatal(err)
	}
	if e.ID != id || e.Slug != "etapes" || e.Technicien != "lea" || e.UtilisateurID != 7 || e.Origine != "web" || e.Code != 3 ||
		e.Params["cible"] != "sw2" || len(e.Etapes) != 3 || e.Etapes[1].Statut != "ko" || len(e.Lignes) == 0 || e.Connexion != "console:console1" {
		t.Fatalf("remontée %+v", e)
	}
	suivre(t, b.m, lancer(t, b.m, Demande{Slug: "etapes", Version: "1.0.0", Origine: agentproto.OrigineHub, Technicien: true}))
	if len(b.hub.de(agentproto.TExecutionLocale)) != 1 {
		t.Fatal("exécution du hub remontée en execution.locale")
	}
	for i := 0; i < maxHistorique; i++ {
		b.m.hist.ajouter(agentproto.ExecutionLocale{ID: "l-" + strings.Repeat("a", i+1)})
	}
	h := b.m.Historique()
	if len(h) != maxHistorique || h[0].ID != "l-"+strings.Repeat("a", maxHistorique) {
		t.Fatalf("historique %d, premier %q", len(h), h[0].ID)
	}
	relu, err := chargerHistorique(b.m.dossier)
	if err != nil || len(relu.liste()) != maxHistorique {
		t.Fatalf("historique relu : %v", err)
	}
}

// TestListerValeurs : « run.sh --lister champ » rend une valeur JSON par
// ligne ; un champ sans source script est inconnu ; un script trop lent
// est arrêté à 10 s (raccourcies ici).
func TestListerValeurs(t *testing.T) {
	b := nouveauBanc(t)
	v, err := b.m.Valeurs(context.Background(), "etapes", "1.0.0", "vlan")
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 2 || string(v[0]) != `"10"` || !strings.Contains(string(v[1]), `"VLAN 20"`) {
		t.Fatalf("valeurs %s", v)
	}
	if _, err := b.m.Valeurs(context.Background(), "etapes", "1.0.0", "cible"); !errors.Is(err, ErrInconnu) {
		t.Fatalf("champ sans source : %v", err)
	}
	b.publier(t, "lent", archive(t, map[string]string{
		"relais.yaml": "nom: Lent\npublic: technicien\nexecutable: run.sh\nparametres:\n  - id: x\n    type: choix\n    source: script\n",
		"run.sh":      "#!/bin/sh\necho '\"a\"'\nexec sleep 30\n",
	}))
	b.m.delaiLister = 300 * time.Millisecond
	debut := time.Now()
	if _, err := b.m.Valeurs(context.Background(), "lent", "1.0.0", "x"); err == nil || time.Since(debut) > 5*time.Second {
		t.Fatalf("lister trop lent : %v après %v", err, time.Since(debut))
	}
	b.publier(t, "faux", archive(t, map[string]string{
		"relais.yaml": "nom: Faux\npublic: technicien\nexecutable: run.sh\nparametres:\n  - id: x\n    type: choix\n    source: script\n",
		"run.sh":      "#!/bin/sh\necho 'pas du json'\n",
	}))
	if _, err := b.m.Valeurs(context.Background(), "faux", "1.0.0", "x"); err == nil {
		t.Fatal("valeur illisible acceptée")
	}
}

// TestArretDeLAgent : l'agent arrêté pendant une exécution la clôt, code
// -4.
func TestArretDeLAgent(t *testing.T) {
	b := nouveauBanc(t)
	b.publier(t, "attente", archive(t, map[string]string{
		"relais.yaml": "nom: Attente\npublic: technicien\nexecutable: run.sh\n",
		"run.sh":      "#!/bin/sh\nexec sleep 30\n",
	}))
	id := lancer(t, b.m, Demande{Slug: "attente", Version: "1.0.0", Origine: agentproto.OrigineHub, Technicien: true})
	b.arreter()
	if s := suivre(t, b.m, id); s.fin.Code != agentproto.CodeInterrompu {
		t.Fatalf("fin %+v", s.fin)
	}
}

// donneesDe rend les parties d'execution.donnees remontées pour id, dans
// l'ordre d'envoi.
func donneesDe(t *testing.T, b *boite, id string) []agentproto.ExecutionDonnees {
	t.Helper()
	var l []agentproto.ExecutionDonnees
	for _, m := range b.de(agentproto.TExecutionDonnees) {
		var d agentproto.ExecutionDonnees
		if err := m.Lire(&d); err != nil {
			t.Fatal(err)
		}
		if d.ID == id {
			l = append(l, d)
		}
	}
	return l
}

// TestMoteurSepareLesLignes : les lignes structurées (« @equipement … »)
// quittent la sortie lisible (suivi, historique, execution.locale) et
// partent au hub dans execution.donnees, masquées, avant
// execution.locale ; une ligne mal formée est comptée, une ligne lisible
// qui commence par @ reste lisible ; au-delà de 10 000 lignes, le reste
// est compté, et les parties restent sous DonneesOctetsMax.
func TestMoteurSepareLesLignes(t *testing.T) {
	b := nouveauBanc(t)
	secret := "Tr0p-S3cret"
	b.publier(t, "inventaire", archive(t, map[string]string{
		"relais.yaml": "nom: Inventaire\npublic: technicien\nexecutable: run.sh\netapes: [Lu]\n",
		"run.sh": "#!/bin/sh\necho 'lecture de sw1'\n" +
			"echo '@equipement serie=FOC1234X567 nom=\"sw 1\" modele=WS-C2960X-24PS-L mode=bundle'\n" +
			"echo '@vlan id=dix'\n" +
			"echo '@ 10:00 lisible'\n" +
			"echo \"@interface nom=Gi1/0/1 description=\\\"$RELAIS_ACCES_PASS\\\"\"\n" +
			"echo '@etape 1 ok'\n" +
			"echo '@alerte niveau=info message=\"sur erreur\"' >&2\n",
	}))
	id := lancer(t, b.m, Demande{Slug: "inventaire", Version: "1.0.0", Secrets: map[string]string{"RELAIS_ACCES_PASS": secret},
		Origine: agentproto.OrigineWeb, Identifiant: "lea", Technicien: true})
	s := suivre(t, b.m, id)
	tout := strings.Join(s.lignes, "\n")
	for _, l := range []string{"lecture de sw1", "@ 10:00 lisible", "@alerte"} {
		if !strings.Contains(tout, l) {
			t.Errorf("%q absent de la sortie lisible : %q", l, s.lignes)
		}
	}
	for _, l := range []string{"@equipement", "@vlan", "@interface", secret} {
		if strings.Contains(tout, l) {
			t.Errorf("%q dans la sortie lisible : %q", l, s.lignes)
		}
	}
	if len(s.etapes) == 0 || s.fin.Code != 0 {
		t.Fatalf("étapes %+v, fin %+v", s.etapes, s.fin)
	}
	d := donneesDe(t, b.hub, id)
	if len(d) != 1 || d[0].Partie != 1 || !d[0].Derniere || d[0].Ignorees != 1 || len(d[0].Lignes) != 2 {
		t.Fatalf("données %+v", d)
	}
	if e := d[0].Lignes[0]; e.Type != "equipement" || e.Champs["nom"] != "sw 1" || e.Champs["serie"] != "FOC1234X567" {
		t.Errorf("équipement %+v", e)
	}
	if i := d[0].Lignes[1]; i.Type != "interface" || i.Champs["description"] != Masque {
		t.Errorf("interface %+v : secret non masqué", i)
	}
	// Ordre : données avant execution.locale ; ni l'une ni l'autre ne
	// porte de ligne structurée dans les lignes lisibles.
	b.hub.mu.Lock()
	ordre := []string{}
	for _, m := range b.hub.l {
		ordre = append(ordre, m.Type)
	}
	b.hub.mu.Unlock()
	if strings.Join(ordre, ",") != agentproto.TExecutionDonnees+","+agentproto.TExecutionLocale {
		t.Fatalf("ordre des messages : %v", ordre)
	}
	h, _ := json.Marshal(b.m.Historique())
	if strings.Contains(string(h), "@equipement") || strings.Contains(string(h), secret) {
		t.Fatalf("historique : %s", h)
	}

	// Sans ligne structurée : aucun execution.donnees.
	id = lancer(t, b.m, Demande{Slug: "etapes", Version: "1.0.0", Origine: agentproto.OrigineHub, Technicien: true})
	suivre(t, b.m, id)
	if d := donneesDe(t, b.hub, id); len(d) != 0 {
		t.Fatalf("données sans ligne structurée : %+v", d)
	}

	// 10 050 lignes, longues : 10 000 gardées en plusieurs parties
	// bornées, 50 comptées.
	b.publier(t, "bavard", archive(t, map[string]string{
		"relais.yaml": "nom: Bavard\npublic: technicien\nexecutable: run.sh\n",
		"run.sh": "#!/bin/sh\nd=$(printf '%0500d' 0)\ni=0\nwhile [ $i -lt 10050 ]; do echo \"@interface nom=Gi$i description=$d\"; i=$((i+1)); done\n" +
			"echo fin\n",
	}))
	id = lancer(t, b.m, Demande{Slug: "bavard", Version: "1.0.0", Origine: agentproto.OrigineHub, Technicien: true})
	s = suivre(t, b.m, id)
	if strings.Join(s.lignes, "\n") != "fin" {
		t.Fatalf("sortie lisible : %d lignes", len(s.lignes))
	}
	d = donneesDe(t, b.hub, id)
	total := 0
	for i, p := range d {
		if p.Partie != i+1 || p.Derniere != (i == len(d)-1) {
			t.Fatalf("partie %d : %d, dernière %v", i, p.Partie, p.Derniere)
		}
		octets := 0
		for _, l := range p.Lignes {
			for k, v := range l.Champs {
				octets += len(k) + len(v)
			}
		}
		if octets > agentproto.DonneesOctetsMax {
			t.Fatalf("partie %d : %d octets", p.Partie, octets)
		}
		total += len(p.Lignes)
	}
	if len(d) < 2 || total != lignes.ParExecutionMax || d[len(d)-1].Ignorees != 50 {
		t.Fatalf("%d parties, %d lignes, %d ignorées", len(d), total, d[len(d)-1].Ignorees)
	}
}
