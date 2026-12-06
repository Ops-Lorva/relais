package publication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// TestPublicationSansPhrase : avec la clé du hub, ni la page ni l'envoi
// ne demandent de phrase ; la signature est faite par le hub et vérifiée.
func TestPublicationSansPhrase(t *testing.T) {
	b := nouveauBanc(t)
	c := b.creerCleHub()
	page := b.envoyer(admin, "GET", "/scripts/10/publications/new", nil)
	if page.Code != http.StatusOK || strings.Contains(page.Body.String(), `type="password"`) {
		t.Fatalf("page (%d) :\n%s", page.Code, page.Body)
	}
	b.publier(url.Values{"cible": {"tous"}})
	p, err := ScriptSigne(context.Background(), b.d, 10)
	h := sha256.Sum256(b.zip)
	if err != nil || p.CleID != c.ID || !signature.Verifier(c.Publique, signature.ChargeScript("diagnostic", "1.2.0", h[:]), p.Signature) {
		t.Fatalf("ScriptSigne = %+v, %v", p, err)
	}
	if b.compter(`SELECT COUNT(*) FROM signatures WHERE hors_ligne = 0`) != 1 {
		t.Error("signature du hub non gardée")
	}
}

// TestPublicationExigeElevation : sans élévation récente, rien n'est signé
// ni publié.
func TestPublicationExigeElevation(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	w := envoyerSansElevation(b, "/scripts/10/publications/new", url.Values{"cible": {"tous"}})
	if w.Code != http.StatusForbidden {
		t.Errorf("sans élévation : code %d", w.Code)
	}
	if n := b.compter(`SELECT COUNT(*) FROM signatures`) + b.compter(`SELECT COUNT(*) FROM publications`); n != 0 {
		t.Errorf("%d signature(s) ou publication(s)", n)
	}
}

