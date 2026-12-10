package publication

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/signature"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Test users: Bruno (admin), Léa (technician of all sites).
var (
	admin = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	lea   = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
)

// phraseEssai encrypts a key from before the master key (kdf argon2id).
const phraseEssai = "phrase de passe du hub"

// banc holds a test hub: boxes 4 (Clinique Nord, agent 0.5.0), 5 (Cabinet
// Est, 0.5.0) and 6 (Clinique Nord, 0.4.0, without scripts), an imported
// script (id 10, "diagnostic" 1.2.0).
type banc struct {
	t       *testing.T
	d       *app.Deps
	h       http.Handler
	agents  *apptest.FauxAgents
	cookies map[int64]*http.Cookie
	zip     []byte
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@exemple.fr', 'Bruno', 'admin', 1, 'x', 0),
			(2, 'lea@exemple.fr', 'Léa', 'technicien', 1, 'x', 0)`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0)`,
		`INSERT INTO boitiers (id, nom, site_id, version_agent, jeton_hash) VALUES
			(4, 'Relais-04', 1, '0.5.0', '` + store.HashJeton("jeton-04") + `'),
			(5, 'Relais-05', 2, '0.5.0', '` + store.HashJeton("jeton-05") + `'),
			(6, 'Relais-06', 1, '0.4.0', '` + store.HashJeton("jeton-06") + `')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &banc{t: t, d: d, agents: d.Agents.(*apptest.FauxAgents), cookies: map[int64]*http.Cookie{}}
	b.zip = archiveScript(t, "diagnostic", "1.2.0")
	b.ajouterScript(10, "diagnostic", "1.2.0", b.zip)
	mux := http.NewServeMux()
	Register(mux, d)
	// The Sources et signature page is served by the sources package; here,
	// the Signature card alone.
	mux.HandleFunc("GET /settings/sources", auth.Admin(func(w http.ResponseWriter, r *http.Request) { afficherCles(w, r, d, http.StatusOK, "", nil) }))
	b.h = auth.Middleware(d, mux)
	for _, u := range []*app.Utilisateur{admin, lea} {
		jeton := "session-" + strconv.FormatInt(u.ID, 10)
		if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
			store.HashJeton(jeton), u.ID, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
		b.cookies[u.ID] = &http.Cookie{Name: "relais_session", Value: jeton}
	}
	return b
}

// archiveScript returns a minimal script zip.
func archiveScript(t *testing.T, slug, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for nom, contenu := range map[string]string{
		slug + "/relais.yaml": "nom: " + slug + "\nversion: " + version + "\npublic: technicien\nexecutable: run.sh\n",
		slug + "/run.sh":      "#!/bin/sh\necho ok\n",
	} {
		w, err := z.Create(nom)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, contenu)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// ajouterScript inserts a script and its encrypted archive, like
// scripts.Importer.
func (b *banc) ajouterScript(id int64, slug, version string, z []byte) {
	b.t.Helper()
	chemin := filepath.Join("scripts", strconv.FormatInt(id, 10)+".zip.rlv")
	if err := os.MkdirAll(filepath.Join(b.d.Cfg.Donnees, "scripts"), 0o700); err != nil {
		b.t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(b.d.Cfg.Donnees, chemin))
	if err != nil {
		b.t.Fatal(err)
	}
	w, err := b.d.Cles.Ecrivain(f)
	if err != nil {
		b.t.Fatal(err)
	}
	w.Write(z)
	w.Close()
	f.Close()
	if _, err := b.d.DB.Exec(`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, chemin, etat, importe_par, importe_le)
		VALUES (?, ?, ?, ?, 'technicien', '', '', ?, 'brouillon', 1, 0)`, id, slug, slug, version, chemin); err != nil {
		b.t.Fatal(err)
	}
}

// eleve returns an elevation token for u's session.
func (b *banc) eleve(u *app.Utilisateur) string {
	b.t.Helper()
	c := b.cookies[u.ID]
	jeton := "elevation-" + c.Value
	b.d.DB.Exec(`INSERT OR IGNORE INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix())
	return jeton
}

