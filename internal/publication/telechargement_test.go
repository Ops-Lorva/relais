package publication

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

func (b *banc) telecharger(jeton, chemin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", chemin, nil)
	if jeton != "" {
		r.Header.Set("Authorization", "Bearer "+jeton)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /agent/v1/scripts/{slug}/{version}", HandlerTelechargement(b.d))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

// TestTelechargementNonSigne : 404 pour un script non signé ou inconnu,
// 401 sans jeton ; un script signé publié vers le boîtier se télécharge,
// pas un script publié vers un autre.
func TestTelechargementNonSigne(t *testing.T) {
	b := nouveauBanc(t)
	chemin := "/agent/v1/scripts/diagnostic/1.2.0"
	if w := b.telecharger("", chemin); w.Code != http.StatusUnauthorized {
		t.Errorf("sans jeton : %d", w.Code)
	}
	if w := b.telecharger("jeton-04", chemin); w.Code != http.StatusNotFound {
		t.Errorf("non signé : %d", w.Code)
	}
	if w := b.telecharger("jeton-04", "/agent/v1/scripts/inconnu/1.0.0"); w.Code != http.StatusNotFound {
		t.Errorf("inconnu : %d", w.Code)
	}
	b.creerCleHub()
	b.publier(url.Values{"phrase": {phraseEssai}, "cible": {"selection"}, "site": {"1"}})
	w := b.telecharger("jeton-04", chemin)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), b.zip) || w.Header().Get("Content-Type") != "application/zip" {
		t.Errorf("publié : %d, %d octets", w.Code, w.Body.Len())
	}
	if w := b.telecharger("jeton-05", chemin); w.Code != http.StatusNotFound {
		t.Errorf("publié vers un autre site : %d", w.Code)
	}
	// Script retiré du catalogue : plus servi.
	b.d.DB.Exec(`UPDATE scripts SET retire_le = 1 WHERE id = 10`)
	if w := b.telecharger("jeton-04", chemin); w.Code != http.StatusNotFound {
		t.Errorf("retiré : %d", w.Code)
	}
}

// TestTelechargementALaDemande (décision 6) : un script signé non publié
// vers le boîtier se télécharge s'il y est lancé depuis le hub.
func TestTelechargementALaDemande(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	b.publier(url.Values{"phrase": {phraseEssai}, "cible": {"selection"}, "boitier": {"4"}})
	b.envoyer(admin, "POST", "/scripts/10/publications/1/withdraw", url.Values{})
	chemin := "/agent/v1/scripts/diagnostic/1.2.0"
	if w := b.telecharger("jeton-05", chemin); w.Code != http.StatusNotFound {
		t.Fatalf("sans exécution : %d", w.Code)
	}
	if _, err := b.d.DB.Exec(`INSERT INTO executions (id, boitier_id, script_id, slug, version, origine, etat, debut)
		VALUES ('x-1', 5, 10, 'diagnostic', '1.2.0', 'hub', 'encours', ?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if w := b.telecharger("jeton-05", chemin); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), b.zip) {
		t.Errorf("lancé depuis le hub : %d", w.Code)
	}
	// Une exécution locale (script déposé sur le boîtier) n'ouvre rien.
	b.d.DB.Exec(`INSERT INTO executions (id, boitier_id, script_id, slug, version, local, origine, etat) VALUES ('l-1', 4, NULL, 'diagnostic', '1.2.0', 1, 'web', 'ok')`)
	if w := b.telecharger("jeton-04", chemin); w.Code != http.StatusNotFound {
		t.Errorf("exécution locale : %d", w.Code)
	}
}

// TestCleNonReconnueSignalee : confiance.etat avec une clé refusée est
// gardé pour la fiche et publie cle.non_reconnue, une fois par refus.
func TestCleNonReconnueSignalee(t *testing.T) {
	b := nouveauBanc(t)
	c := b.creerCleHub()
	recus := make(chan evenements.Evenement, 8)
	b.d.Evenements.Abonner(func(e evenements.Evenement) {
		if e.Type == evenements.CleNonReconnue {
			recus <- e
		}
	})
	b.agents.Connecter(4)
	etat := agentproto.ConfianceEtat{Cles: []string{"0123456789abcdef"}, Refusee: c.ID}
	b.recevoir(4, agentproto.TConfianceEtat, etat)
	b.recevoir(4, agentproto.TConfianceEtat, etat) // répété à la connexion suivante
	select {
	case e := <-recus:
		if e.BoitierID == nil || *e.BoitierID != 4 || e.Detail["cle"] != c.ID {
			t.Errorf("événement %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cle.non_reconnue non publié")
	}
	select {
	case e := <-recus:
		t.Errorf("événement répété : %+v", e)
	case <-time.After(200 * time.Millisecond):
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.key_refused' AND boitier_id = 4`) != 1 {
		t.Error("refus non journalisé")
	}
	ct, err := Confiance(context.Background(), b.d, 4)
	if err != nil || ct.Etat != ConfianceRefusee || ct.Cle != c.ID {
		t.Errorf("Confiance = %+v, %v", ct, err)
	}
	// Acceptée ensuite sur le boîtier.
	b.recevoir(4, agentproto.TConfianceEtat, agentproto.ConfianceEtat{Cles: []string{"0123456789abcdef", c.ID}})
	if ct, _ := Confiance(context.Background(), b.d, 4); ct.Etat != ConfianceReconnue {
		t.Errorf("après acceptation : %+v", ct)
	}
	if ct, _ := Confiance(context.Background(), b.d, 5); ct.Etat != ConfianceInconnue {
		t.Errorf("boîtier sans état : %+v", ct)
	}
}

// TestChaineRenvoyeeApresRefus : un boîtier dont le hub ignorait l'état
// refuse la seule clé active ; s'il connaît une clé de la chaîne, le hub
// lui renvoie la chaîne au lieu de signaler un refus.
func TestChaineRenvoyeeApresRefus(t *testing.T) {
	b := nouveauBanc(t)
	ancienne := b.creerCleHub()
	if w := b.envoyer(admin, "POST", "/settings/signing/rotate", url.Values{"nouvelle": {"hub"},
		"phrase": {phraseEssai2}, "phrase2": {phraseEssai2}, "ancienne_phrase": {phraseEssai}}); w.Code != http.StatusSeeOther {
		t.Fatalf("rotation : %d", w.Code)
	}
	nouvelle, _ := CleActive(context.Background(), b.d)
	b.agents.Connecter(4)
	if n := len(b.messages(4, agentproto.TClePublication)); n != 1 {
		t.Fatalf("%d clé(s) envoyée(s)", n)
	}
	b.recevoir(4, agentproto.TConfianceEtat, agentproto.ConfianceEtat{Cles: []string{ancienne.ID}, Refusee: nouvelle.ID})
	ms := b.messages(4, agentproto.TClePublication)
	var cp agentproto.ClePublication
	if len(ms) != 2 || ms[1].Lire(&cp) != nil || cp.ID != nouvelle.ID || cp.SigneePar != ancienne.ID {
		t.Errorf("chaîne non renvoyée : %d message(s), %+v", len(ms), cp)
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.key_refused'`) != 0 {
		t.Error("refus signalé alors que la chaîne le corrige")
	}
	// Refusée encore : signalée cette fois, sans boucle.
	b.recevoir(4, agentproto.TConfianceEtat, agentproto.ConfianceEtat{Cles: []string{ancienne.ID}, Refusee: nouvelle.ID})
	if len(b.messages(4, agentproto.TClePublication)) != 2 || b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.key_refused'`) != 1 {
		t.Error("second refus : boucle ou refus non signalé")
	}
}
