package stockagedistant_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/stockagedistant"
	"github.com/Ops-Lorva/relais/internal/store"
)

var (
	lea   = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Sites: []int64{1}}
	marc  = &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Sites: []int64{2}}
	bruno = &app.Utilisateur{ID: 3, Nom: "Bruno", Role: "admin", TousSites: true}
)

// Équipements du banc.
const (
	swAccueil = 7 // Clinique Nord, console1 de Relais-01, cisco-ios
	swEst     = 8 // Cabinet Est, Relais-02
	swInconnu = 9 // candidat, sans famille
)

const scriptStockage = 30

const manifesteStockage = `nom: Inventaire du stockage
version: "1.2.0"
public: technicien
besoin: [equipement]
roles: [inventaire-stockage]
familles: [cisco-ios]
parametres:
  - id: supprimer
    type: texte
executable: run.sh
`

type banc struct {
	t   *testing.T
	d   *app.Deps
	fa  *apptest.FauxAgents
	mux *http.ServeMux
}

// nouveauBanc : Relais-01 (Clinique Nord, en ligne) porte sw-accueil sur
// son port console1 ; Relais-02 (Cabinet Est) porte sw-est ; le script
// inventaire-stockage 1.2.0 est signé et publié vers tous les boîtiers.
func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id, version_agent, jeton_hash) VALUES (1, 'Relais-01', 1, '0.6.0', '` + store.HashJeton("jeton-1") + `'),
			(2, 'Relais-02', 2, '0.6.0', '` + store.HashJeton("jeton-2") + `')`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le, tous_sites, langue) VALUES (1, 'lea@example.test', 'Léa', 'technicien', 'x', 0, 0, 'fr'),
			(2, 'marc@example.test', 'Marc', 'technicien', 'x', 0, 0, 'fr'), (3, 'bruno@example.test', 'Bruno', 'admin', 'x', 0, 1, 'fr')`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (1, 1), (2, 2)`,
		`INSERT INTO ports_console (boitier_id, port_id, nom) VALUES (1, 'console1', 'sw-accueil')`,
		`INSERT INTO equipements (id, serie, nom, modele, famille, boitier_id, port_id, site_id) VALUES
			(7, 'FOC1', 'sw-accueil', 'WS-C2960X-24PS-L', 'cisco-ios', 1, 'console1', 1),
			(8, 'FOC2', 'sw-est', 'WS-C2960X-24PS-L', 'cisco-ios', 2, NULL, 2)`,
		`INSERT INTO equipements (id, serie, nom, adresse_gestion, boitier_id, site_id, candidat) VALUES (9, 'CAND-9', '', '192.0.2.9', 1, 1, 1)`,
		`INSERT INTO equipement_connexions (equipement_id, type, boitier_id, port_id, source, declaree) VALUES (7, 'console', 1, 'console1', 'console', 1)`,
		`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (30, 'inventaire-stockage', 'Inventaire du stockage', '1.2.0', 'technicien', '', '` + manifesteStockage + `', 'brouillon')`,
		`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
			VALUES ('script', 30, '0123456789abcdef', 'c', 'c2lnbmF0dXJl', 0, 1, '` + strings.Repeat("a", 64) + `', 100)`,
		`INSERT INTO publications (script_id, cible, publie_le) VALUES (30, 'tous', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &banc{t: t, d: d, fa: d.Agents.(*apptest.FauxAgents), mux: http.NewServeMux()}
	executions.Register(b.mux, d)
	stockagedistant.Register(b.mux, d)
	b.fa.Connecter(1)
	b.fa.Connecter(2)
	return b
}

// lire analyse des lignes structurées comme l'agent.
func lire(t *testing.T, s ...string) []lignes.Ligne {
	t.Helper()
	var l []lignes.Ligne
	for _, x := range s {
		ligne, ok := lignes.Analyser(x)
		if !ok {
			t.Fatalf("ligne mal formée : %s", x)
		}
		l = append(l, ligne)
	}
	return l
}

