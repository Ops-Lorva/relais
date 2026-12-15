package connexions

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/store"
)

var (
	bruno = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	lea   = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: sansSSH(), Sites: []int64{1}}
	marc  = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Droits: sansSSH(), Sites: []int64{2}}
)

type banc struct {
	t   *testing.T
	d   *app.Deps
	mux *http.ServeMux
}

// nouveauBanc: box 1 at site 1 (console1 that answers, console2 silent,
// console3 without an adapter; 192.0.2.10 declared, 192.0.2.20 removed),
// box 2 at site 2; Bruno admin, Léa technician of site 1, Marc of site 2.
func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	// The Technician group of these tests has no SSH right, so does not
	// declare addresses (see TestAjouterSSHAvecLeDroit for the right).
	if _, err := d.DB.Exec(`UPDATE groupe_droits SET retire_le = 1 WHERE groupe_id = 2 AND droit = 'ssh.declare'`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Site Nord'), (2, 'Site Sud')`,
		`INSERT INTO boitiers (id, nom, site_id, version_agent) VALUES (1, 'relais-nord', 1, '0.7.0'), (2, 'relais-sud', 2, '0.6.1')`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le, tous_sites, langue) VALUES (1, 'bruno@example.test', 'Bruno', 'admin', 'x', 0, 1, 'fr'),
			(2, 'lea@example.test', 'Léa', 'technicien', 'x', 0, 0, 'fr'), (3, 'marc@example.test', 'Marc', 'technicien', 'x', 0, 0, 'fr')`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (2, 1), (3, 2)`,
		`INSERT INTO ports_console (boitier_id, port_id, nom, adaptateur, repond) VALUES (1, 'console1', 'FTDI FT232R USB UART', 1, 1),
			(1, 'console2', 'Prolific PL2303', 1, 0), (1, 'console3', 'FTDI FT232R USB UART', 0, 0), (2, 'console1', 'FTDI', 1, 1)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, nom_lu, ajoutee_le) VALUES (1, 'ssh', '192.0.2.10', 22, 'sw-acces-01', 1),
			(1, 'telnet', '192.0.2.11', 23, NULL, 1), (2, 'ssh', '198.51.100.10', 22, NULL, 1)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le, retiree_le) VALUES (1, 'ssh', '192.0.2.20', 1, 2)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	b := &banc{t: t, d: d, mux: http.NewServeMux()}
	Register(b.mux, d)
	return b
}

func (b *banc) texte(q string, args ...any) string {
	b.t.Helper()
	var s string
	if err := b.d.DB.QueryRow(q, args...).Scan(&s); err != nil {
		b.t.Fatalf("%s : %v", q, err)
	}
	return s
}

// poster posts the form through a real session of user id, behind
// auth.Middleware; eleve: session opened by passkey (elevation acquired),
// otherwise by TOTP without an elevation token.
func (b *banc) poster(id int64, eleve bool, chemin string, form url.Values) *httptest.ResponseRecorder {
	b.t.Helper()
	facteur := "totp"
	if eleve {
		facteur = "passkey"
	}
	jeton := fmt.Sprintf("session-%d-%d", id, time.Now().UnixNano())
	if _, err := b.d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', ?)`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix(), facteur); err != nil {
		b.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, chemin, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "text/html")
	r.AddCookie(&http.Cookie{Name: "relais_session", Value: jeton})
	w := httptest.NewRecorder()
	auth.Middleware(b.d, b.mux).ServeHTTP(w, apptest.EnLangue(r, "fr"))
	return w
}

func fr() context.Context { return i18n.AvecLangue(context.Background(), "fr") }

