package executions

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/formulaire"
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

// sourceBanc est la source d'equipements vue par le banc : sw-coeur
// (équipement 7) en console1 et à 192.0.2.2, lu à lu ; relectures notées.
type sourceBanc struct {
	mu      sync.Mutex
	lu      time.Time
	filtres []string
	relues  []string // « utilisateur équipement »
}

func (s *sourceBanc) poser(b *banc) {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (?, 'poe', 'PoE', '1.0.0', 'technicien', '', ?, 'brouillon')`,
		scriptPoE, manifestePoE); err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.d.DB.Exec(`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
		VALUES ('script', ?, '0123456789abcdef', 'c', 'c2lnbmF0dXJl', 0, 1, ?, 100)`, scriptPoE, strings.Repeat("a", 64)); err != nil {
		b.t.Fatal(err)
	}
	DefinirSource(b.d, SourceEquipements{
		Connexions: func(context.Context, *app.Deps, *app.Utilisateur, int64) ([]formulaire.Option, error) {
			return []formulaire.Option{{Valeur: "console:console1", Libelle: "console1 · sw-coeur", Groupe: "Ports"},
				{Valeur: "ssh:192.0.2.2", Libelle: "192.0.2.2 · sw-coeur", Groupe: "Équipements"},
				{Valeur: "ssh:192.0.2.77", Libelle: "192.0.2.77 · à identifier", Groupe: "À identifier"}}, nil
		},
		Equipement: func(_ context.Context, _ *app.Deps, _ *app.Utilisateur, boitierID int64, connexion string) (int64, error) {
			if boitierID == 1 && (connexion == "console:console1" || connexion == "ssh:192.0.2.2") {
				return 7, nil
			}
			return 0, nil
		},
		Interfaces: func(_ context.Context, _ *app.Deps, equipementID int64, filtre string) ([]formulaire.Option, time.Time, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.filtres = append(s.filtres, filtre)
			if equipementID != 7 {
				return nil, time.Time{}, nil
			}
			return formulaire.OptionsInterfaces([]formulaire.Interface{{Nom: "Gi1/0/1", Etat: "connected", PoE: "on", Description: "Caméra hall"}}, filtre), s.lu, nil
		},
		VLANs: func(_ context.Context, _ *app.Deps, equipementID int64) ([]formulaire.Option, time.Time, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if equipementID != 7 {
				return nil, time.Time{}, nil
			}
			return formulaire.OptionsVLANs([]formulaire.VLAN{{ID: 30, Nom: "Caméras"}}), s.lu, nil
		},
		Relire: func(_ context.Context, _ *app.Deps, u *app.Utilisateur, equipementID int64) (string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.relues = append(s.relues, fmt.Sprintf("%s %d", u.Nom, equipementID))
			return "rel-" + itoa(equipementID), nil
		},
	})
}

// TestListesEquipement : un champ source interfaces ou vlans propose ce
// qui a été lu sur l'équipement de la connexion choisie (filtre du
// manifeste) ; la connexion vient d'equipements, sans doublon de port ;
// une lecture récente ne propose pas « Relire ».
func TestListesEquipement(t *testing.T) {
	b := nouveauBanc(t)
	s := &sourceBanc{lu: time.Now().Add(-2 * time.Minute)}
	s.poser(b)
	corps := obtenir(b.hub(lea), "/devices/1/scripts/14?connexion=console:console1").Body.String()
	for _, attendu := range []string{`<option value="Gi1/0/1">Gi1/0/1 · Caméra hall · connected</option>`, `<option value="30">30 · Caméras</option>`,
		`<option value="console:console1" selected>`, `value="ssh:192.0.2.77"`, `name="ports__libre"`, `data-lecture`} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("formulaire sans %q", attendu)
		}
	}
	if n := strings.Count(corps, `value="console:console1"`); n != 1 {
		t.Errorf("console1 proposée %d fois", n)
	}
	if strings.Contains(corps, "/devices/1/scripts/14/reread") {
		t.Error("« Relire » pour une lecture de 2 min")
	}
	if len(s.filtres) == 0 || s.filtres[0] != "poe" {
		t.Errorf("filtres %v", s.filtres)
	}
	// Lancement avec un port et un VLAN lus.
	id := b.lancer(lea, 1, scriptPoE, url.Values{"_connexion": {"console:console1"}, "ports": {"Gi1/0/1"}, "vlan": {"30"}})
	x := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(x) != 1 || x[0].ID != id || x[0].Params["ports"] != "Gi1/0/1" || x[0].Params["vlan"] != "30" {
		t.Fatalf("lancement %+v", x)
	}
	// Plusieurs connexions, aucune choisie : rien n'est lu.
	corps = obtenir(b.hub(lea), "/devices/1/scripts/14").Body.String()
	if strings.Contains(corps, "Caméra hall") {
		t.Error("liste lue sans connexion choisie")
	}
}

// TestLectureAncienneRelire : une lecture de plus de 15 min, ou aucune,
// propose « Relire » ; Relire lance l'inventaire au nom de l'utilisateur
// (admin ou technicien du site) et revient au formulaire.
func TestLectureAncienneRelire(t *testing.T) {
	b := nouveauBanc(t)
	s := &sourceBanc{lu: time.Now().Add(-20 * time.Minute)}
	s.poser(b)
	corps := obtenir(b.hub(lea), "/devices/1/scripts/14?connexion=console:console1").Body.String()
	for _, attendu := range []string{`action="/devices/1/scripts/14/reread"`, `name="connexion" value="console:console1"`} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("formulaire sans %q", attendu)
		}
	}
	w := poster(b.hub(lea), "/devices/1/scripts/14/reread", url.Values{"connexion": {"console:console1"}})
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/devices/1/scripts/14?") {
		t.Fatalf("relire : %d %q", w.Code, loc)
	}
	if !strings.Contains(loc, "connexion=console%3Aconsole1") || !strings.Contains(loc, "relecture=rel-7") {
		t.Errorf("retour %q", loc)
	}
	if !strings.Contains(obtenir(b.hub(lea), loc).Body.String(), `href="/executions/rel-7"`) {
		t.Error("formulaire sans lien vers la relecture")
	}
	if len(s.relues) != 1 || s.relues[0] != "Léa 7" {
		t.Fatalf("relectures %v", s.relues)
	}
	// Connexion sans équipement connu : rien à relire.
	if w := poster(b.hub(lea), "/devices/1/scripts/14/reread", url.Values{"connexion": {"ssh:192.0.2.77"}}); w.Code != http.StatusConflict {
		t.Errorf("sans équipement : %d", w.Code)
	}
	// Jamais lue : « Relire » aussi.
	s.mu.Lock()
	s.lu = time.Time{}
	s.mu.Unlock()
	if corps := obtenir(b.hub(lea), "/devices/1/scripts/14?connexion=console:console1").Body.String(); !strings.Contains(corps, `action="/devices/1/scripts/14/reread"`) {
		t.Error("pas de « Relire » sans lecture")
	}
	// Autre site : introuvable.
	if w := poster(b.hub(marc), "/devices/1/scripts/14/reread", url.Values{"connexion": {"console:console1"}}); w.Code != http.StatusNotFound {
		t.Errorf("autre site : %d", w.Code)
	}
	if len(s.relues) != 1 {
		t.Fatalf("relectures %v", s.relues)
	}
}

// TestRelireReserve : un compte qui voit le boîtier sans être admin ni
// technicien du site (client, lecture seule) n'a ni bouton « Relire » ni
// relecture.
func TestRelireReserve(t *testing.T) {
	b := nouveauBanc(t)
	s := &sourceBanc{lu: time.Now().Add(-20 * time.Minute)}
	s.poser(b)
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
			t.Errorf("bouton « Relire » pour %s", u.Nom)
		}
	}
	if len(s.relues) != 0 {
		t.Fatalf("relectures %v", s.relues)
	}
}
