package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/deuxfa"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

func TestDernierFacteurIrretirable(t *testing.T) {
	d, h := hub(t)
	id, secret, c := connecteTOTP(t, d, h, "lea@example.test")
	f, _ := deuxfa.Lister(context.Background(), d, id)
	retirer := fmt.Sprintf("/profile/security/totp/%d/remove", f.TOTP[0].ID)
	if w := requete(h, "POST", retirer, url.Values{}, c); w.Code != http.StatusForbidden {
		t.Fatalf("retrait sans élévation : %d", w.Code)
	}
	w := requete(h, "POST", retirer, url.Values{"elevation": {elever(t, h, c, secret)}}, c)
	if w.Code != http.StatusConflict {
		t.Fatalf("retrait du dernier facteur : %d", w.Code)
	}
	if ok, _ := deuxfa.AuMoinsUn(context.Background(), d, id); !ok {
		t.Fatal("dernier facteur retiré")
	}
}

func TestPlusieursTOTPEtPasskeys(t *testing.T) {
	d, h := hub(t)
	recus := make(chan evenements.Evenement, 16)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	id, secret, c := connecteTOTP(t, d, h, "lea@example.test")

	// Ajouter un facteur quand on en a un exige l'élévation.
	if w := requete(h, "POST", "/profile/security/totp", url.Values{"nom": {"tablette"}}, c); w.Code != http.StatusForbidden {
		t.Fatalf("ajout sans élévation : %d", w.Code)
	}
	if w := requeteJSON(h, "/profile/security/passkeys/options", nil, nil, c); w.Code != http.StatusForbidden {
		t.Fatalf("passkey sans élévation : %d", w.Code)
	}
	jeton := elever(t, h, c, secret)
	if w, _ := inscrireTOTP(t, h, c, jeton); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/account/security" {
		t.Fatalf("second TOTP : %d %q", w.Code, w.Header().Get("Location"))
	}
	a := nouvelAuthentificateur(t, origineHub)
	defi, options := defiPasskey(t, requeteJSON(h, "/profile/security/passkeys/options", nil, map[string]string{"X-Relais-Elevation": jeton}, c))
	w := requeteJSON(h, "/profile/security/passkeys", map[string]any{"defi": defi, "nom": "clé USB", "reponse": json.RawMessage(a.creer(options))},
		map[string]string{"X-Relais-Elevation": jeton}, c)
	if w.Code != http.StatusOK {
		t.Fatalf("passkey : %d %s", w.Code, w.Body.String())
	}
	f, _ := deuxfa.Lister(context.Background(), d, id)
	if len(f.TOTP) != 2 || len(f.Passkeys) != 1 || f.Passkeys[0].Nom != "clé USB" {
		t.Fatalf("facteurs %+v", f)
	}
	b := requete(h, "GET", "/account/security", nil, c).Body.String()
	if !strings.Contains(b, "tablette") && !strings.Contains(b, "téléphone") || !strings.Contains(b, "clé USB") {
		t.Fatalf("page sécurité :\n%s", b)
	}
	retirer := fmt.Sprintf("/profile/security/passkeys/%d/remove", f.Passkeys[0].ID)
	if w := requete(h, "POST", retirer, url.Values{"elevation": {jeton}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("retrait de la passkey : %d", w.Code)
	}
	if f, _ := deuxfa.Lister(context.Background(), d, id); len(f.Passkeys) != 0 {
		t.Fatalf("passkey non retirée : %+v", f)
	}
	// Chaque changement prévient le compte (bus asynchrone).
	n := 0
	for fin := time.After(2 * time.Second); n < 3; {
		select {
		case e := <-recus:
			if e.Type == evenements.CompteSecurite && e.SujetID != nil && *e.SujetID == id {
				n++
			}
		case <-fin:
			t.Fatalf("%d événements compte.securite", n)
		}
	}
}