// TestClePhrase : une clé chiffrée par phrase (avant la clé maîtresse)
// signe encore, par sa phrase ; une phrase fausse ne signe ni ne publie
// rien, et aucun boîtier ne reçoit de liste.
func TestClePhrase(t *testing.T) {
	b := nouveauBanc(t)
	c, _ := b.creerClePhrase()
	b.agents.Connecter(4)
	avant := len(b.messages(4, agentproto.TScripts))
	if page := b.envoyer(admin, "GET", "/scripts/10/publications/new", nil); !strings.Contains(page.Body.String(), `name="phrase"`) {
		t.Errorf("phrase non demandée :\n%s", page.Body)
	}
	w := b.envoyer(admin, "POST", "/scripts/10/publications/new", url.Values{"phrase": {"pas la bonne phrase"}, "cible": {"tous"}})
	if w.Code != http.StatusForbidden {
		t.Errorf("code %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "pas la bonne phrase") {
		t.Error("phrase réaffichée")
	}
	if n := b.compter(`SELECT COUNT(*) FROM signatures`) + b.compter(`SELECT COUNT(*) FROM publications`); n != 0 {
		t.Errorf("%d signature(s) ou publication(s)", n)
	}
	if _, err := ScriptSigne(context.Background(), b.d, 10); !errors.Is(err, ErrNonSigne) {
		t.Errorf("ScriptSigne : %v", err)
	}
	if s, _ := b.liste(4); len(b.messages(4, agentproto.TScripts)) != avant || len(s.Liste) != 0 {
		t.Errorf("liste envoyée : %+v", s)
	}
	b.publier(url.Values{"phrase": {phraseEssai}, "cible": {"tous"}})
	if p, err := ScriptSigne(context.Background(), b.d, 10); err != nil || p.CleID != c.ID {
		t.Errorf("ScriptSigne = %+v, %v", p, err)
	}
}

// TestTechnicienNePublieRien : un technicien ne voit ni les clés ni le
// formulaire, et ne signe, ne publie ni ne retire rien.
func TestTechnicienNePublieRien(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	pub := b.publier(url.Values{"cible": {"tous"}})
	for _, r := range []struct{ methode, chemin string }{
		{"GET", "/settings/signing"},
		{"GET", "/scripts/10/publications/new"},
	} {
		if w := b.envoyer(lea, r.methode, r.chemin, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s %s : code %d", r.methode, r.chemin, w.Code)
		}
	}
	for chemin, f := range map[string]url.Values{
		"/settings/signing/create":                      {},
		"/settings/signing/rotate":                      {"nouvelle": {"hub"}},
		"/scripts/10/publications/new":                  {"cible": {"tous"}},
		"/scripts/10/publications/" + pub + "/withdraw": {},
	} {
		if w := b.envoyer(lea, "POST", chemin, f); w.Code != http.StatusForbidden {
			t.Errorf("POST %s : code %d", chemin, w.Code)
		}
	}
	if n := b.compter(`SELECT COUNT(*) FROM signatures`); n != 1 {
		t.Errorf("%d signature(s)", n)
	}
	if n := b.compter(`SELECT COUNT(*) FROM publications WHERE retire_le IS NULL`); n != 1 {
		t.Errorf("%d publication(s) en cours", n)
	}
	if n := b.compter(`SELECT COUNT(*) FROM cles_publication`); n != 1 {
		t.Errorf("%d clé(s)", n)
	}
}

// publier signe et publie le script 10 comme l'admin, et rend l'id de la
// publication.
func (b *banc) publier(f url.Values) string {
	b.t.Helper()
	w := b.envoyer(admin, "POST", "/scripts/10/publications/new", f)
	if w.Code != http.StatusSeeOther {
		b.t.Fatalf("publication : code %d\n%s", w.Code, w.Body)
	}
	var id string
	b.d.DB.QueryRow(`SELECT id FROM publications ORDER BY id DESC LIMIT 1`).Scan(&id)
	return id
}

// TestSignatureHorsLigne : avec une clé hors ligne, la page affiche la
// charge à signer ; une signature collée fausse ne publie rien, la bonne
// est vérifiée puis gardée.
func TestSignatureHorsLigne(t *testing.T) {
	b := nouveauBanc(t)
	id, pub, priv := cleHorsLigne(t)
	if w := b.envoyer(admin, "POST", "/settings/signing/declare", url.Values{"publique": {pub}}); w.Code != http.StatusSeeOther {
		t.Fatalf("déclaration : %d", w.Code)
	}
	h := sha256.Sum256(b.zip)
	charge := signature.ChargeScript("diagnostic", "1.2.0", h[:])
	page := b.envoyer(admin, "GET", "/scripts/10/publications/new", nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), string(charge)) || !strings.Contains(page.Body.String(), id) {
		t.Fatalf("charge non affichée (%d) :\n%s", page.Code, page.Body)
	}
	if strings.Contains(page.Body.String(), `name="phrase"`) {
		t.Error("phrase demandée pour une clé hors ligne")
	}
	autre := signature.Signer(priv, signature.ChargeScript("diagnostic", "1.2.1", h[:]))
	for _, sig := range []string{"", "AAAA", autre} {
		if w := b.envoyer(admin, "POST", "/scripts/10/publications/new", url.Values{"signature": {sig}, "cible": {"tous"}}); w.Code != http.StatusBadRequest {
			t.Errorf("signature %q : code %d", sig, w.Code)
		}
	}
	if n := b.compter(`SELECT COUNT(*) FROM signatures`) + b.compter(`SELECT COUNT(*) FROM publications`); n != 0 {
		t.Fatalf("%d ligne(s) après refus", n)
	}
	sig := signature.Signer(priv, charge)
	b.publier(url.Values{"signature": {sig + "\r\n"}, "cible": {"tous"}})
	if b.compter(`SELECT COUNT(*) FROM signatures WHERE type = 'script' AND objet_id = 10 AND hors_ligne = 1 AND cle_id = ? AND signature = ?`, id, sig) != 1 {
		t.Error("signature hors ligne non gardée")
	}
	p, err := ScriptSigne(context.Background(), b.d, 10)
	if err != nil || p.Signature != sig || p.CleID != id || p.SHA256 != hex.EncodeToString(h[:]) || p.Slug != "diagnostic" ||
		p.Version != "1.2.0" || p.Taille != int64(len(b.zip)) || p.Public != "technicien" {
		t.Errorf("ScriptSigne = %+v, %v", p, err)
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.signed'`) != 1 ||
		b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.published'`) != 1 {
		t.Error("signature ou publication non journalisée")
	}
}