// flash range une lecture de sw-accueil : flash: de 120 Mo dont 20 Mo
// libres ; une image en service, deux inactives, un autre fichier.
func (b *banc) flash(exec string) {
	b.t.Helper()
	if err := stockagedistant.Ingerer(context.Background(), b.d, swAccueil, exec, lire(b.t,
		`@stockage fs=flash: total=120000000 libre=20000000`,
		`@fichier fs=flash: nom=c2960x-universalk9-mz.152-7.E9.bin taille=26000000 etat=en_service`,
		`@fichier fs=flash: nom=c2960x-universalk9-mz.152-4.E8.bin taille=25000000 etat=inactif`,
		`@fichier fs=flash: nom=c2960x-universalk9-mz.150-2.SE11.bin taille=15000000 etat=inactif`,
		`@fichier fs=flash: nom=vlan.dat taille=3000 etat=autre`,
	)); err != nil {
		b.t.Fatal(err)
	}
}

func (b *banc) lancements() []agentproto.ExecutionLancer {
	b.t.Helper()
	var l []agentproto.ExecutionLancer
	for _, e := range b.fa.Envois() {
		if e.Message.Type == agentproto.TExecutionLancer {
			var x agentproto.ExecutionLancer
			if err := e.Message.Lire(&x); err != nil {
				b.t.Fatal(err)
			}
			l = append(l, x)
		}
	}
	return l
}

func (b *banc) executions() int {
	b.t.Helper()
	var n int
	if err := b.d.DB.QueryRow(`SELECT COUNT(*) FROM executions`).Scan(&n); err != nil {
		b.t.Fatal(err)
	}
	return n
}

func (b *banc) servir(r *http.Request, u *app.Utilisateur) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	b.mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
	return w
}

func (b *banc) poster(chemin string, v url.Values, u *app.Utilisateur) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", chemin, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.servir(r, u)
}

// posterSession poste par une vraie session (auth.Middleware) de
// l'utilisateur id, ouverte avec le facteur donné : « passkey » vaut
// élévation, « totp » sans jeton d'élévation non.
func (b *banc) posterSession(chemin string, v url.Values, id int64, facteur string) *httptest.ResponseRecorder {
	b.t.Helper()
	jeton := fmt.Sprintf("session-%d-%s-%d", id, facteur, time.Now().UnixNano())
	if _, err := b.d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', ?)`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix(), facteur); err != nil {
		b.t.Fatal(err)
	}
	r := httptest.NewRequest("POST", chemin, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "text/html")
	r.AddCookie(&http.Cookie{Name: "relais_session", Value: jeton})
	w := httptest.NewRecorder()
	auth.Middleware(b.d, b.mux).ServeHTTP(w, apptest.EnLangue(r, "fr"))
	return w
}

func chemins(l []stockagedistant.Fichier) []string {
	var s []string
	for _, f := range l {
		s = append(s, f.Chemin())
	}
	return s
}

