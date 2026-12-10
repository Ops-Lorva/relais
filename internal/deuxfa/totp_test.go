package deuxfa

import (
	"bytes"
	"context"
	"encoding/base32"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// deps returns test dependencies with a public URL.
func deps(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	d.Cfg.URLPublique = "https://relais.example.com"
	d.Cfg.RPID = "relais.example.com"
	return d
}

// utilisateur creates an account and returns it.
func utilisateur(t *testing.T, d *app.Deps, nom string) *app.Utilisateur {
	t.Helper()
	email := strings.ToLower(nom) + "@example.test"
	res, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES (?, ?, 'technicien', 'x', ?)`,
		email, nom, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return &app.Utilisateur{ID: id, Nom: nom, Email: email, Role: "technicien", Droits: droits.Technicien()}
}

// totpConfirme registers and confirms a TOTP; returns its id and its
// secret.
func totpConfirme(t *testing.T, d *app.Deps, u *app.Utilisateur, nom string) (int64, []byte) {
	t.Helper()
	ctx := context.Background()
	id, secret, _, _, err := CommencerTOTP(ctx, d, u, nom)
	if err != nil {
		t.Fatal(err)
	}
	brut, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := ConfirmerTOTP(ctx, d, u.ID, id, codeTOTP(brut, pasTOTP(time.Now()))); err != nil {
		t.Fatal(err)
	}
	return id, brut
}

func TestTOTPVecteursRFC6238(t *testing.T) {
	secret := []byte("12345678901234567890")
	for _, c := range []struct {
		t    int64
		code string
	}{{59, "287082"}, {1111111109, "081804"}, {1234567890, "005924"}} {
		if got := codeTOTP(secret, pasTOTP(time.Unix(c.t, 0))); got != c.code {
			t.Errorf("T = %d : %s, %s attendu", c.t, got, c.code)
		}
	}
}

func TestCommencerTOTP(t *testing.T) {
	d := deps(t)
	u := utilisateur(t, d, "Lea")
	_, secret, uri, png, err := CommencerTOTP(context.Background(), d, u, "téléphone")
	if err != nil {
		t.Fatal(err)
	}
	brut, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil || len(brut) != 20 {
		t.Fatalf("secret %q : %d octets, %v", secret, len(brut), err)
	}
	p, err := url.Parse(uri)
	if err != nil || p.Scheme != "otpauth" || p.Host != "totp" {
		t.Fatalf("uri %q", uri)
	}
	q := p.Query()
	if q.Get("secret") != secret || q.Get("issuer") != "relais.example.com" || q.Get("digits") != "6" || q.Get("period") != "30" || q.Get("algorithm") != "SHA1" {
		t.Errorf("uri %q", uri)
	}
	if !strings.Contains(p.Path, "lea@example.test") {
		t.Errorf("uri sans compte : %q", uri)
	}
	if !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Error("QR non PNG")
	}
}

func TestTOTPFenetre(t *testing.T) {
	d := deps(t)
	u := utilisateur(t, d, "Lea")
	_, secret := totpConfirme(t, d, u, "téléphone")
	base := time.Now().Add(time.Hour) // far from the confirmation's step
	for i, c := range []struct {
		decalage int64
		ok       bool
	}{{-2, false}, {2, false}, {-1, true}, {0, true}, {1, true}} {
		// Each case has its own instant, increasing, so that no step is replayed.
		maintenant := base.Add(time.Duration(10*i) * 30 * time.Second)
		code := codeTOTP(secret, pasTOTP(maintenant)+c.decalage)
		ok, err := VerifierTOTP(context.Background(), d, u.ID, code, maintenant)
		if err != nil {
			t.Fatal(err)
		}
		if ok != c.ok {
			t.Errorf("décalage %d : %v", c.decalage, ok)
		}
	}
}

func TestTOTPRejoue(t *testing.T) {
	d := deps(t)
	u := utilisateur(t, d, "Lea")
	_, secret := totpConfirme(t, d, u, "téléphone")
	maintenant := time.Now().Add(time.Hour)
	code := codeTOTP(secret, pasTOTP(maintenant))
	if ok, _ := VerifierTOTP(context.Background(), d, u.ID, code, maintenant); !ok {
		t.Fatal("premier usage refusé")
	}
	if ok, _ := VerifierTOTP(context.Background(), d, u.ID, code, maintenant); ok {
		t.Fatal("code rejoué accepté")
	}
	// A step earlier than the last accepted one is refused too.
	if ok, _ := VerifierTOTP(context.Background(), d, u.ID, codeTOTP(secret, pasTOTP(maintenant)-1), maintenant); ok {
		t.Fatal("pas antérieur accepté")
	}
}

func TestTOTPNonConfirme(t *testing.T) {
	d := deps(t)
	u := utilisateur(t, d, "Lea")
	ctx := context.Background()
	id, secret, _, _, err := CommencerTOTP(ctx, d, u, "téléphone")
	if err != nil {
		t.Fatal(err)
	}
	brut, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	maintenant := time.Now()
	if ok, _ := VerifierTOTP(ctx, d, u.ID, codeTOTP(brut, pasTOTP(maintenant)), maintenant); ok {
		t.Fatal("TOTP non confirmé accepté")
	}
	if ok, _ := AuMoinsUn(ctx, d, u.ID); ok {
		t.Fatal("TOTP non confirmé compté")
	}
	if err := ConfirmerTOTP(ctx, d, u.ID, id, "000000"); !errors.Is(err, ErrCodeRefuse) {
		t.Fatalf("mauvais code : %v", err)
	}
	if err := ConfirmerTOTP(ctx, d, u.ID+1, id, codeTOTP(brut, pasTOTP(time.Now()))); err == nil {
		t.Fatal("confirmé par un autre utilisateur")
	}
	if err := ConfirmerTOTP(ctx, d, u.ID, id, codeTOTP(brut, pasTOTP(time.Now()))); err != nil {
		t.Fatal(err)
	}
	if ok, _ := AuMoinsUn(ctx, d, u.ID); !ok {
		t.Fatal("TOTP confirmé non compté")
	}
	f, err := Lister(ctx, d, u.ID)
	if err != nil || len(f.TOTP) != 1 || f.TOTP[0].Nom != "téléphone" || f.TOTP[0].ID != id {
		t.Fatalf("Lister : %+v %v", f, err)
	}
}

func TestSecretScelle(t *testing.T) {
	d := deps(t)
	u := utilisateur(t, d, "Lea")
	_, brut := totpConfirme(t, d, u, "téléphone")
	var stocke []byte
	if err := d.DB.QueryRow(`SELECT secret FROM totp`).Scan(&stocke); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stocke, brut) || bytes.Contains(stocke, []byte(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(brut))) {
		t.Fatal("secret en clair en base")
	}
	ouvert, err := d.Cles.Ouvrir(stocke)
	if err != nil || !bytes.Equal(ouvert, brut) {
		t.Fatalf("secret scellé illisible : %v", err)
	}
}

func TestRetirerDernierTOTP(t *testing.T) {
	d := deps(t)
	u := utilisateur(t, d, "Lea")
	ctx := context.Background()
	a, _ := totpConfirme(t, d, u, "a")
	b, _ := totpConfirme(t, d, u, "b")
	if err := RetirerTOTP(ctx, d, u.ID, a); err != nil {
		t.Fatal(err)
	}
	if err := RetirerTOTP(ctx, d, u.ID, b); !errors.Is(err, ErrDernierFacteur) {
		t.Fatalf("dernier facteur : %v", err)
	}
	if err := RetirerTOTP(ctx, d, u.ID, a); !errors.Is(err, ErrFacteurInconnu) {
		t.Fatalf("déjà retiré : %v", err)
	}
	var retires int
	d.DB.QueryRow(`SELECT COUNT(*) FROM totp WHERE retire_le IS NOT NULL`).Scan(&retires)
	if retires != 1 {
		t.Fatalf("%d retirés", retires)
	}
}