// TestSignatureHorsLigneCommeLaDoc : la commande de signature hors ligne
// affichée par la page nomme le même fichier de clé que docs/en et docs/fr
// (signing.md), quelle que soit la langue.
func TestSignatureHorsLigneCommeLaDoc(t *testing.T) {
	b := nouveauBanc(t)
	_, pub, _ := cleHorsLigne(t)
	if w := b.envoyer(admin, "POST", "/settings/signing/declare", url.Values{"publique": {pub}}); w.Code != http.StatusSeeOther {
		t.Fatalf("déclaration : %d", w.Code)
	}
	cle := regexp.MustCompile(`relais-sign sign --key (\S+)`)
	var noms []string
	for _, langue := range []string{"en", "fr"} {
		doc, err := os.ReadFile(filepath.Join("..", "..", "docs", langue, "signing.md"))
		if err != nil {
			t.Fatal(err)
		}
		m := cle.FindSubmatch(doc)
		if m == nil {
			t.Fatalf("docs/%s/signing.md sans « relais-sign sign --key »", langue)
		}
		noms = append(noms, string(m[1]))
	}
	if noms[0] != noms[1] {
		t.Fatalf("docs/en : %s, docs/fr : %s", noms[0], noms[1])
	}
	page := b.envoyer(admin, "GET", "/scripts/10/publications/new", nil)
	m := cle.FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || m == nil || m[1] != noms[0] {
		t.Fatalf("page (%d) : %v, docs : %s", page.Code, m, noms[0])
	}
}

// TestPublicationCiblee : une publication vers un site ou un boîtier
// n'atteint que lui ; un agent sans scripts ne reçoit rien ; le retrait
// renvoie la liste sans le script.
func TestPublicationCiblee(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	for _, id := range []int64{4, 5, 6} {
		b.agents.Connecter(id)
	}
	// Aucun script : listes vides envoyées aux agents 0.5.0, rien au 0.4.0.
	for _, id := range []int64{4, 5} {
		if s, ok := b.liste(id); !ok || len(s.Liste) != 0 {
			t.Errorf("boîtier %d : liste initiale %+v (%v)", id, s, ok)
		}
	}
	if n := len(b.messages(6, agentproto.TScripts)) + len(b.messages(6, agentproto.TClePublication)); n != 0 {
		t.Errorf("agent 0.4.0 : %d message(s)", n)
	}

	pub := b.publier(url.Values{"cible": {"selection"}, "dest.s": {"2"}})
	if s, _ := b.liste(5); len(s.Liste) != 1 || s.Liste[0].Slug != "diagnostic" || s.Liste[0].Signature == "" {
		t.Errorf("boîtier 5 : %+v", s)
	}
	if s, _ := b.liste(4); len(s.Liste) != 0 {
		t.Errorf("boîtier 4 (autre site) : %+v", s)
	}
	if b.compter(`SELECT COUNT(*) FROM scripts WHERE id = 10 AND etat = 'publie'`) != 1 {
		t.Error("état du script non publié")
	}

	// Sélection d'un boîtier par case, et d'un site sans agent récent.
	b.publier(url.Values{"cible": {"selection"}, "boitier": {"4", "6"}})
	if s, _ := b.liste(4); len(s.Liste) != 1 {
		t.Errorf("boîtier 4 : %+v", s)
	}
	if n := len(b.messages(6, agentproto.TScripts)); n != 0 {
		t.Errorf("agent 0.4.0 : %d liste(s)", n)
	}
	l, _ := Liste(context.Background(), b.d, 6)
	if len(l) != 1 {
		t.Errorf("Liste(6) = %+v", l)
	}

	// Une sélection vide est refusée.
	if w := b.envoyer(admin, "POST", "/scripts/10/publications/new", url.Values{"cible": {"selection"}}); w.Code != http.StatusBadRequest {
		t.Errorf("sélection vide : code %d", w.Code)
	}

	// scripts.ok : version acquittée, refus remontés et gardés.
	s5, _ := b.liste(5)
	n5 := len(b.messages(5, agentproto.TScripts))
	b.recevoir(5, agentproto.TScriptsOK, agentproto.ScriptsOK{Version: s5.Version, Refuses: []string{"diagnostic@1.2.0"}})
	var refuses string
	b.d.DB.QueryRow(`SELECT IFNULL(scripts_refuses, '') FROM boitiers WHERE id = 5`).Scan(&refuses)
	if !strings.Contains(refuses, "diagnostic@1.2.0") {
		t.Errorf("refus non gardé : %q", refuses)
	}
	e, err := Etat(context.Background(), b.d, 10)
	if err != nil || !slices.Contains(e.Refuse, "Relais-05") {
		t.Errorf("Etat : %+v, %v", e, err)
	}
	Pousser(context.Background(), b.d)
	if n := len(b.messages(5, agentproto.TScripts)); n != n5 {
		t.Errorf("liste acquittée renvoyée (%d → %d)", n5, n)
	}

	// Retrait de la publication du site 2.
	if w := b.envoyer(admin, "POST", "/scripts/10/publications/"+pub+"/withdraw", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("retrait : code %d", w.Code)
	}
	if s, _ := b.liste(5); len(s.Liste) != 0 || s.Version <= s5.Version {
		t.Errorf("boîtier 5 après retrait : %+v", s)
	}
	if s, _ := b.liste(4); len(s.Liste) != 1 {
		t.Errorf("boîtier 4 après retrait du site 2 : %+v", s)
	}
}

