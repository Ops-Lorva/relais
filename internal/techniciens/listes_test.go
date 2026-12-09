package techniciens

import (
	"bytes"
	"context"
	"encoding/base64"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/pin"
)

// identifiants rend les identifiants d'une liste.
func identifiants(liste []agentproto.Technicien) []string {
	var ids []string
	for _, t := range liste {
		ids = append(ids, t.Identifiant)
	}
	return ids
}

// listesEnvoyees rend les listes de techniciens envoyées au boîtier.
func listesEnvoyees(t *testing.T, d *app.Deps, boitierID int64) []agentproto.Techniciens {
	t.Helper()
	var listes []agentproto.Techniciens
	for _, e := range d.Agents.(*apptest.FauxAgents).Envois() {
		if e.BoitierID != boitierID || e.Message.Type != agentproto.TTechniciens {
			continue
		}
		var l agentproto.Techniciens
		if err := e.Message.Lire(&l); err != nil {
			t.Fatal(err)
		}
		listes = append(listes, l)
	}
	return listes
}

func choisir(t *testing.T, d *app.Deps, u *app.Utilisateur, p string) {
	t.Helper()
	if err := ChoisirPIN(context.Background(), d, u, p); err != nil {
		t.Fatal(err)
	}
}

func TestListeParSite(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	nord, sud := creerSite(t, d, "Nord"), creerSite(t, d, "Sud")
	admin := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", false)
	partout := creerUtilisateur(t, d, "paul@example.test", "Paul", "technicien", true)
	duNord := creerUtilisateur(t, d, "nina@example.test", "Nina", "technicien", false, nord)
	duSud := creerUtilisateur(t, d, "sam@example.test", "Sam", "technicien", false, sud)
	creerUtilisateur(t, d, "sanspin@example.test", "Sans PIN", "admin", true)
	for i, u := range []*app.Utilisateur{admin, partout, duNord, duSud} {
		choisir(t, d, u, []string{"58392040", "58392041", "58392042", "58392043"}[i])
	}

	boitierNord := creerBoitier(t, d, "Relais-01", &nord)
	boitierSansSite := creerBoitier(t, d, "Relais-02", nil)
	for boitier, veut := range map[int64][]string{
		boitierNord:     {"ada", "nina", "paul"},
		boitierSansSite: {"ada"}, // sans site : admins seulement (I2)
	} {
		liste, err := Liste(ctx, d, boitier)
		if err != nil {
			t.Fatal(err)
		}
		if got := identifiants(liste); len(got) != len(veut) || !egales(got, veut) {
			t.Errorf("boîtier %d : %v, %v attendu", boitier, got, veut)
		}
	}
}

