package operations_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/operations"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/store/storetest"
)

var (
	lea   = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
	marc  = &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
	bruno = &app.Utilisateur{ID: 3, Nom: "Bruno", Role: "admin", TousSites: true}
)

// Objets du banc.
const (
	scriptMaj        = 40 // mise-a-jour-ios, public client
	scriptTechnicien = 41 // public technicien
	imageE10         = 50 // 30 Mo, liste de modèles : WS-C2960X-24PS-L, WS-C2960X-48FPD-L
	imageCat9k       = 51 // liste de modèles : C9200L-24P-4G
	imageE11         = 52 // 10 Mo, sans liste de modèles
	imageSite2       = 53 // dossier du Cabinet Est
	secret           = "s3cret-operation"
)

const manifesteMaj = `nom: Mise à jour IOS
version: "1.0.0"
public: client
besoin: [console]
parametres:
  - id: image
    type: fichier
    requis: true
  - id: liberer_flash
    type: case
  - id: acces
    type: identifiant
  - id: modeles
    type: texte
    motif: "^([A-Za-z0-9/._-]+(, ?[A-Za-z0-9/._-]+)*)?$"
etapes: ["Équipement détecté", "Image compatible", "Image copiée", "Redémarrage"]
duree_max: 1h
executable: run.sh
`

const manifesteTechnicien = `nom: Diagnostic
version: "1.0.0"
public: technicien
besoin: [console]
executable: run.sh
`

type banc struct {
	t     *testing.T
	d     *app.Deps
	fa    *apptest.FauxAgents
	mux   *http.ServeMux
	acces int64 // identifiant du coffre du site 1
	evts  chan evenements.Evenement
}