// TestPublierTous : « tout le parc » atteint chaque agent récent.
func TestPublierTous(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	b.publier(url.Values{"cible": {"tous"}})
	b.agents.Connecter(4)
	b.agents.Connecter(5)
	for _, id := range []int64{4, 5} {
		cles, scripts := b.messages(id, agentproto.TClePublication), b.messages(id, agentproto.TScripts)
		if len(cles) != 1 || len(scripts) != 1 {
			t.Fatalf("boîtier %d : %d clé(s), %d liste(s)", id, len(cles), len(scripts))
		}
		// La clé part avant la liste : le boîtier la connaît pour vérifier.
		envois := b.agents.Envois()
		ic := slices.IndexFunc(envois, func(e apptest.Envoi) bool { return e.BoitierID == id && e.Message.Type == agentproto.TClePublication })
		is := slices.IndexFunc(envois, func(e apptest.Envoi) bool { return e.BoitierID == id && e.Message.Type == agentproto.TScripts })
		if ic > is {
			t.Errorf("boîtier %d : liste avant la clé", id)
		}
		if s, _ := b.liste(id); len(s.Liste) != 1 {
			t.Errorf("boîtier %d : %+v", id, s)
		}
	}
	// Un script retiré du catalogue quitte les listes.
	b.d.DB.Exec(`UPDATE scripts SET retire_le = 1 WHERE id = 10`)
	Pousser(context.Background(), b.d)
	if s, _ := b.liste(4); len(s.Liste) != 0 {
		t.Errorf("script retiré encore listé : %+v", s)
	}
}

