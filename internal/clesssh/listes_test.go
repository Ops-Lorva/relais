package clesssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// creerUtilisateur adds an active user and returns it.
func creerUtilisateur(t *testing.T, d *app.Deps, email, nom, role string, tousSites bool, sites ...int64) *app.Utilisateur {
	t.Helper()
	tous := 0
	if tousSites {
		tous = 1
	}
	res, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, tous_sites, mdp_hash, cree_le) VALUES (?, ?, ?, ?, 'x', ?)`,
		email, nom, role, tous, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	for _, s := range sites {
		if _, err := d.DB.Exec(`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (?, ?)`, id, s); err != nil {
			t.Fatal(err)
		}
	}
	return &app.Utilisateur{ID: id, Nom: nom, Email: email, Role: role, TousSites: tousSites, Sites: sites}
}

// creerSite adds a site and returns its ID.
func creerSite(t *testing.T, d *app.Deps, nom string) int64 {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO sites (nom, cree_le) VALUES (?, 1)`, nom)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// creerBoitier adds a box, on the given site or without a site.
func creerBoitier(t *testing.T, d *app.Deps, nom string, site *int64) int64 {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO boitiers (nom, site_id, cree_le) VALUES (?, ?, 1)`, nom, site)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// ajouterCle draws an ed25519 key for the user, records it as the account
// page does and returns its ID and its fingerprint.
func ajouterCle(t *testing.T, d *app.Deps, u *app.Utilisateur) (int64, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cle, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	ligne := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cle)))
	empreinte := ssh.FingerprintSHA256(cle)
	res, err := d.DB.Exec(`INSERT INTO cles_ssh (utilisateur_id, nom, type, cle, empreinte, ajoutee_le) VALUES (?, 'portable', 'ed25519', ?, ?, 1)`,
		u.ID, ligne, empreinte)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id, empreinte
}

// identifiants returns the identifiers of a list of keys.
func identifiants(cles []agentproto.CleSSH) []string {
	var ids []string
	for _, c := range cles {
		ids = append(ids, c.Identifiant)
	}
	return ids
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

// listesEnvoyees returns the key lists sent to the box.
func listesEnvoyees(t *testing.T, d *app.Deps, boitierID int64) []agentproto.ClesSSH {
	t.Helper()
	var listes []agentproto.ClesSSH
	for _, e := range d.Agents.(*apptest.FauxAgents).Envois() {
		if e.BoitierID != boitierID || e.Message.Type != agentproto.TClesSSH {
			continue
		}
		var l agentproto.ClesSSH
		if err := e.Message.Lire(&l); err != nil {
			t.Fatal(err)
		}
		listes = append(listes, l)
	}
	return listes
}

func TestListeParSite(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	nord, sud := creerSite(t, d, "Nord"), creerSite(t, d, "Sud")
	admin := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", false)
	partout := creerUtilisateur(t, d, "paul@example.test", "Paul", "technicien", true)
	duNord := creerUtilisateur(t, d, "nina@example.test", "Nina", "technicien", false, nord)
	duSud := creerUtilisateur(t, d, "sam@example.test", "Sam", "technicien", false, sud)
	inactif := creerUtilisateur(t, d, "ines@example.test", "Inès", "admin", true)
	creerUtilisateur(t, d, "sanscle@example.test", "Sans clé", "admin", true)
	for _, u := range []*app.Utilisateur{admin, partout, duNord, duSud, inactif} {
		ajouterCle(t, d, u)
	}
	_, empreinteNina := ajouterCle(t, d, duNord) // two keys for Nina
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 0 WHERE id = ?`, inactif.ID); err != nil {
		t.Fatal(err)
	}

	boitierNord := creerBoitier(t, d, "Relais-01", &nord)
	boitierSansSite := creerBoitier(t, d, "Relais-02", nil)
	for boitier, veut := range map[int64][]string{
		boitierNord:     {"ada", "nina", "nina", "paul"},
		boitierSansSite: {"ada"}, // no site: admins only (I2)
	} {
		cles, err := Liste(ctx, d, boitier)
		if err != nil {
			t.Fatal(err)
		}
		if got := identifiants(cles); !egales(got, veut) {
			t.Errorf("boîtier %d : %v, %v attendu", boitier, got, veut)
		}
	}
	cles, _ := Liste(ctx, d, boitierNord)
	trouvee := false
	for _, c := range cles {
		if !strings.HasPrefix(c.Ligne, "ssh-ed25519 AAAA") || strings.Contains(c.Ligne, "portable") {
			t.Errorf("ligne : %q", c.Ligne)
		}
		if c.Empreinte == empreinteNina {
			trouvee = c.UtilisateurID == duNord.ID && c.Nom == "Nina"
		}
	}
	if !trouvee {
		t.Errorf("seconde clé de Nina absente : %+v", cles)
	}
	if _, err := Liste(ctx, d, 999); err != ErrBoitierInconnu {
		t.Errorf("boîtier inconnu : %v", err)
	}
}