// envoyer passes a request from u; a non-nil form is posted with u's
// elevation token.
func (b *banc) envoyer(u *app.Utilisateur, methode, chemin string, f url.Values) *httptest.ResponseRecorder {
	b.t.Helper()
	var r *http.Request
	if f != nil {
		f.Set("elevation", b.eleve(u))
		r = httptest.NewRequest(methode, chemin, strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(methode, chemin, nil)
	}
	r.Header.Set("Accept", "text/html")
	r.Header.Set("Accept-Language", "fr")
	r.AddCookie(b.cookies[u.ID])
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	return w
}

func (b *banc) compter(q string, args ...any) int {
	b.t.Helper()
	var n int
	if err := b.d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		b.t.Fatal(err)
	}
	return n
}

// creerCleHub creates the hub's publishing key through the page.
func (b *banc) creerCleHub() Cle {
	b.t.Helper()
	w := b.envoyer(admin, "POST", "/settings/signing/create", url.Values{})
	if w.Code != http.StatusSeeOther {
		b.t.Fatalf("création de la clé : code %d\n%s", w.Code, w.Body)
	}
	c, err := CleActive(context.Background(), b.d)
	if err != nil {
		b.t.Fatal(err)
	}
	return c
}

// creerClePhrase inserts a hub key encrypted by phraseEssai, as before
// the master key, and returns its private key.
func (b *banc) creerClePhrase() (Cle, ed25519.PrivateKey) {
	b.t.Helper()
	pub, priv, err := signature.Generer()
	if err != nil {
		b.t.Fatal(err)
	}
	blob, kdf, err := signature.Chiffrer(priv, phraseEssai)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.d.DB.Exec(`INSERT INTO cles_publication (id, publique, privee, kdf, cree_par, cree_le) VALUES (?, ?, ?, ?, 1, ?)`,
		signature.ID(pub), base64.StdEncoding.EncodeToString(pub), blob, kdf, time.Now().Unix()); err != nil {
		b.t.Fatal(err)
	}
	c, err := CleActive(context.Background(), b.d)
	if err != nil || !c.Phrase {
		b.t.Fatalf("clé à phrase : %+v, %v", c, err)
	}
	return c, priv
}

// privee opens the hub's key id through the master key.
func (b *banc) privee(id string) ed25519.PrivateKey {
	b.t.Helper()
	var blob []byte
	var kdf string
	b.d.DB.QueryRow(`SELECT privee, kdf FROM cles_publication WHERE id = ?`, id).Scan(&blob, &kdf)
	if kdf != kdfMaitre {
		b.t.Fatalf("clé %s : kdf %q", id, kdf)
	}
	priv, err := ouvrirCle(b.d, id, blob)
	if err != nil {
		b.t.Fatalf("clé %s illisible : %v", id, err)
	}
	if _, err := ouvrirCle(b.d, "0123456789abcdef", blob); err == nil {
		b.t.Errorf("clé %s ouverte sous un autre id", id)
	}
	return priv
}

// cleHorsLigne draws a "relais-sign" key: id, public, private.
func cleHorsLigne(t *testing.T) (string, string, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := signature.Generer()
	if err != nil {
		t.Fatal(err)
	}
	return signature.ID(pub), base64.StdEncoding.EncodeToString(pub), priv
}

// messages returns the messages of type typ sent to the box.
func (b *banc) messages(boitierID int64, typ string) []agentproto.Message {
	var ms []agentproto.Message
	for _, e := range b.agents.Envois() {
		if e.BoitierID == boitierID && e.Message.Type == typ {
			ms = append(ms, e.Message)
		}
	}
	return ms
}

// liste returns the last list of scripts sent to the box.
func (b *banc) liste(boitierID int64) (agentproto.Scripts, bool) {
	b.t.Helper()
	ms := b.messages(boitierID, agentproto.TScripts)
	if len(ms) == 0 {
		return agentproto.Scripts{}, false
	}
	var s agentproto.Scripts
	if err := ms[len(ms)-1].Lire(&s); err != nil {
		b.t.Fatal(err)
	}
	return s, true
}

func (b *banc) recevoir(boitierID int64, typ string, v any) {
	b.t.Helper()
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		b.t.Fatal(err)
	}
	b.agents.Recevoir(boitierID, m)
}

// envoyerSansElevation posts an admin form without an elevation token.
func envoyerSansElevation(b *banc, chemin string, f url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", chemin, strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "text/html")
	r.AddCookie(b.cookies[admin.ID])
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	return w
}