func egales(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestDesactiveRetireDeLaListe(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	marc := creerUtilisateur(t, d, "marc@example.test", "Marc", "technicien", true)
	choisir(t, d, lea, "58392040")
	choisir(t, d, marc, "58392041")
	nord := creerSite(t, d, "Nord")
	boitier := creerBoitier(t, d, "Relais-01", &nord)

	s := nouveauService(d)
	s.brancher()
	agents.Connecter(boitier)
	listes := listesEnvoyees(t, d, boitier)
	if len(listes) != 1 || !egales(identifiants(listes[0].Liste), []string{"lea", "marc"}) || listes[0].Version != 1 {
		t.Fatalf("à la connexion : %+v", listes)
	}

	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 0 WHERE id = ?`, marc.ID); err != nil {
		t.Fatal(err)
	}
	s.tour(ctx) // tour de l'horloge, 60 s plus tard
	listes = listesEnvoyees(t, d, boitier)
	if len(listes) != 2 || !egales(identifiants(listes[1].Liste), []string{"lea"}) || listes[1].Version != 2 {
		t.Fatalf("après désactivation : %+v", listes)
	}
	var version int64
	d.DB.QueryRow(`SELECT techniciens_version FROM boitiers WHERE id = ?`, boitier).Scan(&version)
	if version != 2 {
		t.Errorf("techniciens_version = %d", version)
	}
}

func TestPasDEnvoiSiInchange(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	choisir(t, d, lea, "58392040")
	boitier := creerBoitier(t, d, "Relais-01", nil)
	horsLigne := creerBoitier(t, d, "Relais-02", nil)

	s := nouveauService(d)
	s.brancher()
	agents.Connecter(boitier)
	// Pas d'acquittement : la liste repart au tour suivant.
	s.tour(ctx)
	if n := len(listesEnvoyees(t, d, boitier)); n != 2 {
		t.Fatalf("%d envois sans acquittement, 2 attendus", n)
	}
	m, _ := agentproto.Nouveau(agentproto.TTechniciensOK, agentproto.TechniciensOK{Version: 1})
	agents.Recevoir(boitier, m)
	s.tour(ctx)
	s.tour(ctx)
	if n := len(listesEnvoyees(t, d, boitier)); n != 2 {
		t.Errorf("%d envois après acquittement, 2 attendus", n)
	}
	if n := len(listesEnvoyees(t, d, horsLigne)); n != 0 {
		t.Errorf("%d envois au boîtier hors ligne", n)
	}
	// Une reconnexion renvoie la liste : le boîtier a pu la perdre.
	agents.Deconnecter(boitier)
	agents.Connecter(boitier)
	if n := len(listesEnvoyees(t, d, boitier)); n != 3 {
		t.Errorf("%d envois après reconnexion, 3 attendus", n)
	}
	// Un acquittement d'une autre version ne vaut pas.
	choisir(t, d, lea, "58392041")
	agents.Recevoir(boitier, m)
	s.tour(ctx)
	listes := listesEnvoyees(t, d, boitier)
	if len(listes) != 4 || listes[3].Version != 2 {
		t.Errorf("après changement de PIN : %+v", listes)
	}
}

// TestListeParGroupe : Sam (site Sud) entre dans la liste d'un boîtier du
// Nord quand un groupe lui ouvre le Nord, une seule fois ; il en sort
// quand le groupe est archivé.
func TestListeParGroupe(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	nord, sud := creerSite(t, d, "Nord"), creerSite(t, d, "Sud")
	sam := creerUtilisateur(t, d, "sam@example.test", "Sam", "technicien", false, sud)
	choisir(t, d, sam, "58392043")
	boitierNord := creerBoitier(t, d, "Relais-01", &nord)
	liste := func() []string {
		t.Helper()
		l, err := Liste(ctx, d, boitierNord)
		if err != nil {
			t.Fatal(err)
		}
		return identifiants(l)
	}
	if got := liste(); len(got) != 0 {
		t.Fatalf("avant le groupe : %v", got)
	}
	g := apptest.AccorderGroupe(t, d.DB, sam.ID, "Tout", nord, sud)
	apptest.AccorderGroupe(t, d.DB, sam.ID, "Nord encore", nord)
	if got := liste(); !egales(got, []string{"sam"}) {
		t.Fatalf("par groupe : %v", got)
	}
	apptest.ArchiverGroupe(t, d.DB, g)
	if _, err := d.DB.Exec(`UPDATE groupes_sites SET retire_le = 3`); err != nil {
		t.Fatal(err)
	}
	if got := liste(); len(got) != 0 {
		t.Fatalf("groupes archivés : %v", got)
	}
}

// TestEmpreintePropreAuBoitier : un agent qui sait vérifier une empreinte
// enveloppée reçoit, avec sa clé propre, des empreintes qu'aucun autre
// boîtier ne partage ; la clé est stable et scellée en base. Un agent 0.7
// reçoit l'empreinte commune, comme avant (E1 de l'audit v1).
func TestEmpreintePropreAuBoitier(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	nord := creerSite(t, d, "Nord")
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	choisir(t, d, lea, "58392040")
	a, b, ancien := creerBoitier(t, d, "Relais-01", &nord), creerBoitier(t, d, "Relais-02", &nord), creerBoitier(t, d, "Relais-03", &nord)
	d.DB.Exec(`UPDATE boitiers SET version_agent = '1.0.1' WHERE id = ?`, a)
	d.DB.Exec(`UPDATE boitiers SET version_agent = '1.0.0' WHERE id = ?`, b)
	d.DB.Exec(`UPDATE boitiers SET version_agent = '0.7.0' WHERE id = ?`, ancien)

	brute, err := Liste(ctx, d, a)
	if err != nil {
		t.Fatal(err)
	}
	commune, _ := base64.StdEncoding.DecodeString(brute[0].Empreinte)
	la, err := ListePour(ctx, d, a)
	if err != nil {
		t.Fatal(err)
	}
	lb, _ := ListePour(ctx, d, b)
	cleA, _ := base64.StdEncoding.DecodeString(la.Cle)
	if len(cleA) != pin.TailleCleBoitier || !la.Enveloppe || la.Cle == lb.Cle {
		t.Fatalf("clés : %q %q", la.Cle, lb.Cle)
	}
	if la.Liste[0].Empreinte == lb.Liste[0].Empreinte || la.Liste[0].Empreinte == brute[0].Empreinte ||
		la.Liste[0].Empreinte != base64.StdEncoding.EncodeToString(pin.Envelopper(cleA, commune)) {
		t.Fatal("empreinte non propre au boîtier")
	}
	if encore, _ := ListePour(ctx, d, a); encore.Cle != la.Cle || encore.Liste[0].Empreinte != la.Liste[0].Empreinte {
		t.Fatal("clé du boîtier instable")
	}
	var scellee []byte
	d.DB.QueryRow(`SELECT cle_pin FROM boitiers WHERE id = ?`, a).Scan(&scellee)
	if len(scellee) == 0 || bytes.Contains(scellee, cleA) {
		t.Fatal("clé du boîtier absente ou en clair en base")
	}
	lc, _ := ListePour(ctx, d, ancien)
	if lc.Cle != "" || lc.Enveloppe || lc.Liste[0].Empreinte != brute[0].Empreinte {
		t.Fatalf("agent 0.7 : %+v", lc)
	}
}

// TestListeClesSecurite : les clés d'accès d'un technicien partent avec
// lui, sauf celles qu'il a retirées ; rien si le hub n'en gère pas.
func TestListeClesSecurite(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	nord := creerSite(t, d, "Nord")
	nina := creerUtilisateur(t, d, "nina@example.test", "Nina", "technicien", false, nord)
	choisir(t, d, nina, "58392042")
	boitier := creerBoitier(t, d, "Relais-01", &nord)
	if _, err := d.DB.Exec(`INSERT INTO passkeys (utilisateur_id, nom, credential_id, cle_publique, cree_le, retiree_le) VALUES
		(?, 'Clé A', x'0102', x'a1', 1, NULL), (?, 'Clé B', x'0304', x'a2', 1, 5)`, nina.ID, nina.ID); err != nil {
		t.Fatal(err)
	}
	d.Cfg.RPID = ""
	if l, err := ListePour(ctx, d, boitier); err != nil || len(l.Liste) != 1 || len(l.Liste[0].Cles) != 0 || l.RP != "" {
		t.Fatalf("sans clés d'accès : %+v %v", l, err)
	}
	d.Cfg.RPID = "relais.example.test"
	l, err := ListePour(ctx, d, boitier)
	if err != nil || len(l.Liste) != 1 || l.RP != "relais.example.test" {
		t.Fatalf("%+v %v", l, err)
	}
	if c := l.Liste[0].Cles; len(c) != 1 || c[0].ID != "AQI=" || c[0].Publique != "oQ==" {
		t.Errorf("clés : %+v", c)
	}
}
