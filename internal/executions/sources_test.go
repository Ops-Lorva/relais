package executions

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/lignes"
)

// scriptPoE : interfaces PoE et VLAN lus sur l'équipement (§7.1 bis).
const scriptPoE = 14

const manifestePoE = `nom: PoE
version: "1.0.0"
public: technicien
besoin: [equipement]
parametres:
  - id: ports
    type: choix
    source: interfaces
    filtre: poe
    multiple: true
    requis: true
  - id: vlan
    type: vlan
    source: vlans
executable: run.sh
`

// scriptInventaire : script de rôle inventaire publié vers tous les
// boîtiers, lancé par « Lire ».
const scriptInventaire = 15

// poserPoE inscrit le script PoE (listes interfaces et VLAN lues sur la
// connexion) et, si inventaire, le script de rôle inventaire publié.
func poserPoE(b *banc, inventaire bool) {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (?, 'poe', 'PoE', '1.0.0', 'technicien', '', ?, 'brouillon')`,
		scriptPoE, manifestePoE); err != nil {
		b.t.Fatal(err)
	}
	ids := []int64{scriptPoE}
	if inventaire {
		m := "nom: Inventaire\nversion: \"1.0.0\"\npublic: technicien\nbesoin: [equipement]\nexecutable: run.sh\nroles: [inventaire]\nfamilles: [cisco-iosxe]\n"
		if _, err := b.d.DB.Exec(`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (?, 'inventaire', 'Inventaire', '1.0.0', 'technicien', '', ?, 'brouillon')`,
			scriptInventaire, m); err != nil {
			b.t.Fatal(err)
		}
		ids = append(ids, scriptInventaire)
		if _, err := b.d.DB.Exec(`INSERT INTO publications (script_id, cible, publie_le) VALUES (?, 'tous', 1)`, scriptInventaire); err != nil {
			b.t.Fatal(err)
		}
	}
	for _, id := range ids {
		if _, err := b.d.DB.Exec(`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
			VALUES ('script', ?, '0123456789abcdef', 'c', 'c2lnbmF0dXJl', 0, 1, ?, 100)`, id, strings.Repeat("a", 64)); err != nil {
			b.t.Fatal(err)
		}
	}
}

// TestFormulaireSansLectureChampLibre : sans lecture, un champ source
// interfaces ou vlans est une saisie libre, validée (format d'interface,
// VLAN 1–4094) ; les connexions proposées sont celles du boîtier, avec
// leur nom affiché, sans aucun inventaire.
func TestFormulaireSansLectureChampLibre(t *testing.T) {
	b := nouveauBanc(t)
	poserPoE(b, true)
	if _, err := b.d.DB.Exec(`UPDATE ports_console SET nom_lu = 'sw-coeur' WHERE boitier_id = 1 AND port_id = 'console1'`); err != nil {
		t.Fatal(err)
	}
	corps := obtenir(b.hub(lea), "/devices/1/scripts/14?connexion=console:console1").Body.String()
	for _, attendu := range []string{`name="ports__libre"`, `<option value="console:console1" selected>`, "sw-coeur", `value="ssh:192.0.2.2"`,
		`action="/devices/1/scripts/14/reread"`} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("formulaire sans %q", attendu)
		}
	}
	if strings.Contains(corps, "Caméra hall") || strings.Contains(corps, "C9200") {
		t.Error("liste ou inventaire proposé sans lecture")
	}
	// Saisie libre valide : lancée telle quelle.
	id := b.lancer(lea, 1, scriptPoE, url.Values{"_connexion": {"console:console1"}, "ports__libre": {"Gi1/0/7"}, "vlan__libre": {"30"}})
	x := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(x) != 1 || x[0].ID != id || x[0].Params["ports"] != "Gi1/0/7" || x[0].Params["vlan"] != "30" {
		t.Fatalf("lancement %+v", x)
	}
	// Saisie hors format : refusée.
	for _, v := range []url.Values{
		{"_connexion": {"console:console1"}, "ports__libre": {"Gi1/0/7; reload"}},
		{"_connexion": {"console:console1"}, "ports__libre": {"Gi1/0/7"}, "vlan__libre": {"5000"}},
	} {
		if w := poster(b.hub(lea), "/devices/1/scripts/14", v); w.Code == http.StatusSeeOther {
			t.Errorf("saisie %v acceptée", v)
		}
	}
}

// TestFormulaireApresLecture : « Lire » lance le script de rôle
// inventaire sur la connexion, au nom de l'utilisateur ; les @interface et
// @vlan de cette exécution remplissent le formulaire pour cette
// connexion seulement (filtre du manifeste), sans rien écrire en base.
// Sans script d'inventaire publié, pas de bouton et 409.
func TestFormulaireApresLecture(t *testing.T) {
	b := nouveauBanc(t)
	poserPoE(b, true)
	w := poster(b.hub(lea), "/devices/1/scripts/14/reread", url.Values{"connexion": {"console:console1"}})
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/devices/1/scripts/14?") || !strings.Contains(loc, "connexion=console%3Aconsole1") {
		t.Fatalf("lire : %d %q %s", w.Code, loc, w.Body.String())
	}
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 || l[0].Script.Slug != "inventaire" || l[0].Connexion != "console:console1" || l[0].UtilisateurID != lea.ID {
		t.Fatalf("lancement %+v", l)
	}
	if !strings.Contains(loc, "relecture="+l[0].ID) {
		t.Errorf("retour %q", loc)
	}
	avant := b.comptes()
	b.recevoir(1, agentproto.TExecutionDonnees, agentproto.ExecutionDonnees{ID: l[0].ID, Partie: 1, Derniere: true, Lignes: []lignes.Ligne{
		ligne(t, `@interface nom=Gi1/0/1 etat=connected poe=on description="Caméra hall"`),
		ligne(t, `@interface nom=Gi1/0/2 etat=notconnect poe=off`),
		ligne(t, `@vlan id=30 nom=Caméras`),
	}})
	for n, x := range avant {
		if c := b.comptes()[n]; c != x {
			t.Errorf("table %s : %d lignes, %d avant", n, c, x)
		}
	}
	corps := obtenir(b.hub(lea), loc).Body.String()
	for _, attendu := range []string{`<option value="Gi1/0/1">Gi1/0/1 · Caméra hall · connected</option>`, `<option value="30">30 · Caméras</option>`,
		`href="/executions/` + l[0].ID + `"`, `data-lecture`} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("formulaire sans %q", attendu)
		}
	}
	if strings.Contains(corps, `value="Gi1/0/2"`) {
		t.Error("interface hors filtre poe proposée")
	}
	// Une autre connexion n'a rien lu.
	if corps := obtenir(b.hub(lea), "/devices/1/scripts/14?connexion=ssh:192.0.2.2").Body.String(); strings.Contains(corps, "Caméra hall") {
		t.Error("lecture servie pour une autre connexion")
	}
	// Sans script d'inventaire : ni bouton, ni lecture.
	b2 := nouveauBanc(t)
	poserPoE(b2, false)
	if corps := obtenir(b2.hub(lea), "/devices/1/scripts/14?connexion=console:console1").Body.String(); strings.Contains(corps, "/reread") {
		t.Error("« Lire » sans script d'inventaire")
	}
	if w := poster(b2.hub(lea), "/devices/1/scripts/14/reread", url.Values{"connexion": {"console:console1"}}); w.Code != http.StatusConflict {
		t.Errorf("sans script d'inventaire : %d", w.Code)
	}
	// Autre site : introuvable.
	if w := poster(b.hub(marc), "/devices/1/scripts/14/reread", url.Values{"connexion": {"console:console1"}}); w.Code != http.StatusNotFound {
		t.Errorf("autre site : %d", w.Code)
	}
}

// TestRelireReserve : un compte qui voit le boîtier sans être admin ni
// technicien du site (client, lecture seule) n'a ni bouton « Lire » ni
// lecture.
func TestRelireReserve(t *testing.T) {
	b := nouveauBanc(t)
	poserPoE(b, true)
	client := &app.Utilisateur{ID: 9, Nom: "Client", Role: "client", TousSites: true}
	lecteur := &app.Utilisateur{ID: 10, Nom: "Lecteur", Role: "lecture", Sites: []int64{1}}
	for _, u := range []*app.Utilisateur{client, lecteur} {
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b.mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
		})
		if w := poster(h, "/devices/1/scripts/14/reread", url.Values{"connexion": {"console:console1"}}); w.Code != http.StatusForbidden {
			t.Errorf("%s : %d", u.Nom, w.Code)
		}
		if corps := obtenir(h, "/devices/1/scripts/14?connexion=console:console1").Body.String(); strings.Contains(corps, "/reread") {
			t.Errorf("bouton « Lire » pour %s", u.Nom)
		}
	}
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 0 {
		t.Fatalf("lancements %+v", l)
	}
}