// TestIngerer : @stockage et @fichier forment une lecture ; les parties
// d'une même exécution s'ajoutent ; une exécution suivante fait foi seule ;
// les autres types et les lignes incomplètes sont ignorés.
func TestIngerer(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	b.flash("exec-1")
	// Deuxième partie de la même exécution : un second système de fichiers.
	if err := stockagedistant.Ingerer(ctx, b.d, swAccueil, "exec-1", append(lire(t,
		`@stockage fs=nvram: total=1000000 libre=900000`,
		`@interface nom=Gi1/0/1 etat=up`,
	), lignes.Ligne{Type: lignes.TypeFichier, Champs: map[string]string{"fs": "flash:", "taille": "12"}},
		lignes.Ligne{Type: lignes.TypeFichier, Champs: map[string]string{"fs": "flash:", "nom": "x.bin", "etat": "efface"}},
		lignes.Ligne{Type: lignes.TypeStockage, Champs: map[string]string{"fs": "", "libre": "1"}},
		lignes.Ligne{Type: lignes.TypeStockage, Champs: map[string]string{"fs": "disk0:", "libre": "-4"}},
	)); err != nil {
		t.Fatal(err)
	}
	l, err := stockagedistant.Lire(ctx, b.d, swAccueil)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Stockages) != 2 || l.Stockages[0].FS != "flash:" || l.Stockages[0].Libre != 20000000 || l.Stockages[1].FS != "nvram:" {
		t.Fatalf("stockages %+v", l.Stockages)
	}
	if len(l.Fichiers) != 4 || l.LuLe == 0 {
		t.Fatalf("fichiers %+v", l.Fichiers)
	}

	// Lecture suivante : elle seule fait foi.
	if err := stockagedistant.Ingerer(ctx, b.d, swAccueil, "exec-2", lire(t,
		`@stockage fs=flash: total=120000000 libre=60000000`,
		`@fichier fs=flash: nom=c2960x-universalk9-mz.152-7.E9.bin taille=26000000 etat=en_service`,
	)); err != nil {
		t.Fatal(err)
	}
	if l, err = stockagedistant.Lire(ctx, b.d, swAccueil); err != nil {
		t.Fatal(err)
	}
	if len(l.Stockages) != 1 || l.Stockages[0].Libre != 60000000 || len(l.Fichiers) != 1 {
		t.Fatalf("lecture suivante %+v", l)
	}
	// Les anciennes lectures restent.
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM equipement_fichiers WHERE equipement_id = ?`, swAccueil).Scan(&n)
	if n != 5 {
		t.Fatalf("%d fichiers gardés, 5 attendus", n)
	}
}

// TestRentre : le fichier rentre dans la place libre ; sans lecture, la
// réponse est « inconnu » (ok faux, manque nul).
func TestRentre(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	ok, manque, suppr, err := stockagedistant.Rentre(ctx, b.d, swAccueil, 10000000)
	if err != nil || ok || manque != 0 || suppr != nil {
		t.Fatalf("sans lecture : %v %d %v %v", ok, manque, suppr, err)
	}
	b.flash("exec-1")
	ok, manque, suppr, err = stockagedistant.Rentre(ctx, b.d, swAccueil, 20000000)
	if err != nil || !ok || manque != 0 || suppr != nil {
		t.Fatalf("rentre : %v %d %v %v", ok, manque, suppr, err)
	}
	// Le système de fichiers le plus libre compte.
	if err := stockagedistant.Ingerer(ctx, b.d, swAccueil, "exec-1", lire(t, `@stockage fs=flash1: total=64000000 libre=40000000`)); err != nil {
		t.Fatal(err)
	}
	if ok, _, _, _ = stockagedistant.Rentre(ctx, b.d, swAccueil, 30000000); !ok {
		t.Fatal("flash1: a la place")
	}
}

// TestManqueEtCandidats : il manque la différence ; les fichiers inactifs
// proposés suffisent, les plus gros d'abord, et pas un de trop ; si même
// tous les inactifs ne suffisent pas, aucun n'est proposé.
func TestManqueEtCandidats(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	b.flash("exec-1")
	ok, manque, suppr, err := stockagedistant.Rentre(ctx, b.d, swAccueil, 30000000)
	if err != nil || ok || manque != 10000000 {
		t.Fatalf("manque : %v %d %v", ok, manque, err)
	}
	if c := chemins(suppr); len(c) != 1 || c[0] != "flash:c2960x-universalk9-mz.152-4.E8.bin" {
		t.Fatalf("à supprimer %v", c)
	}
	_, manque, suppr, _ = stockagedistant.Rentre(ctx, b.d, swAccueil, 50000000)
	if c := chemins(suppr); manque != 30000000 || len(c) != 2 {
		t.Fatalf("deux inactifs : %d %v", manque, c)
	}
	ok, manque, suppr, _ = stockagedistant.Rentre(ctx, b.d, swAccueil, 70000000)
	if ok || manque != 50000000 || suppr != nil {
		t.Fatalf("trop gros : %v %d %v", ok, manque, suppr)
	}
}

// TestFichierEnServiceJamaisPropose : ni l'image en service ni un fichier
// « autre » ne sont proposés, même quand eux seuls feraient la place ; la
// page n'offre de case que pour les fichiers inactifs.
func TestFichierEnServiceJamaisPropose(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	if err := stockagedistant.Ingerer(ctx, b.d, swAccueil, "exec-1", lire(t,
		`@stockage fs=flash: total=64000000 libre=1000000`,
		`@fichier fs=flash: nom=en-service.bin taille=40000000 etat=en_service`,
		`@fichier fs=flash: nom=config.old taille=20000000 etat=autre`,
		`@fichier fs=flash: nom=ancienne.bin taille=2000000 etat=inactif`,
	)); err != nil {
		t.Fatal(err)
	}
	for _, taille := range []int64{2000000, 20000000, 40000000} {
		_, _, suppr, err := stockagedistant.Rentre(ctx, b.d, swAccueil, taille)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range suppr {
			if f.Etat != "inactif" {
				t.Fatalf("%d : %s proposé", taille, f.Chemin())
			}
		}
	}
	w := b.servir(httptest.NewRequest("GET", "/equipment/7/storage", nil), lea)
	if w.Code != http.StatusOK {
		t.Fatalf("page : %d", w.Code)
	}
	page := w.Body.String()
	if !strings.Contains(page, `value="flash:ancienne.bin"`) || strings.Contains(page, `value="flash:en-service.bin"`) ||
		strings.Contains(page, `value="flash:config.old"`) || !strings.Contains(page, "en-service.bin") {
		t.Fatalf("page :\n%s", page)
	}
}

// TestSuppressionSansAccord (Review Focus n° 5) : sans la case d'accord,
// rien ne part ; un fichier en service, autre ou inconnu n'est jamais
// supprimé ; avec l'accord et des fichiers inactifs seulement, le script
// du rôle inventaire-stockage part avec le paramètre supprimer.
func TestSuppressionSansAccord(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	b.flash("exec-1")
	inactif := "flash:c2960x-universalk9-mz.152-4.E8.bin"
	for _, c := range []struct {
		nom      string
		fichiers []string
		accord   bool
		attendu  error
	}{
		{"sans accord", []string{inactif}, false, stockagedistant.ErrSansAccord},
		{"aucun fichier", nil, true, stockagedistant.ErrAucunFichier},
		{"en service", []string{inactif, "flash:c2960x-universalk9-mz.152-7.E9.bin"}, true, stockagedistant.ErrNonInactif},
		{"autre", []string{"flash:vlan.dat"}, true, stockagedistant.ErrNonInactif},
		{"inconnu", []string{"flash:absent.bin"}, true, stockagedistant.ErrNonInactif},
		{"injection", []string{inactif + " flash:c2960x-universalk9-mz.152-7.E9.bin"}, true, stockagedistant.ErrNonInactif},
	} {
		t.Run(c.nom, func(t *testing.T) {
			if _, err := stockagedistant.Supprimer(ctx, b.d, lea, swAccueil, c.fichiers, c.accord); !errors.Is(err, c.attendu) {
				t.Fatalf("erreur %v, %v attendue", err, c.attendu)
			}
		})
	}
	// Par la page, session élevée : sans la case, refus, rien ne part.
	w := b.posterSession("/equipment/7/storage/delete", url.Values{"fichier": {inactif}}, lea.ID, "passkey")
	if w.Code != http.StatusConflict {
		t.Fatalf("page sans accord : %d", w.Code)
	}
	if l := b.lancements(); len(l) != 0 || b.executions() != 0 {
		t.Fatalf("lancements %+v", l)
	}

	// Avec l'accord : le script du rôle part, sur la console, au nom de Léa.
	w = b.posterSession("/equipment/7/storage/delete", url.Values{"fichier": {inactif, "flash:c2960x-universalk9-mz.150-2.SE11.bin"}, "accord": {"1"}}, lea.ID, "passkey")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("page avec accord : %d %s", w.Code, w.Body.String())
	}
	l := b.lancements()
	if len(l) != 1 {
		t.Fatalf("lancements %+v", l)
	}
	x := l[0]
	if x.Script.Slug != "inventaire-stockage" || x.Connexion != "console:console1" || x.UtilisateurID != lea.ID ||
		x.Params["supprimer"] != inactif+" flash:c2960x-universalk9-mz.150-2.SE11.bin" {
		t.Fatalf("lancement %+v", x)
	}
	if loc := w.Header().Get("Location"); loc != "/executions/"+x.ID {
		t.Fatalf("redirection %q", loc)
	}
	b.attribuee(x.ID, lea)
	var detail string
	var acteur sql.NullInt64
	if err := b.d.DB.QueryRow(`SELECT detail, acteur_id FROM journal WHERE action = 'storage.audit.delete'`).Scan(&detail, &acteur); err != nil ||
		!strings.Contains(detail, inactif) || !strings.Contains(detail, x.ID) || acteur.Int64 != lea.ID {
		t.Fatalf("journal %q %v %v", detail, acteur, err)
	}
}

// attribuee vérifie qu'une exécution est attribuée à u, sans déclencheur
// système, et journalisée à son nom.
func (b *banc) attribuee(id string, u *app.Utilisateur) {
	b.t.Helper()
	var lancePar sql.NullInt64
	var declencheur sql.NullString
	if err := b.d.DB.QueryRow(`SELECT lance_par, declencheur FROM executions WHERE id = ?`, id).Scan(&lancePar, &declencheur); err != nil {
		b.t.Fatal(err)
	}
	if lancePar.Int64 != u.ID || declencheur.Valid {
		b.t.Fatalf("exécution %s : lancée par %v, déclencheur %v", id, lancePar, declencheur)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'executions.audit.started' AND acteur_id = ? AND detail LIKE ?`, u.ID, id+"%").Scan(&n)
	if n != 1 {
		b.t.Fatalf("journal du lancement %s : %d ligne(s) au nom de %s", id, n, u.Nom)
	}
}

