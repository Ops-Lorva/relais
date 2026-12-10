package deuxfa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

const origineHub = "https://relais.example.com"

func webAuthn(t *testing.T, d *app.Deps) *WebAuthn {
	t.Helper()
	w, err := NouveauWebAuthn(d.Cfg)
	if err != nil || w == nil {
		t.Fatalf("NouveauWebAuthn : %v %v", w, err)
	}
	return w
}

// inscrire registers a's passkey for u.
func inscrire(t *testing.T, d *app.Deps, w *WebAuthn, u *app.Utilisateur, a *authentificateur) {
	t.Helper()
	ctx := context.Background()
	options, defi, err := w.CommencerInscription(ctx, d, u, "session")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.TerminerInscription(ctx, d, u, "session", defi, "portable", a.creer(options)); err != nil {
		t.Fatal(err)
	}
}

func TestInscriptionPuisConnexion(t *testing.T) {
	d := deps(t)
	w := webAuthn(t, d)
	u := utilisateur(t, d, "Lea")
	a := nouvelAuthentificateur(t, origineHub)
	ctx := context.Background()

	options, _, err := w.CommencerInscription(ctx, d, u, "session")
	if err != nil {
		t.Fatal(err)
	}
	var o map[string]map[string]any
	json.Unmarshal(options, &o)
	sel, _ := o["publicKey"]["authenticatorSelection"].(map[string]any)
	if sel["residentKey"] != "preferred" || sel["userVerification"] != "preferred" {
		t.Errorf("sélection %v", sel)
	}
	inscrire(t, d, w, u, a)
	f, err := Lister(ctx, d, u.ID)
	if err != nil || len(f.Passkeys) != 1 || f.Passkeys[0].Nom != "portable" || f.Passkeys[0].UtiliseeLe != 0 {
		t.Fatalf("Lister : %+v %v", f, err)
	}
	if ok, _ := AuMoinsUn(ctx, d, u.ID); !ok {
		t.Fatal("passkey non comptée")
	}

	// A second registration excludes the already-known passkey.
	options, _, err = w.CommencerInscription(ctx, d, u, "session")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(options), b64.EncodeToString(a.id)) {
		t.Error("identifiant existant non exclu")
	}

	options, defi, err := w.CommencerConnexion(ctx, d, &u.ID, "", "connexion")
	if err != nil {
		t.Fatal(err)
	}
	id, err := w.TerminerConnexion(ctx, d, "", "connexion", defi, a.signer(options))
	if err != nil || id != u.ID {
		t.Fatalf("connexion : %d %v", id, err)
	}
	var compteur, utilisee int64
	d.DB.QueryRow(`SELECT compteur, IFNULL(utilisee_le, 0) FROM passkeys`).Scan(&compteur, &utilisee)
	if compteur != int64(a.compteur) || utilisee == 0 {
		t.Fatalf("compteur %d utilisée %d", compteur, utilisee)
	}
}

func TestConnexionDecouvrable(t *testing.T) {
	d := deps(t)
	w := webAuthn(t, d)
	u := utilisateur(t, d, "Lea")
	utilisateur(t, d, "Marc")
	a := nouvelAuthentificateur(t, origineHub)
	inscrire(t, d, w, u, a)
	ctx := context.Background()
	options, defi, err := w.CommencerConnexion(ctx, d, nil, "", "connexion")
	if err != nil {
		t.Fatal(err)
	}
	var o map[string]map[string]any
	json.Unmarshal(options, &o)
	if o["publicKey"]["userVerification"] != "required" || o["publicKey"]["allowCredentials"] != nil {
		t.Errorf("options découvrables %s", options)
	}
	id, err := w.TerminerConnexion(ctx, d, "", "connexion", defi, a.signer(options))
	if err != nil || id != u.ID {
		t.Fatalf("connexion : %d %v", id, err)
	}
	// A disabled account no longer logs in.
	d.DB.Exec(`UPDATE utilisateurs SET actif = 0 WHERE id = ?`, u.ID)
	options, defi, _ = w.CommencerConnexion(ctx, d, nil, "", "connexion")
	if _, err := w.TerminerConnexion(ctx, d, "", "connexion", defi, a.signer(options)); err == nil {
		t.Fatal("compte désactivé connecté")
	}
}