// TestListeNomAffiche: chosen name, otherwise read name, otherwise
// "Console N" (or the address); console state; removed addresses absent.
func TestListeNomAffiche(t *testing.T) {
	b := nouveauBanc(t)
	b.d.DB.Exec(`UPDATE ports_console SET nom_lu = 'sw-coeur-01', nom_lu_le = 5, nom_choisi = 'Cœur de réseau' WHERE boitier_id = 1 AND port_id = 'console1'`)
	b.d.DB.Exec(`UPDATE ports_console SET nom_lu = 'sw-etage-02', nom_lu_le = 5 WHERE boitier_id = 1 AND port_id = 'console2'`)
	l, err := Liste(fr(), b.d, 1)
	if err != nil {
		t.Fatal(err)
	}
	attendu := []Connexion{
		{Valeur: "console:console1", Type: "console", Nom: "Cœur de réseau", NomLu: "sw-coeur-01", NomChoisi: "Cœur de réseau", Numero: 1, Etat: "on"},
		{Valeur: "console:console2", Type: "console", Nom: "sw-etage-02", NomLu: "sw-etage-02", Numero: 2, Etat: "idle"},
		{Valeur: "console:console3", Type: "console", Nom: "Console 3", Numero: 3, Etat: "none"},
		{Valeur: "ssh:192.0.2.10", Type: "ssh", Nom: "sw-acces-01", NomLu: "sw-acces-01", Adresse: "192.0.2.10", Port: 22, Etat: "idle"},
		{Valeur: "telnet:192.0.2.11", Type: "telnet", Nom: "192.0.2.11", Adresse: "192.0.2.11", Port: 23, Etat: "idle"},
	}
	if !slices.Equal(l, attendu) {
		t.Fatalf("Liste :\n%+v\nattendu\n%+v", l, attendu)
	}
	if l, err := Liste(fr(), b.d, 99); err != nil || len(l) != 0 {
		t.Fatalf("boîtier inconnu : %+v %v", l, err)
	}
}

// TestRenommerNEcrasePasLu: a chosen name is set next to the read name,
// without erasing it; reverting to the read name clears the chosen name
// only. Logged.
func TestRenommerNEcrasePasLu(t *testing.T) {
	b := nouveauBanc(t)
	ctx := fr()
	b.d.DB.Exec(`UPDATE ports_console SET nom_lu = 'sw-coeur-01', nom_lu_le = 5 WHERE boitier_id = 1 AND port_id = 'console1'`)
	if err := Renommer(ctx, b.d, lea, 1, "console:console1", "  Baie <A>  "); err != nil {
		t.Fatal(err)
	}
	if s := b.texte(`SELECT nom_lu || '|' || nom_choisi || '|' || nom FROM ports_console WHERE boitier_id = 1 AND port_id = 'console1'`); s != "sw-coeur-01|Baie <A>|FTDI FT232R USB UART" {
		t.Fatalf("console1 : %q", s)
	}
	if err := Renommer(ctx, b.d, lea, 1, "ssh:192.0.2.10", "Accès étage"); err != nil {
		t.Fatal(err)
	}
	if s := b.texte(`SELECT nom_lu || '|' || nom_choisi FROM connexions_declarees WHERE adresse = '192.0.2.10'`); s != "sw-acces-01|Accès étage" {
		t.Fatalf("ssh : %q", s)
	}
	if s := b.texte(`SELECT acteur || '|' || IFNULL(boitier_id, '') || '|' || detail FROM journal WHERE action = 'connexions.audit.renamed' ORDER BY id LIMIT 1`); s != "Léa|1|console:console1 Baie <A>" {
		t.Fatalf("journal : %q", s)
	}

	if err := RevenirAuNomLu(ctx, b.d, lea, 1, "console:console1"); err != nil {
		t.Fatal(err)
	}
	if s := b.texte(`SELECT nom_lu || '|' || IFNULL(nom_choisi, 'NULL') FROM ports_console WHERE boitier_id = 1 AND port_id = 'console1'`); s != "sw-coeur-01|NULL" {
		t.Fatalf("revenu : %q", s)
	}
	if l, _ := Liste(ctx, b.d, 1); l[0].Nom != "sw-coeur-01" {
		t.Fatalf("nom affiché %q", l[0].Nom)
	}
	if n := b.texte(`SELECT COUNT(*) FROM journal WHERE action = 'connexions.audit.name_reset'`); n != "1" {
		t.Fatalf("journal du retour : %s", n)
	}

	for _, nom := range []string{"", "   ", strings.Repeat("x", 65), "a\x00b", "a\nb"} {
		if err := Renommer(ctx, b.d, lea, 1, "console:console1", nom); !errors.Is(err, ErrNom) {
			t.Errorf("nom %q : %v", nom, err)
		}
	}
	for _, v := range []string{"console:console9", "ssh:192.0.2.20", "ssh:192.0.2.99", "console", "http:192.0.2.10", ""} {
		if err := Renommer(ctx, b.d, lea, 1, v, "x"); !errors.Is(err, ErrInconnue) {
			t.Errorf("connexion %q : %v", v, err)
		}
	}
}