// TestDroitsSuppression : supprimer sur l'équipement exige un technicien
// du site (ou un admin) et une session élevée ; un client, un compte en
// lecture seule ou un technicien sans élévation n'obtiennent rien.
func TestDroitsSuppression(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	b.flash("exec-1")
	inactif := "flash:c2960x-universalk9-mz.152-4.E8.bin"
	client := &app.Utilisateur{ID: 9, Nom: "Client", Role: "client", TousSites: true}
	lecteur := &app.Utilisateur{ID: 10, Nom: "Lecteur", Role: "lecture", Sites: []int64{1}}
	for _, u := range []*app.Utilisateur{client, lecteur} {
		if _, err := stockagedistant.Supprimer(ctx, b.d, u, swAccueil, []string{inactif}, true); !errors.Is(err, stockagedistant.ErrInterdit) {
			t.Fatalf("%s : %v", u.Nom, err)
		}
		if w := b.poster("/equipment/7/storage/delete", url.Values{"fichier": {inactif}, "accord": {"1"}}, u); w.Code != http.StatusForbidden {
			t.Fatalf("%s par la page : %d", u.Nom, w.Code)
		}
	}
	// Technicienne du site, session sans élévation : refus.
	if w := b.posterSession("/equipment/7/storage/delete", url.Values{"fichier": {inactif}, "accord": {"1"}}, lea.ID, "totp"); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if l := b.lancements(); len(l) != 0 || b.executions() != 0 {
		t.Fatalf("lancements %+v", l)
	}
	// Élevée : acceptée, à son nom.
	w := b.posterSession("/equipment/7/storage/delete", url.Values{"fichier": {inactif}, "accord": {"1"}}, lea.ID, "passkey")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("technicienne élevée : %d %s", w.Code, w.Body.String())
	}
	l := b.lancements()
	if len(l) != 1 || l[0].UtilisateurID != lea.ID {
		t.Fatalf("lancements %+v", l)
	}
	b.attribuee(l[0].ID, lea)
}