func TestDefiRejoue(t *testing.T) {
	d := deps(t)
	w := webAuthn(t, d)
	u := utilisateur(t, d, "Lea")
	a := nouvelAuthentificateur(t, origineHub)
	inscrire(t, d, w, u, a)
	ctx := context.Background()
	options, defi, err := w.CommencerConnexion(ctx, d, &u.ID, "", "elevation")
	if err != nil {
		t.Fatal(err)
	}
	reponse := a.signer(options)
	if _, err := w.TerminerConnexion(ctx, d, "", "elevation", defi, reponse); err != nil {
		t.Fatal(err)
	}
	if _, err := w.TerminerConnexion(ctx, d, "", "elevation", defi, reponse); !errors.Is(err, ErrDefiInconnu) {
		t.Fatalf("défi rejoué : %v", err)
	}
	// An expired challenge is refused.
	options, defi, _ = w.CommencerConnexion(ctx, d, &u.ID, "", "connexion")
	d.DB.Exec(`UPDATE defis_webauthn SET expire_le = ? WHERE id = ?`, time.Now().Add(-time.Second).Unix(), defi)
	if _, err := w.TerminerConnexion(ctx, d, "", "connexion", defi, a.signer(options)); !errors.Is(err, ErrDefiInconnu) {
		t.Fatalf("défi expiré : %v", err)
	}
	// A registration challenge does not serve to log in.
	_, defi, _ = w.CommencerInscription(ctx, d, u, "session")
	if _, err := w.TerminerConnexion(ctx, d, "", "connexion", defi, a.signer(options)); !errors.Is(err, ErrDefiInconnu) {
		t.Fatalf("défi d'inscription : %v", err)
	}
	if _, _, err := w.CommencerConnexion(ctx, d, &u.ID, "", "inscription"); err == nil {
		t.Fatal("usage inscription accepté pour une connexion")
	}
}

func TestCompteurRegresse(t *testing.T) {
	d := deps(t)
	w := webAuthn(t, d)
	u := utilisateur(t, d, "Lea")
	a := nouvelAuthentificateur(t, origineHub)
	inscrire(t, d, w, u, a)
	ctx := context.Background()
	a.compteur = 10
	options, defi, _ := w.CommencerConnexion(ctx, d, &u.ID, "", "connexion")
	if _, err := w.TerminerConnexion(ctx, d, "", "connexion", defi, a.signer(options)); err != nil {
		t.Fatal(err)
	}
	a.compteur = 3 // a clone of the authenticator
	options, defi, _ = w.CommencerConnexion(ctx, d, &u.ID, "", "connexion")
	if _, err := w.TerminerConnexion(ctx, d, "", "connexion", defi, a.signer(options)); !errors.Is(err, ErrPasskeyRefusee) {
		t.Fatalf("compteur régressé : %v", err)
	}
	var compteur int64
	d.DB.QueryRow(`SELECT compteur FROM passkeys`).Scan(&compteur)
	if compteur != 11 {
		t.Fatalf("compteur %d", compteur)
	}
}

func TestOrigineEtrangere(t *testing.T) {
	d := deps(t)
	w := webAuthn(t, d)
	u := utilisateur(t, d, "Lea")
	ctx := context.Background()
	etranger := nouvelAuthentificateur(t, "https://relais.example.net")
	options, defi, _ := w.CommencerInscription(ctx, d, u, "session")
	if err := w.TerminerInscription(ctx, d, u, "session", defi, "x", etranger.creer(options)); !errors.Is(err, ErrPasskeyRefusee) {
		t.Fatalf("inscription d'une autre origine : %v", err)
	}
	a := nouvelAuthentificateur(t, origineHub)
	inscrire(t, d, w, u, a)
	a.origine = "https://relais.example.net"
	options, defi, _ = w.CommencerConnexion(ctx, d, &u.ID, "", "connexion")
	if _, err := w.TerminerConnexion(ctx, d, "", "connexion", defi, a.signer(options)); !errors.Is(err, ErrPasskeyRefusee) {
		t.Fatalf("connexion d'une autre origine : %v", err)
	}
}