// TestNomLuNEcrasePasChoisi: a read name (agent, console stream) never
// touches the chosen name; a read name that is not a clean host name is
// not written.
func TestNomLuNEcrasePasChoisi(t *testing.T) {
	b := nouveauBanc(t)
	ctx := fr()
	if err := Renommer(ctx, b.d, bruno, 1, "console:console1", "Cœur"); err != nil {
		t.Fatal(err)
	}
	if err := NoterNomLu(ctx, b.d, 1, "console:console1", "sw-coeur-02"); err != nil {
		t.Fatal(err)
	}
	if s := b.texte(`SELECT nom_lu || '|' || nom_choisi || '|' || (nom_lu_le > 0) FROM ports_console WHERE boitier_id = 1 AND port_id = 'console1'`); s != "sw-coeur-02|Cœur|1" {
		t.Fatalf("console1 : %q", s)
	}
	if err := NoterNomLu(ctx, b.d, 1, "ssh:192.0.2.10", "sw-acces-02"); err != nil {
		t.Fatal(err)
	}
	if s := b.texte(`SELECT nom_lu || '|' || IFNULL(nom_choisi, 'NULL') FROM connexions_declarees WHERE adresse = '192.0.2.10'`); s != "sw-acces-02|NULL" {
		t.Fatalf("ssh : %q", s)
	}
	for _, nom := range []string{"<img src=x>", "a\"b", strings.Repeat("a", 64), "", "-sw"} {
		if err := NoterNomLu(ctx, b.d, 1, "console:console1", nom); !errors.Is(err, ErrNom) {
			t.Errorf("nom lu %q : %v", nom, err)
		}
	}
	if s := b.texte(`SELECT nom_lu FROM ports_console WHERE boitier_id = 1 AND port_id = 'console1'`); s != "sw-coeur-02" {
		t.Fatalf("nom lu écrasé : %q", s)
	}
}

