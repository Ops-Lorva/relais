package utilisateurs

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// html returns s as html/template writes it in a text.
func html(s string) string { return strings.ReplaceAll(s, "+", "&#43;") }

// cleED25519 returns a public key in authorized_keys format and its fingerprint.
func cleED25519(t *testing.T, commentaire string) (string, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	ligne := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(p))) + " " + commentaire
	return ligne, ssh.FingerprintSHA256(p)
}

// TestAjouterCleEleve: adding an SSH key and drawing an SSH config token
// require elevation; an added key mails its owner (compte.securite).
func TestAjouterCleEleve(t *testing.T) {
	d, h := hub(t)
	recus := make(chan evenements.Evenement, 32)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	id, c := compte(t, d, "Bruno", "technicien")
	cle, empreinte := cleED25519(t, "portable")
	form := url.Values{"nom": {"portable"}, "cle": {cle}}
	if w := requete(h, "POST", "/profile/keys", form, c); w.Code != http.StatusForbidden {
		t.Fatalf("clé sans élévation : %d", w.Code)
	}
	if w := requete(h, "POST", "/profile/ssh-config/token", url.Values{}, c); w.Code != http.StatusForbidden {
		t.Fatalf("jeton sans élévation : %d", w.Code)
	}
	if n := entier(t, d, `SELECT (SELECT COUNT(*) FROM cles_ssh) + (SELECT COUNT(*) FROM jetons_config_ssh)`); n != 0 {
		t.Fatalf("%d lignes sans élévation", n)
	}
	jeton := eleve(t, d, c)
	form.Set("elevation", jeton)
	if w := requete(h, "POST", "/profile/keys", form, c); w.Code != http.StatusOK {
		t.Fatalf("clé : %d", w.Code)
	}
	if w := requete(h, "POST", "/profile/ssh-config/token", url.Values{"elevation": {jeton}}, c); w.Code != http.StatusOK {
		t.Fatalf("jeton : %d", w.Code)
	}
	limite := time.After(2 * time.Second)
	for vu := false; !vu; {
		select {
		case e := <-recus:
			vu = e.Type == evenements.CompteSecurite && e.SujetID != nil && *e.SujetID == id &&
				e.Detail["action"] == "ssh_key_added" && e.Detail["empreinte"] == empreinte
		case <-limite:
			t.Fatal("pas de compte.securite pour la clé ajoutée")
		}
	}
}

func TestAjouterCle(t *testing.T) {
	d, h := hub(t)
	id, c := compte(t, d, "Bruno", "technicien")
	jt := eleve(t, d, c)
	cle, empreinte := cleED25519(t, "technicien@portable")

	w := requete(h, "POST", "/profile/keys", url.Values{"elevation": {jt}, "nom": {"portable"}, "cle": {"\n" + cle + "\n"}}, c)
	if w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	if !strings.HasPrefix(empreinte, "SHA256:") || !strings.Contains(w.Body.String(), html(empreinte)) || !strings.Contains(w.Body.String(), "portable") {
		t.Fatal("clé absente du profil")
	}
	// Narrow card: fingerprint truncated in the middle, whole in title and
	// copied on click.
	court := empreinte[:18] + "…" + empreinte[len(empreinte)-5:]
	if !strings.Contains(w.Body.String(), `title="`+html(empreinte)+`" data-copier="`+html(empreinte)+`">`+html(court)+`</button>`) {
		t.Errorf("empreinte non tronquée :\n%s", w.Body.String())
	}
	var typ, enBase string
	if err := d.DB.QueryRow(`SELECT type, empreinte FROM cles_ssh WHERE utilisateur_id = ?`, id).Scan(&typ, &enBase); err != nil {
		t.Fatal(err)
	}
	if typ != "ed25519" || enBase != empreinte {
		t.Fatalf("type %q empreinte %q", typ, enBase)
	}

	w = requete(h, "POST", "/profile/keys", url.Values{"elevation": {jt}, "nom": {"Autre"}, "cle": {"ssh-ed25519 pas-une-cle"}}, c)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Clé SSH invalide") {
		t.Fatalf("clé invalide : %d", w.Code)
	}
	w = requete(h, "POST", "/profile/keys", url.Values{"elevation": {jt}, "nom": {"Encore"}, "cle": {cle}}, c)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Clé déjà enregistrée") {
		t.Fatalf("doublon : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_ssh`); n != 1 {
		t.Fatalf("%d clés", n)
	}
	// Without a name, the key's comment serves as the name.
	autre, _ := cleED25519(t, "atelier")
	requete(h, "POST", "/profile/keys", url.Values{"elevation": {jt}, "cle": {autre}}, c)
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_ssh WHERE nom = 'atelier'`); n != 1 {
		t.Fatal("nom tiré du commentaire")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.ssh_key_added'`); n != 2 {
		t.Fatalf("journal : %d", n)
	}
}

func TestRetirerCle(t *testing.T) {
	d, h := hub(t)
	_, c := compte(t, d, "Bruno", "technicien")
	jt := eleve(t, d, c)
	_, cLea := compte(t, d, "Léa", "technicien")
	cle, empreinte := cleED25519(t, "portable")
	requete(h, "POST", "/profile/keys", url.Values{"elevation": {jt}, "nom": {"portable"}, "cle": {cle}}, c)
	id := entier(t, d, `SELECT id FROM cles_ssh`)

	// Someone else's key: not found.
	if w := requete(h, "POST", "/profile/keys/"+itoa(id)+"/remove", url.Values{}, cLea); w.Code != http.StatusNotFound {
		t.Fatalf("clé d'un autre : %d", w.Code)
	}
	w := requete(h, "POST", "/profile/keys/"+itoa(id)+"/remove", url.Values{}, c)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), html(empreinte)) {
		t.Fatalf("retrait : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_ssh WHERE id = ? AND retiree_le IS NOT NULL`, id); n != 1 {
		t.Fatal("ligne absente ou non marquée")
	}
	// A removed key can be added again.
	if w := requete(h, "POST", "/profile/keys", url.Values{"elevation": {jt}, "nom": {"portable"}, "cle": {cle}}, c); w.Code != http.StatusOK {
		t.Fatalf("rajout : %d", w.Code)
	}
}