// TestRelireALaDemande : « Relire » sur la page exige un technicien du
// site (ou un admin) ; la relecture lui est attribuée.
func TestRelireALaDemande(t *testing.T) {
	b := nouveauBanc(t)
	client := &app.Utilisateur{ID: 9, Nom: "Client", Role: "client", TousSites: true}
	lecteur := &app.Utilisateur{ID: 10, Nom: "Lecteur", Role: "lecture", Sites: []int64{1}}
	for _, u := range []*app.Utilisateur{client, lecteur} {
		if w := b.poster("/equipment/7/storage/read", nil, u); w.Code != http.StatusForbidden {
			t.Fatalf("%s : %d", u.Nom, w.Code)
		}
		if _, err := stockagedistant.RelirePour(context.Background(), b.d, u, swAccueil); !errors.Is(err, stockagedistant.ErrInterdit) {
			t.Fatalf("%s : %v", u.Nom, err)
		}
	}
	if len(b.lancements()) != 0 {
		t.Fatal("lancé")
	}
	w := b.poster("/equipment/7/storage/read", nil, lea)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("Léa : %d", w.Code)
	}
	l := b.lancements()
	if len(l) != 1 || l[0].UtilisateurID != lea.ID || len(l[0].Params) != 0 {
		t.Fatalf("lancements %+v", l)
	}
	b.attribuee(l[0].ID, lea)
}