// nouveauBanc : Relais-01 (Clinique Nord, en ligne) a deux consoles,
// console1 où le nom sw-accueil a été lu, console2 sans nom, et une
// adresse SSH déclarée 192.0.2.10 (nom lu rt-accueil) ; une adresse
// 192.0.2.11 y a été retirée. Relais-02 (Cabinet Est) est en ligne. La
// mise à jour IOS (public client) et un diagnostic (public technicien)
// sont signés et publiés vers tous les boîtiers. Aucun inventaire.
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
		`INSERT INTO ports_console (boitier_id, port_id, nom, nom_lu) VALUES (1, 'console1', 'usb-FTDI-1', 'sw-accueil'), (1, 'console2', 'usb-FTDI-2', NULL),
			(2, 'console1', '', NULL)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, nom_lu, ajoutee_le, retiree_le) VALUES
			(1, 'ssh', '192.0.2.10', 22, 'rt-accueil', 1, NULL), (1, 'ssh', '192.0.2.11', 22, NULL, 1, 2)`,
		`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES
			(40, 'mise-a-jour-ios', 'Mise à jour IOS', '1.0.0', 'client', 'console', '` + manifesteMaj + `', 'brouillon'),
			(41, 'diagnostic', 'Diagnostic', '1.0.0', 'technicien', 'console', '` + manifesteTechnicien + `', 'brouillon')`,
		`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
			VALUES ('script', 40, '0123456789abcdef', 'c', 'c2lnbmF0dXJl', 0, 1, '` + strings.Repeat("a", 64) + `', 100),
			('script', 41, '0123456789abcdef', 'c', 'c2lnbmF0dXJl', 0, 1, '` + strings.Repeat("b", 64) + `', 100)`,
		`INSERT INTO publications (script_id, cible, publie_le) VALUES (40, 'tous', 1), (41, 'tous', 1)`,
		`INSERT INTO dossiers (id, parent_id, nom) VALUES (1, NULL, 'IOS')`,
		`INSERT INTO dossiers (id, parent_id, nom, site_id) VALUES (2, NULL, '', 2)`,
		`INSERT INTO fichiers (id, dossier_id, nom, taille, sha512, md5, type, compatibilite, chemin) VALUES
			(50, 1, 'c2960x-universalk9-mz.152-7.E10.bin', 30000000, 'sha-e10', 'md5-e10', 'Image système', 'WS-C2960X-24PS-L, WS-C2960X-48FPD-L', 'f/50'),
			(51, 1, 'cat9k_iosxe.17.09.04a.SPA.bin', 10000000, 'sha-9k', 'md5-9k', 'Image système', 'C9200L-24P-4G', 'f/51'),
			(52, 1, 'c2960x-universalk9-mz.152-7.E11.bin', 10000000, 'sha-e11', 'md5-e11', 'Image système', '', 'f/52'),
			(53, 2, 'c2960x-universalk9-mz.152-7.E12.bin', 10000000, 'sha-e12', 'md5-e12', 'Image système', '', 'f/53')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	b := &banc{t: t, d: d, fa: d.Agents.(*apptest.FauxAgents), mux: http.NewServeMux(), evts: make(chan evenements.Evenement, 64)}
	d.Evenements.Abonner(func(e evenements.Evenement) { b.evts <- e })
	b.acces = b.identifiant("admin-switchs", "site", 1, "admin", secret)
	executions.Register(b.mux, d)
	operations.Register(b.mux, d)
	b.fa.Connecter(1)
	b.fa.Connecter(2)
	return b
}

// identifiant crée un identifiant scellé et rend son id.
func (b *banc) identifiant(nom, portee string, site any, user, mdp string) int64 {
	b.t.Helper()
	u, _ := b.d.Cles.Sceller([]byte(user))
	m, _ := b.d.Cles.Sceller([]byte(mdp))
	res, err := b.d.DB.Exec(`INSERT INTO identifiants (nom, utilisateur, mdp, portee, site_id, cree_le) VALUES (?, ?, ?, ?, ?, 0)`,
		nom, u, m, portee, site)
	if err != nil {
		b.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// demande : la mise à jour par console1 avec l'image E11 et
// l'identifiant du site, pour 7 jours.
func (b *banc) demande() operations.Demande {
	return operations.Demande{BoitierID: 1, Connexion: "console:console1", ScriptID: scriptMaj, FichierID: imageE11,
		IdentifiantID: b.acces, Jours: 7}
}

func (b *banc) preparer(u *app.Utilisateur, dem operations.Demande) int64 {
	b.t.Helper()
	id, err := operations.Preparer(context.Background(), b.d, u, dem)
	if err != nil {
		b.t.Fatalf("préparation : %v", err)
	}
	return id
}

// envois rend les messages de type t envoyés au boîtier.
func envois[T any](b *banc, boitierID int64, t string) []T {
	b.t.Helper()
	var l []T
	for _, e := range b.fa.Envois() {
		if e.BoitierID == boitierID && e.Message.Type == t {
			var x T
			if err := e.Message.Lire(&x); err != nil {
				b.t.Fatal(err)
			}
			l = append(l, x)
		}
	}
	return l
}

// brut rend le JSON des messages de type t envoyés.
func (b *banc) brut(t string) string {
	var s strings.Builder
	for _, e := range b.fa.Envois() {
		if e.Message.Type == t {
			x, _ := json.Marshal(e.Message)
			s.Write(x)
		}
	}
	return s.String()
}

// demarrer simule l'appui sur « Démarrer » du boîtier, avec le corps
// donné tel quel.
func (b *banc) demarrer(boitierID int64, corps string) {
	b.t.Helper()
	b.fa.Recevoir(boitierID, agentproto.Message{Type: agentproto.TOperationDemarrer, Data: json.RawMessage(corps)})
}

func (b *banc) colonnes(id int64) (lancee, terminee, annulee, jusqua int64, exec, resultat string) {
	b.t.Helper()
	if err := b.d.DB.QueryRow(`SELECT IFNULL(lancee_le, 0), IFNULL(terminee_le, 0), IFNULL(annulee_le, 0), jusqua, IFNULL(execution_id, ''), IFNULL(resultat, '')
		FROM operations WHERE id = ?`, id).Scan(&lancee, &terminee, &annulee, &jusqua, &exec, &resultat); err != nil {
		b.t.Fatal(err)
	}
	return
}

// attendre rend le premier événement du type publié dans la seconde.
func (b *banc) attendre(t evenements.Type) (evenements.Evenement, bool) {
	limite := time.After(time.Second)
	for {
		select {
		case e := <-b.evts:
			if e.Type == t {
				return e, true
			}
		case <-limite:
			return evenements.Evenement{}, false
		}
	}
}

// TestPreparerControles : script public technicien, connexion non
// déclarée ou retirée, identifiant hors portée, fichier d'un autre site,
// sans image, durée hors liste : refusés ; un technicien d'un autre site
// ne prépare rien. Rien n'est inscrit ni envoyé pour un refus.
func TestPreparerControles(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	autreSite := b.identifiant("admin-est", "site", 2, "admin", "autre")
	cas := []struct {
		nom     string
		u       *app.Utilisateur
		modif   func(*operations.Demande)
		attendu error
	}{
		{"script public technicien", lea, func(d *operations.Demande) { d.ScriptID = scriptTechnicien; d.FichierID = 0; d.IdentifiantID = 0 }, operations.ErrPublic},
		{"connexion non déclarée", lea, func(d *operations.Demande) { d.Connexion = "ssh:192.0.2.50" }, operations.ErrConnexion},
		{"adresse retirée", lea, func(d *operations.Demande) { d.Connexion = "ssh:192.0.2.11" }, operations.ErrConnexion},
		{"console absente", lea, func(d *operations.Demande) { d.Connexion = "console:console9" }, operations.ErrConnexion},
		{"identifiant d'un autre site", lea, func(d *operations.Demande) { d.IdentifiantID = autreSite }, operations.ErrIdentifiant},
		{"fichier d'un autre site", bruno, func(d *operations.Demande) { d.FichierID = imageSite2 }, operations.ErrFichier},
		{"sans image", lea, func(d *operations.Demande) { d.FichierID = 0 }, operations.ErrFichier},
		{"durée hors liste", lea, func(d *operations.Demande) { d.Jours = 30 }, operations.ErrDemande},
		{"technicien d'un autre site", marc, func(*operations.Demande) {}, operations.ErrIntrouvable},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			dem := b.demande()
			c.modif(&dem)
			if _, err := operations.Preparer(ctx, b.d, c.u, dem); !errors.Is(err, c.attendu) {
				t.Fatalf("erreur %v, %v attendue", err, c.attendu)
			}
		})
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM operations`).Scan(&n)
	if n != 0 || len(envois[agentproto.Operation](b, 1, agentproto.TOperation)) != 0 {
		t.Fatalf("%d opérations inscrites après des refus", n)
	}
}

