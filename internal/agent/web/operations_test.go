package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// moteurOperation finit toute exécution suivie : première étape ok, fin 0.
type moteurOperation struct{ scripts.Indisponible }

func (moteurOperation) Suivre(id string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error) {
	etapes, lignes := make(chan agentproto.ExecutionEtat, 1), make(chan string)
	etapes <- agentproto.ExecutionEtat{ID: id, Etape: 1, Statut: agentproto.StatutOK}
	close(etapes)
	close(lignes)
	return etapes, lignes, func() agentproto.ExecutionFin { return agentproto.ExecutionFin{ID: id} }, nil
}

// hubOperations note ce que le boîtier envoie ; horsLigne : ErrHorsLigne.
type hubOperations struct {
	mu        sync.Mutex
	horsLigne bool
	recus     []agentproto.Message
}

func (h *hubOperations) envoyer(m agentproto.Message) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.horsLigne {
		return agentclient.ErrHorsLigne
	}
	h.recus = append(h.recus, m)
	return nil
}

func (h *hubOperations) demarrages() []agentproto.OperationDemarrer {
	h.mu.Lock()
	defer h.mu.Unlock()
	var l []agentproto.OperationDemarrer
	for _, m := range h.recus {
		var d agentproto.OperationDemarrer
		if m.Type == agentproto.TOperationDemarrer && m.Lire(&d) == nil {
			l = append(l, d)
		}
	}
	return l
}

func operationWeb() agentproto.Operation {
	return agentproto.Operation{
		ID: 42, Titre: "Mise à jour de sw-accueil",
		Script:    agentproto.ScriptPublie{Slug: "mise-a-jour-ios", Version: "1.0.0", Public: "client"},
		Params:    map[string]string{"image": "c2960x-universalk9-mz.152-7.E9.bin", "liberer_flash": "true"},
		Connexion: "console:console1",
		Jusqua:    time.Now().Add(72 * time.Hour).Unix(),
		Etapes:    []string{"Équipement détecté", "Image vérifiée"},
	}
}

// avecOperations rend un faux service relié à des opérations, et le hub.
func avecOperations(t *testing.T) (*local.Faux, *operations.Service, *hubOperations) {
	t.Helper()
	f := fauxTest()
	h := &hubOperations{}
	ops := operations.Nouveau(operations.Composants{Dossier: t.TempDir(), Moteur: moteurOperation{}})
	ops.Relier(context.Background(), h.envoyer, nil)
	f.LesOperations = ops
	return f, ops, h
}

func recevoirOperation(t *testing.T, ops *operations.Service, o agentproto.Operation) {
	t.Helper()
	m, err := agentproto.Nouveau(agentproto.TOperation, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := ops.Gerer(m); err != nil {
		t.Fatal(err)
	}
}

func TestBoutonSansOperation(t *testing.T) {
	for _, avec := range []bool{false, true} {
		f := fauxTest()
		if avec {
			f, _, _ = avecOperations(t)
		}
		c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
		c.langue = "fr"
		corps := c.get("/").Body.String()
		absent(t, corps, `action="/operation/demarrer"`, "Démarrer")
		if w := c.post("/operation/demarrer", url.Values{"id": {"42"}}); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "erreur") {
			t.Fatalf("démarrer sans opération : %d %q", w.Code, w.Header().Get("Location"))
		}
	}
}