// TestListeSansConsole: a key only reaches a box if its owner can open a
// console there (console.ouvrir, as the jump host checks): a group
// without the right keeps its keys off the boxes; an admin keeps them.
func TestListeSansConsole(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	nord := creerSite(t, d, "Nord")
	admin := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", false)
	lecteur := creerUtilisateur(t, d, "leo@example.test", "Léo", "technicien", true)
	tech := creerUtilisateur(t, d, "nina@example.test", "Nina", "technicien", false, nord)
	for _, u := range []*app.Utilisateur{admin, lecteur, tech} {
		ajouterCle(t, d, u)
	}
	for _, q := range []string{
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (10, 'Lecture', 1)`,
		`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (10, 'sessions.siennes', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET groupe_droits_id = 10 WHERE id = ?`, lecteur.ID); err != nil {
		t.Fatal(err)
	}
	cles, err := Liste(ctx, d, creerBoitier(t, d, "Relais-01", &nord))
	if err != nil {
		t.Fatal(err)
	}
	if got, veut := identifiants(cles), []string{"ada", "nina"}; !egales(got, veut) {
		t.Errorf("clés : %v, %v attendu", got, veut)
	}
}

func TestCleRetiree(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	nord, sud := creerSite(t, d, "Nord"), creerSite(t, d, "Sud")
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	marc := creerUtilisateur(t, d, "marc@example.test", "Marc", "technicien", true)
	nina := creerUtilisateur(t, d, "nina@example.test", "Nina", "technicien", false, nord)
	cleLea, _ := ajouterCle(t, d, lea)
	ajouterCle(t, d, lea)
	ajouterCle(t, d, marc)
	ajouterCle(t, d, nina)
	boitier := creerBoitier(t, d, "Relais-01", &nord)

	s := nouveauService(d)
	s.brancher()
	agents.Connecter(boitier)
	listes := listesEnvoyees(t, d, boitier)
	if len(listes) != 1 || !egales(identifiants(listes[0].Cles), []string{"lea", "lea", "marc", "nina"}) || listes[0].Version != 1 {
		t.Fatalf("à la connexion : %+v", listes)
	}

	// A removed key, a disabled user, another who loses the site: everything
	// goes out at the clock's next round, less than 60 s later.
	if _, err := d.DB.Exec(`UPDATE cles_ssh SET retiree_le = 2 WHERE id = ?`, cleLea); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 0 WHERE id = ?`, marc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateur_sites_droits SET retire_le = 2 WHERE utilisateur_id = ?`, nina.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (?, ?)`, nina.ID, sud); err != nil {
		t.Fatal(err)
	}
	s.tour(ctx)
	listes = listesEnvoyees(t, d, boitier)
	if len(listes) != 2 || !egales(identifiants(listes[1].Cles), []string{"lea"}) || listes[1].Version != 2 {
		t.Fatalf("après retrait : %+v", listes)
	}
	var version int64
	d.DB.QueryRow(`SELECT cles_version FROM boitiers WHERE id = ?`, boitier).Scan(&version)
	if version != 2 {
		t.Errorf("cles_version = %d", version)
	}
	if intervalle > time.Minute {
		t.Errorf("intervalle de %v, une minute au plus", intervalle)
	}
}

func TestPasDEnvoiSiInchange(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	ajouterCle(t, d, lea)
	boitier := creerBoitier(t, d, "Relais-01", nil)
	horsLigne := creerBoitier(t, d, "Relais-02", nil)

	s := nouveauService(d)
	s.brancher()
	agents.Connecter(boitier)
	// No acknowledgement: the list goes out again at the next round.
	s.tour(ctx)
	if n := len(listesEnvoyees(t, d, boitier)); n != 2 {
		t.Fatalf("%d envois sans acquittement, 2 attendus", n)
	}
	m, _ := agentproto.Nouveau(agentproto.TClesSSHOK, agentproto.ClesSSHOK{Version: 1})
	agents.Recevoir(boitier, m)
	s.tour(ctx)
	s.tour(ctx)
	if n := len(listesEnvoyees(t, d, boitier)); n != 2 {
		t.Errorf("%d envois après acquittement, 2 attendus", n)
	}
	if n := len(listesEnvoyees(t, d, horsLigne)); n != 0 {
		t.Errorf("%d envois au boîtier hors ligne", n)
	}
	var acquittee int64
	d.DB.QueryRow(`SELECT cles_version FROM boitiers WHERE id = ?`, boitier).Scan(&acquittee)
	if acquittee != 1 {
		t.Errorf("cles_version = %d", acquittee)
	}
	// A reconnection sends the list again: the box may have lost it.
	agents.Deconnecter(boitier)
	agents.Connecter(boitier)
	if n := len(listesEnvoyees(t, d, boitier)); n != 3 {
		t.Errorf("%d envois après reconnexion, 3 attendus", n)
	}
	// An acknowledgement of another version does not count.
	ajouterCle(t, d, lea)
	agents.Recevoir(boitier, m)
	s.tour(ctx)
	listes := listesEnvoyees(t, d, boitier)
	if len(listes) != 4 || listes[3].Version != 2 || len(listes[3].Cles) != 2 {
		t.Errorf("après ajout d'une clé : %+v", listes)
	}
}

// TestListeParGroupe: Sam's key (site Sud) goes to a Nord box when a group
// opens Nord to him, once even if he also has it directly; no longer after
// the group is archived.
func TestListeParGroupe(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	nord, sud := creerSite(t, d, "Nord"), creerSite(t, d, "Sud")
	sam := creerUtilisateur(t, d, "sam@example.test", "Sam", "technicien", false, sud)
	ajouterCle(t, d, sam)
	boitierNord := creerBoitier(t, d, "Relais-01", &nord)
	identifiantsNord := func() []string {
		t.Helper()
		cles, err := Liste(ctx, d, boitierNord)
		if err != nil {
			t.Fatal(err)
		}
		return identifiants(cles)
	}
	if got := identifiantsNord(); len(got) != 0 {
		t.Fatalf("avant le groupe : %v", got)
	}
	g := apptest.AccorderGroupe(t, d.DB, sam.ID, "Tout", nord, sud)
	apptest.AccorderGroupe(t, d.DB, sam.ID, "Nord encore", nord)
	if got := identifiantsNord(); !egales(got, []string{"sam"}) {
		t.Fatalf("par groupe : %v", got)
	}
	apptest.ArchiverGroupe(t, d.DB, g)
	if got := identifiantsNord(); !egales(got, []string{"sam"}) {
		t.Fatalf("un groupe encore : %v", got)
	}
	if _, err := d.DB.Exec(`UPDATE groupes_sites SET retire_le = 3`); err != nil {
		t.Fatal(err)
	}
	if got := identifiantsNord(); len(got) != 0 {
		t.Fatalf("groupes archivés : %v", got)
	}
}