// TestPreparerFichierSensible : une configuration (dossier sensible) ne
// part vers le boîtier que sous élévation, depuis le dossier du site du
// boîtier ; une configuration sans site ne part pas vers un boîtier de
// site. L'envoi accepté est journalisé comme un envoi sensible.
func TestPreparerFichierSensible(t *testing.T) {
	b := nouveauBanc(t)
	for _, q := range []string{
		`INSERT INTO dossiers (id, parent_id, nom, site_id) VALUES (3, NULL, '', 1)`,
		`INSERT INTO dossiers (id, parent_id, nom, site_id, sensible) VALUES (4, 3, 'Configurations', 1, 1), (5, 1, 'Configurations', NULL, 1)`,
		`INSERT INTO fichiers (id, dossier_id, nom, taille, sha512, md5, type, compatibilite, chemin) VALUES
			(60, 4, 'sw-accueil_2026-12-05_0100.cfg', 10, 'sha-c1', 'md5-c1', '', '', 'f/60'),
			(61, 5, 'sw-x_2026-12-05_0100.cfg', 10, 'sha-c2', 'md5-c2', '', '', 'f/61')`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	eleve := auth.MarquerEleve(context.Background())
	dem := b.demande()
	dem.FichierID = 60
	if _, err := operations.Preparer(context.Background(), b.d, lea, dem); !errors.Is(err, operations.ErrFichier) {
		t.Errorf("sans élévation : %v", err)
	}
	dem.FichierID = 61
	if _, err := operations.Preparer(eleve, b.d, bruno, dem); !errors.Is(err, operations.ErrFichier) {
		t.Errorf("configuration sans site vers un boîtier de site : %v", err)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM operations`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d opérations inscrites après des refus", n)
	}
	dem.FichierID = 60
	if _, err := operations.Preparer(eleve, b.d, lea, dem); err != nil {
		t.Fatalf("élevé, configuration du site : %v", err)
	}
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'library.audit.sensitive_sent' AND detail = 'sw-accueil_2026-12-05_0100.cfg'`).Scan(&n)
	if n != 1 {
		t.Errorf("%d ligne(s) de journal sensible", n)
	}
}

// TestPreparerSurConnexion : une opération vise le boîtier et une de ses
// connexions (console, adresse SSH déclarée), sans équipement : le hub ne
// contrôle ni le modèle ni la place (le script le fait au lancement),
// equipement_id reste vide, le titre par défaut nomme la connexion par
// son nom affiché, et l'accord pour libérer la flash part tel quel.
func TestPreparerSurConnexion(t *testing.T) {
	b := nouveauBanc(t)
	cas := []struct {
		connexion string
		fichier   int64
		titre     string
	}{
		{"console:console1", imageE11, "Mise à jour IOS · sw-accueil"},
		{"console:console2", imageCat9k, "Mise à jour IOS · Console 2"},
		{"ssh:192.0.2.10", imageE10, "Mise à jour IOS · rt-accueil"},
	}
	for _, c := range cas {
		dem := b.demande()
		dem.Connexion, dem.FichierID, dem.LibererFlash = c.connexion, c.fichier, true
		id := b.preparer(lea, dem)
		var equipement *int64
		var connexion, titre, params string
		if err := b.d.DB.QueryRow(`SELECT equipement_id, connexion, titre, params FROM operations WHERE id = ?`, id).
			Scan(&equipement, &connexion, &titre, &params); err != nil {
			t.Fatal(err)
		}
		if equipement != nil || connexion != c.connexion || titre != c.titre || !strings.Contains(params, `"liberer_flash":"true"`) {
			t.Fatalf("%s : equipement_id %v, connexion %q, titre %q, params %s", c.connexion, equipement, connexion, titre, params)
		}
	}
	if ops := envois[agentproto.Operation](b, 1, agentproto.TOperation); len(ops) != 3 || ops[2].Connexion != "ssh:192.0.2.10" {
		t.Fatalf("operations envoyées %+v", ops)
	}
}

// TestModelesPreremplis : le paramètre modeles laissé vide prend la
// liste de compatibilité du fichier de la bibliothèque (contrôle de
// modèle gardé par le script, sans inventaire) ; sans liste, il reste
// absent.
func TestModelesPreremplis(t *testing.T) {
	b := nouveauBanc(t)
	dem := b.demande()
	dem.FichierID = imageE10
	b.preparer(lea, dem)
	b.preparer(lea, b.demande()) // E11 : sans liste
	ops := envois[agentproto.Operation](b, 1, agentproto.TOperation)
	if len(ops) != 2 {
		t.Fatalf("%d opérations envoyées", len(ops))
	}
	if m := ops[0].Params["modeles"]; m != "WS-C2960X-24PS-L,WS-C2960X-48FPD-L" {
		t.Fatalf("modeles %q", m)
	}
	if m, ok := ops[1].Params["modeles"]; ok {
		t.Fatalf("modeles %q sans liste de compatibilité", m)
	}
}

// TestModelesSaisisGardes : une liste saisie par le technicien est
// gardée telle quelle, même si le fichier porte la sienne ; une saisie
// hors du motif du manifeste est refusée.
func TestModelesSaisisGardes(t *testing.T) {
	b := nouveauBanc(t)
	dem := b.demande()
	dem.FichierID, dem.Modeles = imageE10, " WS-C2960X-24TS-L "
	b.preparer(lea, dem)
	if ops := envois[agentproto.Operation](b, 1, agentproto.TOperation); len(ops) != 1 || ops[0].Params["modeles"] != "WS-C2960X-24TS-L" {
		t.Fatalf("operations %+v", ops)
	}
	dem.Modeles = "WS-C2960X;reload"
	if _, err := operations.Preparer(context.Background(), b.d, lea, dem); !errors.Is(err, operations.ErrDemande) {
		t.Fatalf("modèles hors motif : %v", err)
	}
	// Un script sans paramètre modeles ne reçoit rien.
	dem = b.demande()
	dem.ScriptID, dem.FichierID, dem.IdentifiantID, dem.Modeles = scriptTechnicien, 0, 0, "X"
	if _, err := operations.Preparer(context.Background(), b.d, lea, dem); !errors.Is(err, operations.ErrPublic) {
		t.Fatalf("script technicien : %v", err)
	}
}

// TestPrefillDepuisTerminal : /operations/new?boitier=&connexion=&script=
// (lien de l'onglet Terminal) ouvre le formulaire sur la connexion et le
// script choisis ; la liste des connexions vient des connexions du
// boîtier (nom affiché), sans l'adresse retirée ; les fichiers ne sont
// plus filtrés par modèle.
func TestPrefillDepuisTerminal(t *testing.T) {
	b := nouveauBanc(t)
	w := b.servir(httptest.NewRequest("GET", "/operations/new?boitier=1&connexion=ssh:192.0.2.10&script=40", nil), lea)
	corps := w.Body.String()
	for _, attendu := range []string{`value="ssh:192.0.2.10" selected`, `value="40" selected`, "rt-accueil", "sw-accueil", "Console 2",
		"cat9k_iosxe", `name="models"`, `name="connection" value="ssh:192.0.2.10"`} {
		if !strings.Contains(corps, attendu) {
			t.Fatalf("formulaire %d sans %q : %s", w.Code, attendu, corps)
		}
	}
	if strings.Contains(corps, "192.0.2.11") {
		t.Fatal("adresse retirée proposée")
	}
	// Anciens noms de paramètres : toujours compris.
	w = b.servir(httptest.NewRequest("GET", "/operations/new?device=1&connection=console:console1", nil), lea)
	if !strings.Contains(w.Body.String(), `value="console:console1" selected`) {
		t.Fatalf("ancien lien : %s", w.Body.String())
	}
}

// TestSecretsAuLancementSeulement : le message operation ne porte aucun
// secret (ni valeur, ni id d'identifiant) ; execution.lancer, au
// démarrage, porte l'identifiant de l'opération.
func TestSecretsAuLancementSeulement(t *testing.T) {
	b := nouveauBanc(t)
	id := b.preparer(lea, b.demande())
	ops := envois[agentproto.Operation](b, 1, agentproto.TOperation)
	if len(ops) != 1 {
		t.Fatalf("operation envoyée %d fois", len(ops))
	}
	o := ops[0]
	if o.ID != id || o.Connexion != "console:console1" || o.Script.Slug != "mise-a-jour-ios" || len(o.Etapes) != 4 ||
		len(o.Fichiers) != 1 || o.Fichiers[0].ID != imageE11 || o.Fichiers[0].MD5 != "md5-e11" || o.Fichiers[0].Jusqua != o.Jusqua {
		t.Fatalf("operation %+v", o)
	}
	if o.Params["image"] != "c2960x-universalk9-mz.152-7.E11.bin" || o.Params["image_md5"] != "md5-e11" {
		t.Fatalf("params %+v", o.Params)
	}
	if j := time.Until(time.Unix(o.Jusqua, 0)); j < 7*24*time.Hour-time.Minute || j > 7*24*time.Hour {
		t.Fatalf("jusqua dans %v", j)
	}
	brut := b.brut(agentproto.TOperation)
	if strings.Contains(brut, secret) || strings.Contains(brut, "admin-switchs") || strings.Contains(brut, "acces") {
		t.Fatalf("secret dans operation : %s", brut)
	}
	if strings.Contains(b.brut(agentproto.TExecutionLancer), secret) {
		t.Fatal("secret parti avant le démarrage")
	}
	// Le fichier est servi pendant toute la durée de l'opération.
	var jusqua int64
	if err := b.d.DB.QueryRow(`SELECT t.jusqua FROM transferts t JOIN operations o ON o.transfert_id = t.id WHERE o.id = ?`, id).Scan(&jusqua); err != nil || jusqua != o.Jusqua {
		t.Fatalf("transfert jusqua %d (%v), %d attendu", jusqua, err, o.Jusqua)
	}

	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, id))
	l := envois[agentproto.ExecutionLancer](b, 1, agentproto.TExecutionLancer)
	if len(l) != 1 {
		t.Fatalf("%d lancements", len(l))
	}
	if l[0].Origine != agentproto.OrigineClient || l[0].Secrets[agentproto.VariableIdentifiant("acces", agentproto.ChampPass)] != secret {
		t.Fatalf("lancement %+v", l[0])
	}
}

