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

// TestIsolementReseauSignale (red team J5) : un boîtier dont le noyau ne
// ferme pas le tunnel aux scripts l'annonce (erreur scripts.reseau) ; le
// hub le garde pour la fiche tant que le boîtier est en ligne, le
// journalise et publie scripts.isolement_reseau, une fois par raison.
func TestIsolementReseauSignale(t *testing.T) {
	b := nouveauBanc(t)
	recus := make(chan evenements.Evenement, 8)
	b.d.Evenements.Abonner(func(e evenements.Evenement) {
		if e.Type == evenements.IsolementReseau {
			recus <- e
		}
	})
	b.agents.Connecter(4)
	if r := IsolementReseau(b.d, 4); r != "" {
		t.Fatalf("isolement non garanti avant tout signalement : %q", r)
	}
	b.recevoir(4, agentproto.TErreur, agentproto.Erreur{Ref: "autre", Message: "sans rapport"})
	err := agentproto.Erreur{Ref: agentproto.RefScriptsReseau, Message: "noyau 5.4 : RestrictNetworkInterfaces sans effet"}
	b.recevoir(4, agentproto.TErreur, err)
	select {
	case e := <-recus:
		if e.BoitierID == nil || *e.BoitierID != 4 || e.Detail["raison"] != err.Message || e.Detail["nom"] != "Relais-04" {
			t.Errorf("événement %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("scripts.isolement_reseau non publié")
	}
	if r := IsolementReseau(b.d, 4); r != err.Message {
		t.Errorf("IsolementReseau = %q", r)
	}
	if IsolementReseau(b.d, 5) != "" {
		t.Error("boîtier 5 signalé")
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.network_isolation' AND boitier_id = 4`) != 1 {
		t.Error("signalement non journalisé")
	}
	// Hors ligne : plus rien à montrer ; à la reconnexion, le même
	// signalement ne republie rien.
	b.agents.Deconnecter(4)
	quatre := int64(4)
	b.d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierHorsLigne, BoitierID: &quatre})
	for fin := time.Now().Add(2 * time.Second); IsolementReseau(b.d, 4) != ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(fin) {
			t.Fatal("isolement encore signalé hors ligne")
		}
	}
	b.agents.Connecter(4)
	b.recevoir(4, agentproto.TErreur, err)
	if IsolementReseau(b.d, 4) != err.Message {
		t.Error("signalement après reconnexion non gardé")
	}
	select {
	case e := <-recus:
		t.Errorf("événement répété : %+v", e)
	case <-time.After(200 * time.Millisecond):
	}
}