// TestSansConsoleRefuse : un équipement joint seulement par son adresse
// de gestion n'est ni relu ni nettoyé (SSH sans identifiant du coffre) :
// refus clair, rien n'est lancé.
func TestSansConsoleRefuse(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	if _, err := b.d.DB.Exec(`INSERT INTO equipements (id, serie, nom, famille, adresse_gestion, boitier_id, site_id) VALUES
		(10, 'FOC10', 'sw-etage', 'cisco-ios', '192.0.2.10', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := stockagedistant.Relire(ctx, b.d, 10); !errors.Is(err, stockagedistant.ErrSansConsole) {
		t.Fatalf("Relire : %v", err)
	}
	if _, err := stockagedistant.RelirePour(ctx, b.d, lea, 10); !errors.Is(err, stockagedistant.ErrSansConsole) {
		t.Fatalf("RelirePour : %v", err)
	}
	w := b.poster("/equipment/10/storage/read", nil, lea)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "port console") {
		t.Fatalf("page : %d", w.Code)
	}
	if len(b.lancements()) != 0 {
		t.Fatal("lancé sans console")
	}
}

// TestRelire : la relecture lance le script publié du rôle pour la
// famille de l'équipement, sans paramètre ; jamais pour un candidat, ni
// pendant une opération préparée en cours sur le boîtier.
func TestRelire(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	id, err := stockagedistant.Relire(ctx, b.d, swAccueil)
	if err != nil {
		t.Fatal(err)
	}
	l := b.lancements()
	if len(l) != 1 || l[0].ID != id || len(l[0].Params) != 0 || l[0].Connexion != "console:console1" {
		t.Fatalf("lancements %+v", l)
	}
	var declencheur string
	b.d.DB.QueryRow(`SELECT declencheur FROM executions WHERE id = ?`, id).Scan(&declencheur)
	if declencheur != executions.DeclencheurSysteme {
		t.Fatalf("déclencheur %q", declencheur)
	}
	if _, err := stockagedistant.Relire(ctx, b.d, swInconnu); !errors.Is(err, stockagedistant.ErrIndisponible) {
		t.Fatalf("candidat : %v", err)
	}
	if _, err := b.d.DB.Exec(`INSERT INTO operations (boitier_id, script_id, jusqua, lancee_le) VALUES (1, 30, 9999999999, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := stockagedistant.Relire(ctx, b.d, swAccueil); !errors.Is(err, stockagedistant.ErrOccupe) {
		t.Fatalf("pendant une opération : %v", err)
	}
	if len(b.lancements()) != 1 {
		t.Fatal("relancé")
	}
}

// TestEnvoyerVers : la page d'un fichier de la bibliothèque dit, pour
// chaque boîtier visible en ligne, si le fichier rentre sur l'équipement
// branché, sinon ce qu'il manque et les fichiers inactifs à supprimer.
func TestEnvoyerVers(t *testing.T) {
	b := nouveauBanc(t)
	bibliotheque.Register(b.mux, b.d)
	ctx := context.Background()
	b.flash("exec-1")
	dossier, err := bibliotheque.CreerDossier(ctx, b.d, nil, "Cisco")
	if err != nil {
		t.Fatal(err)
	}
	id, err := bibliotheque.AjouterFichier(ctx, b.d, dossier, "c2960x-universalk9-mz.152-7.E10.bin", strings.NewReader("image"), 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.d.DB.Exec(`UPDATE fichiers SET taille = 30000000 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	w := b.servir(httptest.NewRequest("GET", "/library/files/"+strconv.FormatInt(id, 10), nil), bruno)
	if w.Code != http.StatusOK {
		t.Fatalf("page : %d", w.Code)
	}
	page := w.Body.String()
	for _, veut := range []string{`href="/equipment/7/storage"`, "sw-accueil", "Manque", "flash:c2960x-universalk9-mz.152-4.E8.bin", "sw-est", "Stockage non lu"} {
		if !strings.Contains(page, veut) {
			t.Fatalf("%q absent :\n%s", veut, page)
		}
	}
	if strings.Contains(page, "flash:c2960x-universalk9-mz.150-2.SE11.bin") || strings.Contains(page, "c2960x-universalk9-mz.152-7.E9.bin") {
		t.Fatalf("fichier de trop proposé :\n%s", page)
	}
	if _, err := b.d.DB.Exec(`UPDATE fichiers SET taille = 1000 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	page = b.servir(httptest.NewRequest("GET", "/library/files/"+strconv.FormatInt(id, 10), nil), lea).Body.String()
	if !strings.Contains(page, "Rentre") || strings.Contains(page, "sw-est") {
		t.Fatalf("Léa :\n%s", page)
	}
}

// TestAutreSite : la page et la suppression d'un équipement d'un autre
// site sont introuvables pour le technicien.
func TestAutreSite(t *testing.T) {
	b := nouveauBanc(t)
	b.flash("exec-1")
	if w := b.servir(httptest.NewRequest("GET", "/equipment/7/storage", nil), marc); w.Code != http.StatusNotFound {
		t.Fatalf("page : %d", w.Code)
	}
	w := b.posterSession("/equipment/7/storage/delete", url.Values{"fichier": {"flash:c2960x-universalk9-mz.152-4.E8.bin"}, "accord": {"1"}}, marc.ID, "passkey")
	if w.Code != http.StatusNotFound {
		t.Fatalf("suppression : %d", w.Code)
	}
	if _, err := stockagedistant.Supprimer(context.Background(), b.d, marc, swAccueil, []string{"flash:c2960x-universalk9-mz.152-4.E8.bin"}, true); !errors.Is(err, stockagedistant.ErrIntrouvable) {
		t.Fatalf("Supprimer : %v", err)
	}
	if w := b.servir(httptest.NewRequest("GET", "/equipment/7/storage", nil), bruno); w.Code != http.StatusOK {
		t.Fatalf("admin : %d", w.Code)
	}
	if len(b.lancements()) != 0 {
		t.Fatal("lancé")
	}
}