// TestClientNeChoisitPas : le boîtier ne transmet que l'id ; tout autre
// champ (image, accord, connexion, identifiant) est ignoré, le lancement
// porte ce que le technicien a préparé. Une opération d'un autre boîtier
// ne se lance pas, et une opération ne se lance qu'une fois.
func TestClientNeChoisitPas(t *testing.T) {
	b := nouveauBanc(t)
	id := b.preparer(lea, b.demande())

	b.demarrer(2, fmt.Sprintf(`{"id":%d}`, id))
	if l := envois[agentproto.ExecutionLancer](b, 2, agentproto.TExecutionLancer); len(l) != 0 {
		t.Fatalf("lancée depuis un autre boîtier : %+v", l)
	}
	if lancee, _, _, _, _, _ := b.colonnes(id); lancee != 0 {
		t.Fatal("marquée lancée par un autre boîtier")
	}

	b.demarrer(1, fmt.Sprintf(`{"id":%d,"params":{"image":"cat9k_iosxe.17.09.04a.SPA.bin","liberer_flash":"true"},
		"fichier":%d,"connexion":"console:console2","identifiant":99,"script":{"slug":"diagnostic"},"forcer":true}`, id, imageCat9k))
	l := envois[agentproto.ExecutionLancer](b, 1, agentproto.TExecutionLancer)
	if len(l) != 1 {
		t.Fatalf("%d lancements", len(l))
	}
	x := l[0]
	if x.Script.Slug != "mise-a-jour-ios" || x.Connexion != "console:console1" || x.Params["image"] != "c2960x-universalk9-mz.152-7.E11.bin" ||
		x.Params["liberer_flash"] != "false" || len(x.Params) != 4 {
		t.Fatalf("lancement %+v", x)
	}
	lancee, _, _, _, exec, _ := b.colonnes(id)
	if lancee == 0 || exec != x.ID {
		t.Fatalf("lancee_le %d, execution %q", lancee, exec)
	}
	var decl string
	b.d.DB.QueryRow(`SELECT declencheur FROM executions WHERE id = ?`, exec).Scan(&decl)
	if decl != executions.DeclencheurClient {
		t.Fatalf("déclencheur %q", decl)
	}

	// Deuxième appui : rien.
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, id))
	if l := envois[agentproto.ExecutionLancer](b, 1, agentproto.TExecutionLancer); len(l) != 1 {
		t.Fatalf("%d lancements après un second appui", len(l))
	}
	if _, err := operations.Lancer(context.Background(), b.d, 1, id); !errors.Is(err, operations.ErrDejaLancee) {
		t.Fatalf("relance : %v", err)
	}
}