// TestNomLuNeDeclarePas: recording a read name on an undeclared (or
// removed) address adds nothing: only an address added by hand is
// declared.
func TestNomLuNeDeclarePas(t *testing.T) {
	b := nouveauBanc(t)
	ctx := fr()
	avant, err := Declarees(ctx, b.d, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"ssh:192.0.2.99", "ssh:192.0.2.20", "telnet:192.0.2.10", "console:console9"} {
		if err := NoterNomLu(ctx, b.d, 1, v, "sw-pirate"); err != nil {
			t.Fatalf("%s : %v", v, err)
		}
	}
	apres, err := Declarees(ctx, b.d, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(avant, apres) || !slices.Equal(apres, []string{"ssh:192.0.2.10", "telnet:192.0.2.11"}) {
		t.Fatalf("déclarées %v → %v", avant, apres)
	}
	if n := b.texte(`SELECT COUNT(*) FROM connexions_declarees`); n != "4" {
		t.Fatalf("%s lignes", n)
	}
	if n := b.texte(`SELECT COUNT(*) FROM connexions_declarees WHERE nom_lu = 'sw-pirate'`); n != "0" {
		t.Fatalf("nom posé sur une adresse non déclarée ou retirée : %s", n)
	}
}

// TestAjouterSSHEleve: declaring an SSH address takes adresses.gerer or
// the SSH right, under an elevated session (the vault can send a secret
// there, M1 of the v1 audit); any address the box reaches
// (agentproto.AdresseJoignable: private or public, IPv4 or IPv6), port 1 to 65535,
// once; logged. A technician of the site without the SSH right is
// refused, even elevated.
func TestAjouterSSHEleve(t *testing.T) {
	b := nouveauBanc(t)
	form := url.Values{"adresse": {" 10.20.30.40 "}, "port": {"2222"}}
	if w := b.poster(bruno.ID, false, "/devices/1/connections/ssh", form); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if w := b.poster(lea.ID, true, "/devices/1/connections/ssh", form); w.Code != http.StatusForbidden {
		t.Fatalf("technicienne élevée : %d", w.Code)
	}
	if _, err := AjouterSSH(fr(), b.d, lea, 1, netip.MustParseAddr("10.20.30.40"), 22); !errors.Is(err, ErrInterdit) {
		t.Fatalf("technicienne : %v", err)
	}
	if n := b.texte(`SELECT COUNT(*) FROM connexions_declarees WHERE adresse = '10.20.30.40'`); n != "0" {
		t.Fatalf("déclarée sans élévation : %s", n)
	}
	w := b.poster(bruno.ID, true, "/devices/1/connections/ssh", form)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices/1" {
		t.Fatalf("élevée : %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	if s := b.texte(`SELECT type || '|' || port || '|' || ajoutee_par || '|' || (ajoutee_le > 0) FROM connexions_declarees WHERE adresse = '10.20.30.40'`); s != "ssh|2222|1|1" {
		t.Fatalf("ligne : %q", s)
	}
	if s := b.texte(`SELECT acteur || '|' || boitier_id || '|' || detail FROM journal WHERE action = 'connexions.audit.added'`); s != "Bruno|1|ssh:10.20.30.40 2222" {
		t.Fatalf("journal : %q", s)
	}
	if d, _ := Declarees(fr(), b.d, 1); !slices.Contains(d, "ssh:10.20.30.40") {
		t.Fatalf("non déclarée : %v", d)
	}
	if w := b.poster(bruno.ID, true, "/devices/1/connections/ssh", url.Values{"adresse": {"10.20.30.41"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("port par défaut : %d", w.Code)
	}
	if p := b.texte(`SELECT port FROM connexions_declarees WHERE adresse = '10.20.30.41'`); p != "22" {
		t.Fatalf("port %s", p)
	}

	ctx := fr()
	if _, err := AjouterSSH(ctx, b.d, bruno, 1, netip.MustParseAddr("10.20.30.40"), 2222); !errors.Is(err, ErrDejaDeclaree) {
		t.Fatalf("doublon : %v", err)
	}
	for _, a := range []string{"127.0.0.1", "0.0.0.0", "224.0.0.1", "169.254.10.1", "::ffff:10.0.0.1", "::1", "fe80::1", "64:ff9b::7f00:1"} {
		if _, err := AjouterSSH(ctx, b.d, bruno, 1, netip.MustParseAddr(a), 22); !errors.Is(err, ErrAdresse) {
			t.Errorf("adresse %s : %v", a, err)
		}
	}
	// Public IPv4 and IPv6: the box's routing decides, as for the Web tab.
	for _, a := range []string{"74.95.233.166", "100.64.0.1", "fd00::1", "2001:db8::1"} {
		if _, err := AjouterSSH(ctx, b.d, bruno, 1, netip.MustParseAddr(a), 22); err != nil {
			t.Errorf("adresse %s : %v", a, err)
		}
	}
	if d, _ := Declarees(fr(), b.d, 1); !slices.Contains(d, "ssh:2001:db8::1") || !slices.Contains(d, "ssh:74.95.233.166") {
		t.Errorf("déclarées : %v", d)
	}
	if a, err := AdresseDeclaree(ctx, b.d, 1, "ssh:2001:db8::1"); err != nil || a.Adresse != netip.MustParseAddr("2001:db8::1") || a.Port != 22 {
		t.Errorf("adresse IPv6 relue : %+v %v", a, err)
	}
	for _, p := range []int{0, -1, 65536} {
		if _, err := AjouterSSH(ctx, b.d, bruno, 1, netip.MustParseAddr("10.0.0.5"), p); !errors.Is(err, ErrAdresse) {
			t.Errorf("port %d : %v", p, err)
		}
	}
	for _, f := range []url.Values{{"adresse": {"sw-acces-01"}}, {"adresse": {"10.0.0.5"}, "port": {"ssh"}}, {"adresse": {"127.0.0.1"}}} {
		if w := b.poster(bruno.ID, true, "/devices/1/connections/ssh", f); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v : %d", f, w.Code)
		}
	}
	if w := b.poster(bruno.ID, true, "/devices/1/connections/ssh", url.Values{"adresse": {"8.8.8.8"}}); w.Code != http.StatusSeeOther {
		t.Errorf("adresse publique : %d", w.Code)
	}
}

// TestRetirerGardeLaLigne: removing an address sets retiree_le, under
// elevation; the row stays, the address is no longer listed nor declared
// and can be declared again. A console is not removed.
func TestRetirerGardeLaLigne(t *testing.T) {
	b := nouveauBanc(t)
	if w := b.poster(bruno.ID, false, "/devices/1/connections/ssh:192.0.2.10/retire", url.Values{}); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	// Removing is reserved for the admin (M1).
	if w := b.poster(lea.ID, true, "/devices/1/connections/ssh:192.0.2.10/retire", url.Values{}); w.Code != http.StatusForbidden {
		t.Fatalf("technicienne élevée : %d", w.Code)
	}
	if w := b.poster(bruno.ID, true, "/devices/1/connections/ssh:192.0.2.10/retire", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("élevée : %d %s", w.Code, w.Body)
	}
	if s := b.texte(`SELECT COUNT(*) || '|' || (MAX(retiree_le) > 0) || '|' || nom_lu FROM connexions_declarees WHERE adresse = '192.0.2.10'`); s != "1|1|sw-acces-01" {
		t.Fatalf("ligne : %q", s)
	}
	ctx := fr()
	l, _ := Liste(ctx, b.d, 1)
	if slices.ContainsFunc(l, func(c Connexion) bool { return c.Valeur == "ssh:192.0.2.10" }) {
		t.Fatalf("retirée listée : %+v", l)
	}
	if d, _ := Declarees(ctx, b.d, 1); slices.Contains(d, "ssh:192.0.2.10") {
		t.Fatalf("retirée déclarée : %v", d)
	}
	if s := b.texte(`SELECT acteur || '|' || detail FROM journal WHERE action = 'connexions.audit.retired'`); s != "Bruno|ssh:192.0.2.10" {
		t.Fatalf("journal : %q", s)
	}
	if err := Retirer(ctx, b.d, bruno, 1, "ssh:192.0.2.10"); !errors.Is(err, ErrInconnue) {
		t.Fatalf("deux fois : %v", err)
	}
	if err := Retirer(ctx, b.d, bruno, 1, "console:console1"); !errors.Is(err, ErrInconnue) {
		t.Fatalf("console : %v", err)
	}
	if _, err := AjouterSSH(ctx, b.d, bruno, 1, netip.MustParseAddr("10.0.0.10"), 22); err != nil {
		t.Fatal(err)
	}
	if err := Retirer(ctx, b.d, bruno, 1, "ssh:10.0.0.10"); err != nil {
		t.Fatal(err)
	}
	if _, err := AjouterSSH(ctx, b.d, bruno, 1, netip.MustParseAddr("10.0.0.10"), 22); err != nil {
		t.Fatalf("redéclarée : %v", err)
	}
}

// TestAutreSiteRefuse: a technician of another site neither sees nor
// touches the box's connections (404); the technician of the site
// renames.
func TestAutreSiteRefuse(t *testing.T) {
	b := nouveauBanc(t)
	ctx := fr()
	if err := Renommer(ctx, b.d, marc, 1, "console:console1", "x"); !errors.Is(err, ErrInconnue) {
		t.Fatalf("Renommer : %v", err)
	}
	if err := RevenirAuNomLu(ctx, b.d, marc, 1, "console:console1"); !errors.Is(err, ErrInconnue) {
		t.Fatalf("RevenirAuNomLu : %v", err)
	}
	if _, err := AjouterSSH(ctx, b.d, marc, 1, netip.MustParseAddr("10.0.0.5"), 22); !errors.Is(err, ErrInconnue) {
		t.Fatalf("AjouterSSH : %v", err)
	}
	if err := Retirer(ctx, b.d, marc, 1, "ssh:192.0.2.10"); !errors.Is(err, ErrInconnue) {
		t.Fatalf("Retirer : %v", err)
	}
	for _, c := range []string{"/devices/1/connections/console:console1/name", "/devices/1/connections/console:console1/name/reset",
		"/devices/1/connections/ssh", "/devices/1/connections/ssh:192.0.2.10/retire"} {
		if w := b.poster(marc.ID, true, c, url.Values{"nom": {"x"}, "adresse": {"10.0.0.5"}}); w.Code != http.StatusNotFound {
			t.Errorf("%s : %d", c, w.Code)
		}
	}
	if n := b.texte(`SELECT COUNT(*) FROM journal`); n != "0" {
		t.Fatalf("journal : %s", n)
	}
	// A box without a site: admin only, invisible to the others (I2).
	b.d.DB.Exec(`UPDATE boitiers SET site_id = NULL WHERE id = 1`)
	if err := Renommer(ctx, b.d, lea, 1, "console:console1", "x"); !errors.Is(err, ErrInconnue) {
		t.Fatalf("sans site, technicienne : %v", err)
	}
	if w := b.poster(lea.ID, false, "/devices/1/connections/console:console1/name", url.Values{"nom": {"x"}}); w.Code != http.StatusNotFound {
		t.Fatalf("sans site, page : %d", w.Code)
	}
	if err := Renommer(ctx, b.d, bruno, 1, "console:console1", "x"); err != nil {
		t.Fatalf("admin : %v", err)
	}
	// Revoked: nothing any more.
	b.d.DB.Exec(`UPDATE boitiers SET revoque_le = 1 WHERE id = 1`)
	if err := Renommer(ctx, b.d, bruno, 1, "console:console1", "y"); !errors.Is(err, ErrInconnue) {
		t.Fatalf("révoqué : %v", err)
	}
	if d, err := Declarees(ctx, b.d, 1); err != nil || len(d) != 0 {
		t.Fatalf("révoqué, déclarées : %v %v", d, err)
	}
}

// TestRenommerPage: rename and revert to the read name through the
// routes, without elevation, for the technician of the site.
func TestRenommerPage(t *testing.T) {
	b := nouveauBanc(t)
	if w := b.poster(lea.ID, false, "/devices/1/connections/console:console2/name", url.Values{"nom": {"Étage 2"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("renommer : %d %s", w.Code, w.Body)
	}
	if s := b.texte(`SELECT nom_choisi FROM ports_console WHERE boitier_id = 1 AND port_id = 'console2'`); s != "Étage 2" {
		t.Fatalf("nom choisi %q", s)
	}
	if w := b.poster(lea.ID, false, "/devices/1/connections/console:console2/name", url.Values{"nom": {""}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("nom vide : %d", w.Code)
	}
	if w := b.poster(lea.ID, false, "/devices/1/connections/console:console2/name/reset", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("revenir : %d", w.Code)
	}
	if s := b.texte(`SELECT IFNULL(nom_choisi, 'NULL') FROM ports_console WHERE boitier_id = 1 AND port_id = 'console2'`); s != "NULL" {
		t.Fatalf("nom choisi %q", s)
	}
	if w := b.poster(lea.ID, false, "/devices/1/connections/console:console9/name", url.Values{"nom": {"x"}}); w.Code != http.StatusNotFound {
		t.Fatalf("inconnue : %d", w.Code)
	}
}

// TestRenommerDepuisLeTerminal: renamed from the Terminal tab
// (retour=terminal), we come back to the same connection; any other
// retour value leads to the sheet.
func TestRenommerDepuisLeTerminal(t *testing.T) {
	b := nouveauBanc(t)
	w := b.poster(lea.ID, false, "/devices/1/connections/console:console2/name", url.Values{"nom": {"sw-2"}, "retour": {"terminal"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices/1/terminal?c=console2" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
	w = b.poster(lea.ID, false, "/devices/1/connections/console:console2/name/reset", url.Values{"retour": {"terminal"}})
	if w.Header().Get("Location") != "/devices/1/terminal?c=console2" {
		t.Fatalf("revenir : %q", w.Header().Get("Location"))
	}
	w = b.poster(lea.ID, false, "/devices/1/connections/console:console2/name", url.Values{"nom": {"sw-2"}, "retour": {"//exemple.test"}})
	if w.Header().Get("Location") != "/devices/1" {
		t.Fatalf("retour inconnu : %q", w.Header().Get("Location"))
	}
}

// TestAdresseRefuseeReaffichee: a refused SSH address redisplays the box's
// sheet (AfficherFiche, set by the boitiers package) with the input and
// the error, instead of a bare error page.
func TestAdresseRefuseeReaffichee(t *testing.T) {
	b := nouveauBanc(t)
	type appel struct {
		id      int64
		code    int
		message string
		saisie  map[string]string
	}
	var vus []appel
	avant := AfficherFiche
	AfficherFiche = func(w http.ResponseWriter, r *http.Request, id int64, code int, message string, saisie map[string]string) {
		vus = append(vus, appel{id, code, message, saisie})
		w.WriteHeader(code)
	}
	t.Cleanup(func() { AfficherFiche = avant })
	for _, f := range []url.Values{{"adresse": {"sw-acces-01"}, "port": {"22"}}, {"adresse": {"10.0.0.5"}, "port": {"ssh"}}, {"adresse": {"127.0.0.1"}, "port": {"22"}}} {
		if w := b.poster(bruno.ID, true, "/devices/1/connections/ssh", f); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v : %d", f, w.Code)
		}
	}
	// A technician gets the rights refusal, not the input error (M1).
	if w := b.poster(lea.ID, true, "/devices/1/connections/ssh", url.Values{"adresse": {"sw-acces-01"}}); w.Code != http.StatusForbidden {
		t.Errorf("technicienne, saisie illisible : %d", w.Code)
	}
	if len(vus) != 3 {
		t.Fatalf("%d réaffichages", len(vus))
	}
	if a := vus[0]; a.id != 1 || a.saisie["adresse"] != "sw-acces-01" || a.saisie["port"] != "22" || a.message == "" {
		t.Fatalf("réaffichage : %+v", a)
	}
	if a := vus[1]; a.saisie["port"] != "ssh" {
		t.Fatalf("port saisi : %+v", a)
	}
}

// sansSSH: rights of the shipped technician, minus SSH (ssh.declare).
func sansSSH() map[string]bool {
	m := droits.Technicien()
	delete(m, droits.SSHDeclare)
	return m
}

// The SSH right (ssh.declare) opens the declaration of an SSH address to
// a technician of the site, under elevation; removing it and accepting a
// changed host key require adresses.gerer.
func TestAjouterSSHAvecLeDroit(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (2, 'ssh.declare', 2)`); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"adresse": {"10.20.30.41"}, "port": {"22"}}
	if w := b.poster(lea.ID, false, "/devices/1/connections/ssh", form); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if w := b.poster(lea.ID, true, "/devices/1/connections/ssh", form); w.Code != http.StatusSeeOther {
		t.Fatalf("technicienne élevée, avec le droit : %d", w.Code)
	}
	if w := b.poster(lea.ID, true, "/devices/2/connections/ssh", form); w.Code == http.StatusSeeOther {
		t.Fatalf("boîtier d'un autre site : %d", w.Code)
	}
	libre := &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
	if err := Retirer(fr(), b.d, libre, 1, "ssh:10.20.30.41"); !errors.Is(err, ErrInterdit) {
		t.Fatalf("retrait sans adresses.gerer : %v", err)
	}
}