// TestDefiAutreSession: a challenge bound to a session serves neither
// another session nor another usage, and the attempt does not consume it.
func TestDefiAutreSession(t *testing.T) {
	d := deps(t)
	w := webAuthn(t, d)
	u := utilisateur(t, d, "Lea")
	a := nouvelAuthentificateur(t, origineHub)
	ctx := context.Background()

	options, defi, err := w.CommencerInscription(ctx, d, u, "session-a")
	if err != nil {
		t.Fatal(err)
	}
	reponse := a.creer(options)
	for _, s := range []string{"session-b", ""} {
		if err := w.TerminerInscription(ctx, d, u, s, defi, "x", reponse); !errors.Is(err, ErrDefiInconnu) {
			t.Fatalf("inscription depuis %q : %v", s, err)
		}
	}
	if err := w.TerminerInscription(ctx, d, u, "session-a", defi, "x", reponse); err != nil {
		t.Fatalf("inscription depuis sa session : %v", err)
	}

	options, defi, err = w.CommencerConnexion(ctx, d, &u.ID, "session-a", "elevation")
	if err != nil {
		t.Fatal(err)
	}
	reponse = a.signer(options)
	if _, err := w.TerminerConnexion(ctx, d, "session-b", "elevation", defi, reponse); !errors.Is(err, ErrDefiInconnu) {
		t.Fatalf("élévation depuis une autre session : %v", err)
	}
	if _, err := w.TerminerConnexion(ctx, d, "session-a", "connexion", defi, reponse); !errors.Is(err, ErrDefiInconnu) {
		t.Fatalf("élévation présentée comme connexion : %v", err)
	}
	if id, err := w.TerminerConnexion(ctx, d, "session-a", "elevation", defi, reponse); err != nil || id != u.ID {
		t.Fatalf("élévation depuis sa session : %d %v", id, err)
	}
}

func TestRPIDVide(t *testing.T) {
	w, err := NouveauWebAuthn(app.Config{URLPublique: origineHub})
	if w != nil || err != nil {
		t.Fatalf("%v %v", w, err)
	}
}

func TestRetirerDernierePasskey(t *testing.T) {
	d := deps(t)
	w := webAuthn(t, d)
	u := utilisateur(t, d, "Lea")
	ctx := context.Background()
	a, b := nouvelAuthentificateur(t, origineHub), nouvelAuthentificateur(t, origineHub)
	inscrire(t, d, w, u, a)
	inscrire(t, d, w, u, b)
	f, _ := Lister(ctx, d, u.ID)
	if err := RetirerPasskey(ctx, d, u.ID, f.Passkeys[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := RetirerPasskey(ctx, d, u.ID, f.Passkeys[1].ID); !errors.Is(err, ErrDernierFacteur) {
		t.Fatalf("dernière passkey : %v", err)
	}
	// The removed passkey no longer logs in.
	options, defi, _ := w.CommencerConnexion(ctx, d, nil, "", "connexion")
	if _, err := w.TerminerConnexion(ctx, d, "", "connexion", defi, a.signer(options)); err == nil {
		t.Fatal("passkey retirée acceptée")
	}
	// With a TOTP, the last passkey can be removed.
	totpConfirme(t, d, u, "téléphone")
	if err := RetirerPasskey(ctx, d, u.ID, f.Passkeys[1].ID); err != nil {
		t.Fatal(err)
	}
}

func TestQR(t *testing.T) {
	b, err := QR("otpauth://totp/relais.example.com:lea@example.test?secret=ABC")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
}