// TestClientNeChoisitPas : un titre, un bouton ; ni paramètre ni fichier
// affiché, et ce que le client ajoute au formulaire n'est pas lu.
func TestClientNeChoisitPas(t *testing.T) {
	f, ops, h := avecOperations(t)
	recevoirOperation(t, ops, operationWeb())
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	c.langue = "fr"
	corps := c.get("/").Body.String()
	contient(t, corps, "Mise à jour prête : appuyez sur Démarrer", "Mise à jour de sw-accueil",
		`action="/operation/demarrer"`, `name="id" value="42"`)
	absent(t, corps, "c2960x", "liberer_flash", "mise-a-jour-ios", "console:console1", "<select", `type="text"`, `type="checkbox"`)
	_, form, _ := strings.Cut(corps, `action="/operation/demarrer"`)
	form, _, _ = strings.Cut(form, "</form>")
	if n := strings.Count(form, "<input"); n != 1 {
		t.Fatalf("%d champs : %s", n, form)
	}

	w := c.post("/operation/demarrer", url.Values{"id": {"42"}, "image": {"autre.bin"}, "liberer_flash": {"false"}, "forcer": {"1"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/operation" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
	if d := h.demarrages(); len(d) != 1 || d[0] != (agentproto.OperationDemarrer{ID: 42}) {
		t.Fatalf("operation.demarrer %+v", d)
	}
	// Démarrée : les étapes, plus de bouton, et rien d'autre pour le
	// client.
	corps = c.get("/operation").Body.String()
	contient(t, corps, "Mise à jour de sw-accueil", "Équipement détecté", "Image vérifiée", `class="dot off"`, `http-equiv="refresh"`)
	absent(t, corps, `action="/operation/demarrer"`, "c2960x")
	absent(t, c.get("/").Body.String(), `action="/operation/demarrer"`)
	if w := c.post("/profil/activer", url.Values{"nom": {"Clinique Nord"}}); !strings.Contains(w.Header().Get("Location"), "erreur") {
		t.Fatalf("profil activé pendant l'opération : %q", w.Header().Get("Location"))
	}
	// Une seconde pression n'envoie rien.
	c.post("/operation/demarrer", url.Values{"id": {"42"}})
	if len(h.demarrages()) != 1 {
		t.Fatal("relancée")
	}

	// Lancée par le hub, suivie jusqu'à la fin : une ligne.
	l := agentproto.ExecutionLancer{ID: "h-0a1b", Script: operationWeb().Script, Params: operationWeb().Params,
		Connexion: "console:console1", Origine: agentproto.OrigineClient}
	if !ops.Accepter(l) {
		t.Fatal("lancement refusé")
	}
	for i := 0; i < 300; i++ {
		if v, _ := ops.Courante(); v.Etat == operations.EtatTerminee {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	corps = c.get("/operation").Body.String()
	contient(t, corps, "Terminé", `class="dot ok"`)
	absent(t, corps, `http-equiv="refresh"`)
}

// TestRefusDuHub : le hub répond au bouton par operation.annuler
// (expirée, annulée, refus définitif) ; le client le lit, sans bouton.
func TestRefusDuHub(t *testing.T) {
	f, ops, _ := avecOperations(t)
	recevoirOperation(t, ops, operationWeb())
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	c.langue = "fr"
	c.post("/operation/demarrer", url.Values{"id": {"42"}})
	m, _ := agentproto.Nouveau(agentproto.TOperationAnnuler, agentproto.OperationAnnuler{ID: 42})
	if err := ops.Gerer(m); err != nil {
		t.Fatal(err)
	}
	corps := c.get("/").Body.String()
	contient(t, corps, "Mise à jour de sw-accueil", "Opération annulée : contactez votre technicien.")
	absent(t, corps, `action="/operation/demarrer"`, `href="/operation"`)
}

// TestSansHubAuLancement : hub injoignable au bouton, un message clair et
// rien ne démarre.
func TestSansHubAuLancement(t *testing.T) {
	f, ops, h := avecOperations(t)
	recevoirOperation(t, ops, operationWeb())
	h.mu.Lock()
	h.horsLigne = true
	h.mu.Unlock()
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	c.langue = "fr"
	w := c.post("/operation/demarrer", url.Values{"id": {"42"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/?erreur=hub" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
	corps := c.get(w.Header().Get("Location")).Body.String()
	contient(t, corps, "Hub injoignable", `action="/operation/demarrer"`)
	if v, _ := ops.Courante(); v.Etat != operations.EtatPrete || len(h.demarrages()) != 0 {
		t.Fatalf("%+v", v)
	}
	// En anglais et en espagnol aussi.
	c.langue = "en"
	contient(t, c.get("/?erreur=hub").Body.String(), "Hub unreachable")
	c.langue = "es"
	contient(t, c.get("/?erreur=hub").Body.String(), "Hub inaccesible")
}