// TestUneVersionParSlug : une nouvelle version publiée vers un boîtier
// remplace l'ancienne dans sa liste ; la dernière publication l'emporte,
// et retirer celle-ci rend la précédente.
func TestUneVersionParSlug(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	b.ajouterScript(11, "diagnostic", "1.3.0", archiveScript(t, "diagnostic", "1.3.0"))
	b.ajouterScript(12, "inventaire", "1.0.0", archiveScript(t, "inventaire", "1.0.0"))
	publier := func(id int64) string {
		t.Helper()
		w := b.envoyer(admin, "POST", "/scripts/"+strconv.FormatInt(id, 10)+"/publications/new", url.Values{"cible": {"tous"}})
		if w.Code != http.StatusSeeOther {
			t.Fatalf("publication de %d : code %d\n%s", id, w.Code, w.Body)
		}
		var pub string
		b.d.DB.QueryRow(`SELECT id FROM publications ORDER BY id DESC LIMIT 1`).Scan(&pub)
		return pub
	}
	versions := func() string {
		t.Helper()
		l, err := Liste(context.Background(), b.d, 4)
		if err != nil {
			t.Fatal(err)
		}
		var s []string
		for _, p := range l {
			s = append(s, p.Slug+"@"+p.Version)
		}
		return strings.Join(s, " ")
	}
	publier(10)
	publier(12)
	publier(11)
	if v := versions(); v != "diagnostic@1.3.0 inventaire@1.0.0" {
		t.Fatalf("après 1.3.0 : %q", v)
	}
	pub12 := publier(10) // retour à 1.2.0
	if v := versions(); v != "diagnostic@1.2.0 inventaire@1.0.0" {
		t.Fatalf("après republication de 1.2.0 : %q", v)
	}
	if w := b.envoyer(admin, "POST", "/scripts/10/publications/"+pub12+"/withdraw", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("retrait : code %d", w.Code)
	}
	if v := versions(); v != "diagnostic@1.3.0 inventaire@1.0.0" {
		t.Fatalf("après retrait : %q", v)
	}
}

// groupe crée par la base un groupe de sites en cours (internal/groupes
// importe ce paquet : ses tests ne peuvent servir ici).
func (b *banc) groupe(id int64, nom string, sites ...int64) {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (?, ?, 0)`, id, nom); err != nil {
		b.t.Fatal(err)
	}
	for _, s := range sites {
		if _, err := b.d.DB.Exec(`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (?, ?, 0)`, id, s); err != nil {
			b.t.Fatal(err)
		}
	}
}

func slugs(l []agentproto.ScriptPublie) []string {
	var s []string
	for _, x := range l {
		s = append(s, x.Slug)
	}
	return s
}

// TestPublicationVersGroupe : une publication peut viser un groupe de
// sites en cours ({"groupes":[…]}) ; elle atteint les boîtiers de ses
// sites et eux seuls ; un groupe inconnu ou archivé est refusé ; une
// cible sans groupe s'écrit comme avant (agent et base 0.6.1).
func TestPublicationVersGroupe(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	ctx := context.Background()
	b.groupe(1, "Région Est", 2)
	b.groupe(2, "Ancien")
	if _, err := b.d.DB.Exec(`UPDATE groupes_sites SET retire_le = 1 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	for _, g := range []int64{2, 9} {
		if _, err := signerEtPublier(ctx, b.d, admin, 10, "", "", Cible{Groupes: []int64{g}}); !errors.Is(err, ErrCible) {
			t.Errorf("groupe %d : %v", g, err)
		}
	}
	if _, err := signerEtPublier(ctx, b.d, admin, 10, "", "", Cible{Groupes: []int64{1, 1}}); err != nil {
		t.Fatal(err)
	}
	var cible string
	b.d.DB.QueryRow(`SELECT cible FROM publications ORDER BY id DESC LIMIT 1`).Scan(&cible)
	if cible != `{"sites":null,"boitiers":null,"groupes":[1]}` {
		t.Errorf("cible : %s", cible)
	}
	if c := (Cible{Sites: []int64{2}}).encoder(); c != `{"sites":[2],"boitiers":null}` {
		t.Errorf("cible sans groupe : %s", c)
	}
	for id, attendu := range map[int64]int{4: 0, 5: 1, 6: 0} {
		if l, err := Liste(ctx, b.d, id); err != nil || len(l) != attendu {
			t.Errorf("boîtier %d : %v %v", id, slugs(l), err)
		}
	}
	e, err := Etat(ctx, b.d, 10)
	if err != nil || len(e.Publications) != 1 || !slices.Equal(e.Publications[0].Cibles, []string{"Région Est"}) {
		t.Errorf("Etat : %+v %v", e, err)
	}
}