// TestTOTPRemplace : une nouvelle inscription retire le TOTP non confirmé
// précédent, qui ne se confirme plus.
func TestTOTPRemplace(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	_, c := connecterMdp(t, h, "lea@example.test")
	premier := requete(h, "POST", "/profile/security/totp", url.Values{"nom": {"a"}}, c).Body.String()
	s1, a1 := reSecret.FindStringSubmatch(premier), reConfirme.FindStringSubmatch(premier)
	if s1 == nil || a1 == nil {
		t.Fatalf("première inscription :\n%s", premier)
	}
	requete(h, "POST", "/profile/security/totp", url.Values{"nom": {"b"}}, c)
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM totp WHERE confirme_le IS NULL AND retire_le IS NULL`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d TOTP en attente", n)
	}
	requete(h, "POST", a1[1], url.Values{"code": {codeTOTP(t, s1[1], time.Now())}}, c)
	if e, _ := etatSession(t, d, c); e != "inscription" {
		t.Fatalf("TOTP remplacé confirmé : état %q", e)
	}
}

func TestReinitialiserDeuxFA(t *testing.T) {
	d, h := hub(t)
	recus := make(chan evenements.Evenement, 16)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	id, _, c := connecteTOTP(t, d, h, "lea@example.test")
	passkeyPour(t, d, id, nouvelAuthentificateur(t, origineHub))
	ctx := context.Background()
	if _, err := deuxfa.NouveauxCodesSecours(ctx, d, id); err != nil {
		t.Fatal(err)
	}

	if err := ReinitialiserDeuxFA(ctx, d, "personne@example.test", "console"); !errors.Is(err, ErrUtilisateurInconnu) {
		t.Fatalf("e-mail inconnu : %v", err)
	}
	if err := ReinitialiserDeuxFA(ctx, d, "Lea@example.test", "console"); err != nil {
		t.Fatal(err)
	}
	f, _ := deuxfa.Lister(ctx, d, id)
	if len(f.TOTP) != 0 || len(f.Passkeys) != 0 || f.SecoursRestants != 0 {
		t.Fatalf("facteurs restants %+v", f)
	}
	if w := requete(h, "GET", "/devices", nil, c); w.Header().Get("Location") != "/login" {
		t.Fatalf("session encore ouverte : %d %q", w.Code, w.Header().Get("Location"))
	}
	if loc, _ := connecterMdp(t, h, "lea@example.test"); loc != "/account/security" {
		t.Fatalf("reconnexion : %q", loc)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.2fa_reset' AND acteur = 'console'`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d lignes de journal", n)
	}
	select {
	case e := <-recus:
		if e.Type != evenements.CompteSecurite || *e.SujetID != id {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("compte.securite non publié")
	}

	// Par un admin, depuis /users.
	totpPour(t, d, id)
	admin := &app.Utilisateur{ID: creerUtilisateur(t, d, "bruno@example.test", mdpTest, "admin", true), Nom: "bruno", Role: "admin"}
	if err := ReinitialiserDeuxFAParID(ctx, d, id, admin); err != nil {
		t.Fatal(err)
	}
	if ok, _ := deuxfa.AuMoinsUn(ctx, d, id); ok {
		t.Fatal("facteurs non retirés")
	}
}

// La page sécurité est l'onglet Sécurité de Mon compte (mot de passe,
// double authentification), sauf pendant l'inscription forcée, où les
// onglets ne mèneraient nulle part ; /profile/security y mène.
func TestSecuriteOngletsProfil(t *testing.T) {
	d, h := hub(t)
	_, _, c := connecteTOTP(t, d, h, "lea@example.test")
	b := requete(h, "GET", "/account/security", nil, c).Body.String()
	for _, m := range []string{`<nav class="tabs"`, `class="on" href="/account/security"`, `href="/account/field"`, `href="/account/preferences"`,
		`action="/logout"`, `action="/profile/password"`, `name="ancien"`, `action="/profile/security/totp" data-elevation`, `action="/profile/security/recovery-codes" data-elevation`} {
		if !strings.Contains(b, m) {
			t.Errorf("page sans %q", m)
		}
	}
	if w := requete(h, "GET", "/profile/security", nil, c); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/account/security" {
		t.Errorf("/profile/security : %d %q", w.Code, w.Header().Get("Location"))
	}
	creerUtilisateur(t, d, "marc@example.test", mdpTest, "technicien", true)
	_, c = connecterMdp(t, h, "marc@example.test")
	if b := requete(h, "GET", "/account/security", nil, c).Body.String(); strings.Contains(b, `class="tabs"`) || strings.Contains(b, `action="/profile/password"`) {
		t.Fatalf("onglets pendant l'inscription :\n%s", b)
	}
}