func TestChangerMotDePasse(t *testing.T) {
	d, h := hub(t)
	id, c := compte(t, d, "Bruno", "technicien")
	ancien := "mot de passe initial"
	hash, _ := auth.HacherMotDePasse(ancien)
	d.DB.Exec(`UPDATE utilisateurs SET mdp_hash = ? WHERE id = ?`, hash, id)

	for _, cas := range []struct {
		form    url.Values
		message string
	}{
		{url.Values{"ancien": {"faux"}, "nouveau": {"nouveau mot de passe"}, "confirmation": {"nouveau mot de passe"}}, "Ancien mot de passe incorrect"},
		{url.Values{"ancien": {ancien}, "nouveau": {"court"}, "confirmation": {"court"}}, "Au moins 12 caractères"},
		{url.Values{"ancien": {ancien}, "nouveau": {"nouveau mot de passe"}, "confirmation": {"autre mot de passe"}}, "Les deux mots de passe diffèrent"},
		{url.Values{"ancien": {ancien}, "nouveau": {strings.Repeat("a", 1025)}, "confirmation": {strings.Repeat("a", 1025)}}, "Mot de passe trop long"},
		{url.Values{"ancien": {ancien}, "nouveau": {strings.Repeat(" ", 14)}, "confirmation": {strings.Repeat(" ", 14)}}, "Mot de passe vide"},
	} {
		w := requete(h, "POST", "/profile/password", cas.form, c)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), cas.message) {
			t.Errorf("%q : %d", cas.message, w.Code)
		}
	}
	w := requete(h, "POST", "/profile/password", url.Values{"ancien": {ancien}, "nouveau": {"nouveau mot de passe"}, "confirmation": {"nouveau mot de passe"}}, c)
	if w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	d.DB.QueryRow(`SELECT mdp_hash FROM utilisateurs WHERE id = ?`, id).Scan(&hash)
	if !auth.VerifierMotDePasse(hash, "nouveau mot de passe") {
		t.Fatal("mot de passe inchangé")
	}
}

func TestProfilTheme(t *testing.T) {
	d, h := hub(t)
	_, c := compte(t, d, "Bruno", "technicien")
	corps := requete(h, "GET", "/account/preferences", nil, c).Body.String()
	for _, m := range []string{"Bruno · technicien", `data-t="system"`, `data-t="light"`, `data-t="dark"`, "Système", "Clair", "Sombre"} {
		if !strings.Contains(corps, m) {
			t.Errorf("profil sans %q", m)
		}
	}
}

// changerDepuis posts a password change from address adresse.
func changerDepuis(h http.Handler, c *http.Cookie, adresse, ancien string) *httptest.ResponseRecorder {
	form := url.Values{"ancien": {ancien}, "nouveau": {"nouveau mot de passe"}, "confirmation": {"nouveau mot de passe"}}
	r := httptest.NewRequest("POST", "/profile/password", strings.NewReader(form.Encode()))
	r.RemoteAddr = adresse + ":5000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// TestChangePasswordThrottledPerAccount: guessing the current password
// from a session holds the account back as failed logins do: after five
// wrong ones, the right one is refused too.
func TestChangePasswordThrottledPerAccount(t *testing.T) {
	d, h := hub(t)
	id, c := compte(t, d, "Bruno", "technicien")
	ancien := "mot de passe initial"
	hash, _ := auth.HacherMotDePasse(ancien)
	d.DB.Exec(`UPDATE utilisateurs SET mdp_hash = ? WHERE id = ?`, hash, id)
	for i := 1; i <= 5; i++ {
		if w := changerDepuis(h, c, fmt.Sprintf("198.51.100.%d", i), "faux"); w.Code != http.StatusBadRequest {
			t.Fatalf("wrong password %d: %d", i, w.Code)
		}
	}
	if w := changerDepuis(h, c, "198.51.100.99", ancien); w.Code != http.StatusBadRequest {
		t.Fatalf("right password while held back: %d", w.Code)
	}
	d.DB.QueryRow(`SELECT mdp_hash FROM utilisateurs WHERE id = ?`, id).Scan(&hash)
	if !auth.VerifierMotDePasse(hash, ancien) {
		t.Fatal("password changed while held back")
	}
}

// TestChangePasswordLimitedPerAddress: the route is limited per address.
func TestChangePasswordLimitedPerAddress(t *testing.T) {
	d, h := hub(t)
	_, c := compte(t, d, "Bruno", "technicien")
	for i := 1; i <= 10; i++ {
		if w := changerDepuis(h, c, "198.51.100.7", "faux"); w.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	w := changerDepuis(h, c, "198.51.100.7", "faux")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("attempt beyond the limit: %d", w.Code)
	}
	if s, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || s < 1 || s > 60 {
		t.Errorf("Retry-After %q", w.Header().Get("Retry-After"))
	}
	if !strings.Contains(w.Body.String(), "1 min") {
		t.Errorf("wait missing from the page:\n%s", w.Body.String())
	}
}