// TestPublicationSuitLeGroupe : la cible d'un groupe se résout à chaque
// calcul de liste : un site ajouté au groupe est couvert d'office, un
// site retiré ou un groupe archivé ne l'est plus.
func TestPublicationSuitLeGroupe(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	ctx := context.Background()
	b.groupe(1, "Région Est", 2)
	if _, err := signerEtPublier(ctx, b.d, admin, 10, "", "", Cible{Groupes: []int64{1}}); err != nil {
		t.Fatal(err)
	}
	if l, _ := Liste(ctx, b.d, 4); len(l) != 0 {
		t.Fatalf("site 1 hors groupe : %v", slugs(l))
	}
	if _, err := b.d.DB.Exec(`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{4, 5, 6} {
		if l, _ := Liste(ctx, b.d, id); len(l) != 1 {
			t.Errorf("boîtier %d après ajout du site 1 : %v", id, slugs(l))
		}
	}
	if _, err := b.d.DB.Exec(`UPDATE groupe_sites SET retire_le = 2 WHERE groupe_id = 1 AND site_id = 1`); err != nil {
		t.Fatal(err)
	}
	if l, _ := Liste(ctx, b.d, 4); len(l) != 0 {
		t.Errorf("site 1 retiré : %v", slugs(l))
	}
	if _, err := b.d.DB.Exec(`UPDATE groupes_sites SET retire_le = 3 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if l, _ := Liste(ctx, b.d, 5); len(l) != 0 {
		t.Errorf("groupe archivé : %v", slugs(l))
	}
}

// TestPublierVersGroupe : la page de publication choisit sites et groupes
// par le sélecteur ; une action du sélecteur réaffiche sans rien publier,
// l'envoi publie vers le groupe retenu.
func TestPublierVersGroupe(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	b.groupe(1, "Région Est", 2)
	page := b.envoyer(admin, "GET", "/scripts/10/publications/new", nil).Body.String()
	if !strings.Contains(page, `data-pick="dest"`) || !strings.Contains(page, `name="boitier"`) {
		t.Fatalf("sélecteur ou boîtiers absents :\n%s", page)
	}
	w := b.envoyer(admin, "POST", "/scripts/10/publications/new", url.Values{"cible": {"selection"}, "pk": {"dest:+g1"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="dest.g" value="1"`) || !strings.Contains(w.Body.String(), "Région Est") {
		t.Fatalf("ajout du groupe : %d\n%s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `value="selection" checked`) {
		t.Error("choix de la cible perdu")
	}
	if n := b.compter(`SELECT COUNT(*) FROM publications`); n != 0 {
		t.Fatalf("%d publication(s) sur une action du sélecteur", n)
	}
	b.publier(url.Values{"cible": {"selection"}, "dest.g": {"1"}})
	var cible string
	b.d.DB.QueryRow(`SELECT cible FROM publications ORDER BY id DESC LIMIT 1`).Scan(&cible)
	if cible != `{"sites":null,"boitiers":null,"groupes":[1]}` {
		t.Errorf("cible : %s", cible)
	}
	b.publier(url.Values{"cible": {"selection"}, "dest.s": {"2"}, "boitier": {"4"}})
	b.d.DB.QueryRow(`SELECT cible FROM publications ORDER BY id DESC LIMIT 1`).Scan(&cible)
	if cible != `{"sites":[2],"boitiers":[4]}` {
		t.Errorf("cible sites et boîtier : %s", cible)
	}
}

// TestPublierVersBureau : le site par défaut se choisit comme cible de
// publication (le sélecteur le propose et le retient).
func TestPublierVersBureau(t *testing.T) {
	b := nouveauBanc(t)
	b.creerCleHub()
	apptest.SiteParDefaut(t, b.d.DB, 40, "Bureau")
	page := b.envoyer(admin, "GET", "/scripts/10/publications/new", nil).Body.String()
	if !strings.Contains(page, `data-types="gsd"`) {
		t.Fatalf("sélecteur sans le site par défaut :\n%s", page)
	}
	w := b.envoyer(admin, "POST", "/scripts/10/publications/new", url.Values{"cible": {"selection"}, "pk": {"dest:+s40"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="dest.s" value="40"`) {
		t.Fatalf("ajout du Bureau : %d\n%s", w.Code, w.Body)
	}
}