// TestOperationExpiree : passé jusqua, l'opération ne se lance pas ; le
// boîtier reçoit operation.annuler ; le suivi la marque expirée, sans
// lancee_le ni terminee_le, et elle ne bloque plus les relectures.
func TestOperationExpiree(t *testing.T) {
	b := nouveauBanc(t)
	id := b.preparer(lea, b.demande())
	passe := time.Now().Add(-time.Minute).Unix()
	if _, err := b.d.DB.Exec(`UPDATE operations SET jusqua = ? WHERE id = ?`, passe, id); err != nil {
		t.Fatal(err)
	}
	if _, err := operations.Lancer(context.Background(), b.d, 1, id); !errors.Is(err, operations.ErrExpiree) {
		t.Fatalf("lancement : %v", err)
	}
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, id))
	if l := envois[agentproto.ExecutionLancer](b, 1, agentproto.TExecutionLancer); len(l) != 0 {
		t.Fatalf("opération expirée lancée : %+v", l)
	}
	if a := envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler); len(a) == 0 || a[0].ID != id {
		t.Fatalf("operation.annuler %+v", a)
	}
	if err := operations.Suivre(context.Background(), b.d, time.Now()); err != nil {
		t.Fatal(err)
	}
	lancee, terminee, annulee, _, exec, resultat := b.colonnes(id)
	if lancee != 0 || terminee != 0 || annulee != 0 || exec != "" || resultat != operations.ResultatExpiree {
		t.Fatalf("colonnes %d %d %d %q %q", lancee, terminee, annulee, exec, resultat)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM operations WHERE boitier_id = 1 AND annulee_le IS NULL AND terminee_le IS NULL AND jusqua > ?`, time.Now().Unix()).Scan(&n)
	if n != 0 {
		t.Fatal("l'opération expirée bloque encore les relectures")
	}
}

// TestDemarrerDejaLancee : un appui sur une opération déjà lancée ou
// close (lancement refusé par le boîtier, arrivé après son délai) ne
// relance rien et la retire du boîtier, qui la croyait encore prête.
func TestDemarrerDejaLancee(t *testing.T) {
	b := nouveauBanc(t)
	id := b.preparer(lea, b.demande())
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, id))
	if a := envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler); len(a) != 0 {
		t.Fatalf("operation.annuler au lancement : %+v", a)
	}
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, id))
	if a := envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler); len(a) != 1 || a[0].ID != id {
		t.Fatalf("lancée : operation.annuler %+v", a)
	}
	if _, err := b.d.DB.Exec(`UPDATE operations SET terminee_le = ?, resultat = 'echec' WHERE id = ?`, time.Now().Unix(), id); err != nil {
		t.Fatal(err)
	}
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, id))
	if a := envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler); len(a) != 2 || a[1].ID != id {
		t.Fatalf("close : operation.annuler %+v", a)
	}
	if l := envois[agentproto.ExecutionLancer](b, 1, agentproto.TExecutionLancer); len(l) != 1 {
		t.Fatalf("%d lancements", len(l))
	}
}

// TestRefusBoitierRetire : un execution.lancer refusé par le boîtier
// (code -3, arrivé après son délai) clôt l'opération en échec et la retire
// du boîtier tout de suite, sans attendre un nouvel appui du client.
func TestRefusBoitierRetire(t *testing.T) {
	b := nouveauBanc(t)
	id := b.preparer(lea, b.demande())
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, id))
	_, _, _, _, exec, _ := b.colonnes(id)
	fin, _ := agentproto.Nouveau(agentproto.TExecutionFin, agentproto.ExecutionFin{ID: exec, Code: agentproto.CodeLancement,
		DerniereErreur: "aucune opération démarrée sur le boîtier", Fin: time.Now().Unix()})
	b.fa.Recevoir(1, fin)
	if _, terminee, _, _, _, resultat := b.colonnes(id); terminee == 0 || resultat != executions.EtatEchec {
		t.Fatalf("terminee_le %d, resultat %q", terminee, resultat)
	}
	if a := envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler); len(a) != 1 || a[0].ID != id {
		t.Fatalf("operation.annuler %+v", a)
	}

	// Une fin ordinaire, réussie ou en échec, ne retire rien.
	for _, code := range []int{0, 3} {
		x := b.preparer(lea, b.demande())
		b.demarrer(1, fmt.Sprintf(`{"id":%d}`, x))
		_, _, _, _, exec, _ := b.colonnes(x)
		fin, _ := agentproto.Nouveau(agentproto.TExecutionFin, agentproto.ExecutionFin{ID: exec, Code: code, Fin: time.Now().Unix()})
		b.fa.Recevoir(1, fin)
		if _, terminee, _, _, _, _ := b.colonnes(x); terminee == 0 {
			t.Fatalf("code %d : non close", code)
		}
	}
	if a := envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler); len(a) != 1 {
		t.Fatalf("operation.annuler après une fin ordinaire : %+v", a)
	}
}

// TestAnnulee : annuler retire l'opération du boîtier, arrête le service
// du fichier, et l'opération ne se lance plus. Seuls l'admin et le
// technicien du site annulent ; une opération lancée ne s'annule pas.
func TestAnnulee(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	id := b.preparer(lea, b.demande())
	if err := operations.Annuler(ctx, b.d, marc, id); !errors.Is(err, operations.ErrIntrouvable) {
		t.Fatalf("annulation par un autre site : %v", err)
	}
	if err := operations.Annuler(ctx, b.d, lea, id); err != nil {
		t.Fatal(err)
	}
	if a := envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler); len(a) != 1 || a[0].ID != id {
		t.Fatalf("operation.annuler %+v", a)
	}
	_, _, annulee, _, _, _ := b.colonnes(id)
	var transfertAnnule int64
	b.d.DB.QueryRow(`SELECT IFNULL(t.annule_le, 0) FROM transferts t JOIN operations o ON o.transfert_id = t.id WHERE o.id = ?`, id).Scan(&transfertAnnule)
	if annulee == 0 || transfertAnnule == 0 {
		t.Fatalf("annulee_le %d, transfert annulé %d", annulee, transfertAnnule)
	}
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, id))
	if l := envois[agentproto.ExecutionLancer](b, 1, agentproto.TExecutionLancer); len(l) != 0 {
		t.Fatalf("opération annulée lancée : %+v", l)
	}
	if _, err := operations.Lancer(ctx, b.d, 1, id); !errors.Is(err, operations.ErrAnnulee) {
		t.Fatalf("lancement : %v", err)
	}

	lancee := b.preparer(lea, b.demande())
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, lancee))
	if err := operations.Annuler(ctx, b.d, lea, lancee); !errors.Is(err, operations.ErrDejaLancee) {
		t.Fatalf("annulation d'une opération lancée : %v", err)
	}
}

// TestEvenements : la fin de l'exécution liée clôt l'opération
// (terminee_le, resultat) et publie operation.terminee ou
// operation.echec ; la durée de l'exécution est couverte par jusqua.
func TestEvenements(t *testing.T) {
	b := nouveauBanc(t)
	ok := b.preparer(lea, b.demande())
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, ok))
	_, _, _, jusqua, exec, _ := b.colonnes(ok)
	if jusqua < time.Now().Add(7*24*time.Hour-time.Minute).Unix() {
		t.Fatalf("jusqua raccourci : %d", jusqua)
	}
	fin, _ := agentproto.Nouveau(agentproto.TExecutionFin, agentproto.ExecutionFin{ID: exec, Code: 0, Fin: time.Now().Unix()})
	b.fa.Recevoir(1, fin)
	_, terminee, _, _, _, resultat := b.colonnes(ok)
	if terminee == 0 || resultat != executions.EtatOK {
		t.Fatalf("terminee_le %d, resultat %q", terminee, resultat)
	}
	e, vu := b.attendre(evenements.OperationTerminee)
	if !vu || e.Detail["operation"] != fmt.Sprint(ok) || e.Detail["execution"] != exec || e.BoitierID == nil || *e.BoitierID != 1 {
		t.Fatalf("operation.terminee %+v (%v)", e, vu)
	}

	ko := b.preparer(lea, b.demande())
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, ko))
	_, _, _, _, exec, _ = b.colonnes(ko)
	fin, _ = agentproto.Nouveau(agentproto.TExecutionFin, agentproto.ExecutionFin{ID: exec, Code: 3, DerniereErreur: "MD5 différent", Fin: time.Now().Unix()})
	b.fa.Recevoir(1, fin)
	_, terminee, _, _, _, resultat = b.colonnes(ko)
	if terminee == 0 || resultat != executions.EtatEchec {
		t.Fatalf("terminee_le %d, resultat %q", terminee, resultat)
	}
	e, vu = b.attendre(evenements.OperationEchec)
	if !vu || e.Detail["operation"] != fmt.Sprint(ko) || e.Detail["erreur"] != "MD5 différent" {
		t.Fatalf("operation.echec %+v (%v)", e, vu)
	}
}

// TestRenvoiConnexion : préparée boîtier hors ligne, l'opération part à
// sa connexion ; une opération annulée y est retirée à nouveau.
func TestRenvoiConnexion(t *testing.T) {
	b := nouveauBanc(t)
	b.fa.Deconnecter(1)
	id := b.preparer(lea, b.demande())
	var envoyee int64
	b.d.DB.QueryRow(`SELECT IFNULL(envoyee_le, 0) FROM operations WHERE id = ?`, id).Scan(&envoyee)
	if envoyee != 0 {
		t.Fatal("marquée envoyée hors ligne")
	}
	annulee := b.preparer(lea, b.demande())
	if err := operations.Annuler(context.Background(), b.d, lea, annulee); err != nil {
		t.Fatal(err)
	}
	b.fa.Connecter(1)
	ops := envois[agentproto.Operation](b, 1, agentproto.TOperation)
	if len(ops) != 1 || ops[0].ID != id {
		t.Fatalf("operations envoyées %+v", ops)
	}
	if a := envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler); len(a) != 1 || a[0].ID != annulee {
		t.Fatalf("operation.annuler %+v", a)
	}
	b.d.DB.QueryRow(`SELECT IFNULL(envoyee_le, 0) FROM operations WHERE id = ?`, id).Scan(&envoyee)
	if envoyee == 0 {
		t.Fatal("envoyee_le non posé à la connexion")
	}
}

func (b *banc) servir(r *http.Request, u *app.Utilisateur) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	b.mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
	return w
}

// posterSession poste par une vraie session de l'utilisateur id, ouverte
// avec le facteur donné : « passkey » vaut élévation, « totp » non.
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

// TestPages : le formulaire propose les fichiers et identifiants du
// boîtier ; l'envoi exige l'élévation ; la liste et la fiche montrent l'opération ;
// l'annulation passe par la fiche.
func TestPages(t *testing.T) {
	b := nouveauBanc(t)
	w := b.servir(httptest.NewRequest("GET", "/operations/new?device=1&connection=console:console1", nil), lea)
	corps := w.Body.String()
	if w.Code != 200 || !strings.Contains(corps, "152-7.E11.bin") || strings.Contains(corps, "152-7.E12.bin") || strings.Contains(corps, "Diagnostic") ||
		!strings.Contains(corps, "admin-switchs") {
		t.Fatalf("formulaire %d : %s", w.Code, corps)
	}
	if w := b.servir(httptest.NewRequest("GET", "/operations/new?device=1", nil), marc); w.Code != 404 {
		t.Fatalf("formulaire d'un autre site : %d", w.Code)
	}

	v := url.Values{"device": {"1"}, "connection": {"console:console1"}, "script": {fmt.Sprint(scriptMaj)},
		"file": {fmt.Sprint(imageE11)}, "credential": {fmt.Sprint(b.acces)}, "days": {"3"}}
	if w := b.posterSession("/operations", v, 1, "totp"); w.Code == http.StatusSeeOther {
		t.Fatal("préparée sans élévation")
	}
	w = b.posterSession("/operations", v, 1, "passkey")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/operations/") {
		t.Fatalf("préparation %d : %s", w.Code, w.Body.String())
	}
	lien := w.Header().Get("Location")
	w = b.servir(httptest.NewRequest("GET", lien, nil), lea)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "sw-accueil") || !strings.Contains(w.Body.String(), "152-7.E11.bin") ||
		strings.Contains(w.Body.String(), "/equipment/") {
		t.Fatalf("fiche %d : %s", w.Code, w.Body.String())
	}
	if w := b.servir(httptest.NewRequest("GET", lien, nil), marc); w.Code != 404 {
		t.Fatalf("fiche vue d'un autre site : %d", w.Code)
	}
	w = b.servir(httptest.NewRequest("GET", "/operations", nil), lea)
	if w.Code != 200 || !strings.Contains(w.Body.String(), lien) {
		t.Fatalf("liste %d : %s", w.Code, w.Body.String())
	}
	if w := b.servir(httptest.NewRequest("GET", "/operations", nil), marc); strings.Contains(w.Body.String(), lien) {
		t.Fatal("opération listée pour un autre site")
	}
	r := httptest.NewRequest("POST", lien+"/cancel", nil)
	if w := b.servir(r, lea); w.Code != http.StatusSeeOther {
		t.Fatalf("annulation %d : %s", w.Code, w.Body.String())
	}
	if a := envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler); len(a) != 1 {
		t.Fatalf("operation.annuler %+v", a)
	}
}

// TestIdentifiantArchive : une opération en attente qui vise un
// identifiant archivé (global laissé par la migration 730, faute de site)
// n'échoue pas au lancement sans explication : le suivi la clôt « à
// revoir » et la retire du boîtier ; un appui « Démarrer » arrivé avant
// fait de même ; la fiche le dit dans la langue de l'utilisateur ; la
// préparation refuse l'identifiant avec ce même message ; l'identifiant
// reste archivé.
func TestIdentifiantArchive(t *testing.T) {
	b := nouveauBanc(t)
	global := b.identifiant("ancien-global", "global", nil, "admin", "ancien")
	if _, err := b.d.DB.Exec(`UPDATE identifiants SET archive_le = 1 WHERE id = ?`, global); err != nil {
		t.Fatal(err)
	}
	jusqua := time.Now().Add(48 * time.Hour).Unix()
	inserer := func() int64 {
		res, err := b.d.DB.Exec(`INSERT INTO operations (boitier_id, site_id, connexion, script_id, params, identifiant_id, titre, preparee_par,
			preparee_le, jusqua) VALUES (1, NULL, 'console:console1', ?, '{}', ?, 'Mise à jour 0.6.1', 3, 1, ?)`, scriptMaj, global, jusqua)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	ctx := context.Background()

	// Appui « Démarrer » : refus lisible, rien ne part, opération à revoir.
	appui := inserer()
	if _, err := operations.Lancer(ctx, b.d, 1, appui); !errors.Is(err, operations.ErrIdentifiantArchive) {
		t.Fatalf("lancement : %v", err)
	}
	if l := envois[agentproto.ExecutionLancer](b, 1, agentproto.TExecutionLancer); len(l) != 0 {
		t.Fatalf("execution.lancer envoyé : %+v", l)
	}
	if _, terminee, _, _, _, resultat := b.colonnes(appui); terminee == 0 || resultat != operations.ResultatARevoir {
		t.Fatalf("après l'appui : terminee_le %d, resultat %q", terminee, resultat)
	}
	if _, vu := b.attendre(evenements.OperationEchec); !vu {
		t.Error("operation.echec absent")
	}

	// Le suivi clôt celles qui attendent encore et les retire du boîtier.
	attente := inserer()
	if err := operations.Suivre(ctx, b.d, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, terminee, _, _, _, resultat := b.colonnes(attente); terminee == 0 || resultat != operations.ResultatARevoir {
		t.Fatalf("après le suivi : terminee_le %d, resultat %q", terminee, resultat)
	}
	retirees := map[int64]bool{}
	for _, a := range envois[agentproto.OperationAnnuler](b, 1, agentproto.TOperationAnnuler) {
		retirees[a.ID] = true
	}
	if !retirees[appui] || !retirees[attente] {
		t.Errorf("retraits du boîtier : %v", retirees)
	}

	// La fiche le dit, traduit.
	for langue, attendu := range map[string]string{"fr": "À revoir", "en": "Needs review", "es": "A revisar"} {
		r := apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", fmt.Sprintf("/operations/%d", attente), nil), bruno), langue)
		w := httptest.NewRecorder()
		b.mux.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), attendu) || !strings.Contains(w.Body.String(), html.EscapeString(i18n.T(langue, "operations.error.credential_archived"))) {
			t.Errorf("fiche (%s) %d : %s", langue, w.Code, w.Body.String())
		}
	}

	// La préparation refuse l'identifiant archivé, avec le même message.
	dem := b.demande()
	dem.IdentifiantID = global
	if _, err := operations.Preparer(ctx, b.d, bruno, dem); !errors.Is(err, operations.ErrIdentifiantArchive) {
		t.Errorf("préparation : %v", err)
	}
	var archive sql.NullInt64
	b.d.DB.QueryRow(`SELECT archive_le FROM identifiants WHERE id = ?`, global).Scan(&archive)
	if !archive.Valid {
		t.Error("identifiant réactivé")
	}
}

// TestSuiviReprendLaFin : une exécution close sans execution.fin (hub
// arrêté, délai dépassé) clôt l'opération au suivi suivant, une seule
// fois.
func TestSuiviReprendLaFin(t *testing.T) {
	b := nouveauBanc(t)
	id := b.preparer(lea, b.demande())
	b.demarrer(1, fmt.Sprintf(`{"id":%d}`, id))
	_, _, _, _, exec, _ := b.colonnes(id)
	if _, err := b.d.DB.Exec(`UPDATE executions SET etat = ?, fin = ? WHERE id = ?`, executions.EtatInterrompue, time.Now().Unix(), exec); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := operations.Suivre(context.Background(), b.d, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	_, terminee, _, _, _, resultat := b.colonnes(id)
	if terminee == 0 || resultat != executions.EtatInterrompue {
		t.Fatalf("terminee_le %d, resultat %q", terminee, resultat)
	}
	if _, vu := b.attendre(evenements.OperationEchec); !vu {
		t.Fatal("operation.echec absent")
	}
	if _, vu := b.attendre(evenements.OperationEchec); vu {
		t.Fatal("operation.echec publié deux fois")
	}
}

// TestOperation061EnAttente : une opération préparée en 0.6.1, en
// attente, qui visait un équipement (equipement_id) par une adresse SSH
// déclarée au site, garde sa connexion après les migrations, s'affiche
// sans l'inventaire et se lance pareil, vers la même connexion.
func TestOperation061EnAttente(t *testing.T) {
	chemin, dossier := storetest.Charger(t)
	db, err := store.Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	fa := apptest.NouveauxFauxAgents()
	d := &app.Deps{DB: db, Cles: storetest.Cle(t), Agents: fa, Evenements: evenements.NouveauBus(),
		Cfg: app.Config{Donnees: dossier, TailleMaxEnvoi: 1 << 30}}
	if _, err := db.Exec(`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
		VALUES ('script', 2, '0123456789abcdef', 'c', 'c2lnbmF0dXJl', 0, 1, '` + strings.Repeat("c", 64) + `', 100)`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	executions.Register(mux, d)
	operations.Register(mux, d)
	fa.Connecter(2)

	admin := &app.Utilisateur{ID: 1, Nom: "Admin", Role: "admin", TousSites: true}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", "/operations/1", nil), admin), "fr"))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "ssh:198.51.100.21") {
		t.Fatalf("fiche %d : %s", w.Code, w.Body.String())
	}
	if _, err := operations.Lancer(context.Background(), d, 2, 1); err != nil {
		t.Fatalf("lancement : %v", err)
	}
	var l []agentproto.ExecutionLancer
	for _, e := range fa.Envois() {
		if e.BoitierID == 2 && e.Message.Type == agentproto.TExecutionLancer {
			var x agentproto.ExecutionLancer
			if err := e.Message.Lire(&x); err != nil {
				t.Fatal(err)
			}
			l = append(l, x)
		}
	}
	if len(l) != 1 || l[0].Connexion != "ssh:198.51.100.21" || l[0].Script.Slug != "ios-upgrade" {
		t.Fatalf("lancements %+v", l)
	}
	var equipement int64
	if err := db.QueryRow(`SELECT equipement_id FROM operations WHERE id = 1`).Scan(&equipement); err != nil || equipement != 3 {
		t.Fatalf("equipement_id %d (%v) : la ligne d'origine doit rester", equipement, err)
	}
}

// TestOperationsOngletScripts : la liste des opérations est l'onglet
// Opérations de la section Scripts ; puces d'état et filtre par boîtier.
func TestOperationsOngletScripts(t *testing.T) {
	b := nouveauBanc(t)
	id := b.preparer(lea, b.demande())
	b.preparer(bruno, b.demande())
	if err := operations.Annuler(context.Background(), b.d, bruno, id); err != nil {
		t.Fatal(err)
	}
	corps := b.servir(apptest.EnLangue(httptest.NewRequest("GET", "/operations", nil), "fr"), lea).Body.String()
	for _, attendu := range []string{`href="/scripts"`, `href="/operations" aria-current="page"`, `href="/executions"`, `class="chip"`,
		`name="device"`, "Mise à jour IOS", "sw-accueil"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("liste sans %q", attendu)
		}
	}
	corps = b.servir(httptest.NewRequest("GET", "/operations?state=cancelled", nil), lea).Body.String()
	if strings.Count(corps, `<a class="rl" href="/operations/`) != 1 || !strings.Contains(corps, fmt.Sprintf(`href="/operations/%d"`, id)) {
		t.Errorf("filtre annulée :\n%s", corps)
	}
	if strings.Contains(b.servir(httptest.NewRequest("GET", "/operations?device=2", nil), lea).Body.String(), `href="/operations/`+fmt.Sprint(id)) {
		t.Error("filtre boîtier ignoré")
	}
	corps = b.servir(apptest.EnLangue(httptest.NewRequest("GET", fmt.Sprintf("/operations/%d", id), nil), "fr"), lea).Body.String()
	if !strings.Contains(corps, `href="/operations"`) || !strings.Contains(corps, `href="/devices/1/terminal?c=console1"`) {
		t.Errorf("fiche :\n%s", corps)
	}
}

// TestPreparerConnexion : la préparation choisit boîtier et connexion par
// des listes (envoi au changement), puis le reste dans un seul formulaire.
func TestPreparerConnexion(t *testing.T) {
	b := nouveauBanc(t)
	corps := b.servir(httptest.NewRequest("GET", "/operations/new?boitier=1&connexion=console:console1", nil), lea).Body.String()
	for _, attendu := range []string{`<select class="sel" name="device"`, `value="1" selected`, `<select class="sel" name="connection"`,
		`value="console:console1" selected`, `data-soumettre`, `name="script"`, `name="file"`, `name="credential"`, `name="days"`, `name="title"`,
		`<input type="hidden" name="device" value="1">`, `<input type="hidden" name="connection" value="console:console1">`} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("formulaire sans %q", attendu)
		}
	}
	corps = b.servir(httptest.NewRequest("GET", "/operations/new", nil), lea).Body.String()
	if !strings.Contains(corps, `name="device"`) || strings.Contains(corps, `name="script"`) {
		t.Errorf("sans boîtier :\n%s", corps)
	}
}
