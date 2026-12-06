package majagent

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/signature"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Utilisateurs d'essai : Bruno (admin), Léa (technicienne de tous les
// sites).
var (
	admin = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	lea   = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
)

// phraseEssai chiffre une clé d'avant la clé maîtresse (kdf argon2id).
const phraseEssai = "phrase de passe du hub"

// banc tient un hub d'essai : boîtiers 4 à 12 (arm64, agent 0.5.0), 13
// (armhf, connue seulement par l'appairage), 14 (agent 0.4.0, sans mise à
// jour par le hub), 15 (révoqué). L'heure du service est celle du banc.
type banc struct {
	t       *testing.T
	d       *app.Deps
	s       *service
	h       http.Handler
	agents  *apptest.FauxAgents
	cookies map[int64]*http.Cookie
	heure   time.Time
	cle     string // clé publique de publication, base64
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	reqs := []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@exemple.fr', 'Bruno', 'admin', 1, 'x', 0),
			(2, 'lea@exemple.fr', 'Léa', 'technicien', 1, 'x', 0)`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0)`,
	}
	for id := 4; id <= 12; id++ {
		n := strconv.Itoa(id)
		reqs = append(reqs, `INSERT INTO boitiers (id, nom, site_id, version_agent, arch, jeton_hash) VALUES
			(`+n+`, 'Relais-`+n+`', `+strconv.Itoa(1+id%2)+`, '0.5.0', 'arm64', '`+store.HashJeton("jeton-"+n)+`')`)
	}
	reqs = append(reqs,
		`INSERT INTO boitiers (id, nom, site_id, version_agent, jeton_hash) VALUES (13, 'Relais-13', 1, '0.5.0', '`+store.HashJeton("jeton-13")+`')`,
		`INSERT INTO journal (quand, acteur, boitier_id, action, detail) VALUES (1, 'Relais-13', 13, 'gateway.audit.paired', 'relais-13 armv7 0.5.0')`,
		`INSERT INTO boitiers (id, nom, site_id, version_agent, arch, jeton_hash) VALUES (14, 'Relais-14', 1, '0.4.0', 'arm64', '`+store.HashJeton("jeton-14")+`')`,
		`INSERT INTO boitiers (id, nom, site_id, version_agent, arch, jeton_hash, revoque_le) VALUES (15, 'Relais-15', 1, '0.5.0', 'arm64', '`+store.HashJeton("jeton-15")+`', 1)`,
	)
	for _, q := range reqs {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	b := &banc{t: t, d: d, agents: d.Agents.(*apptest.FauxAgents), cookies: map[int64]*http.Cookie{},
		heure: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}
	b.s = demarrer(d)
	b.s.maintenant = func() time.Time { return b.heure }
	mux := http.NewServeMux()
	reglages.Register(mux, d)
	Register(mux, d)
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

// creerCle crée la clé de publication du hub, scellée par la clé
// maîtresse comme le fait la page des clés.
func (b *banc) creerCle() {
	b.t.Helper()
	c, err := publication.CreerCle(context.Background(), b.d, admin)
	if err != nil {
		b.t.Fatal(err)
	}
	b.cle = c.Publique
}

// creerClePhrase crée une clé du hub chiffrée par phraseEssai, comme
// avant la clé maîtresse.
func (b *banc) creerClePhrase() {
	b.t.Helper()
	pub, priv, err := signature.Generer()
	if err != nil {
		b.t.Fatal(err)
	}
	blob, kdf, err := signature.Chiffrer(priv, phraseEssai)
	if err != nil {
		b.t.Fatal(err)
	}
	b.insererCle(pub, blob, kdf)
}

func (b *banc) insererCle(pub []byte, blob []byte, kdf string) {
	b.t.Helper()
	b.cle = base64.StdEncoding.EncodeToString(pub)
	if _, err := b.d.DB.Exec(`INSERT INTO cles_publication (id, publique, privee, kdf, cree_par, cree_le) VALUES (?, ?, ?, ?, 1, 0)`,
		signature.ID(pub), b.cle, blob, kdf); err != nil {
		b.t.Fatal(err)
	}
}

// fauxDeb rend une archive ar qui commence comme un paquet Debian.
func fauxDeb(version, arch string) []byte {
	var buf bytes.Buffer
	buf.WriteString("!<arch>\n")
	entete := func(nom string, taille int) {
		buf.WriteString(rembourrer(nom, 16) + rembourrer("0", 12) + rembourrer("0", 6) + rembourrer("0", 6) +
			rembourrer("100644", 8) + rembourrer(strconv.Itoa(taille), 10) + "`\n")
	}
	entete("debian-binary", 4)
	buf.WriteString("2.0\n")
	corps := "relais-agent " + version + " " + arch + "\n"
	entete("data.tar.xz", len(corps))
	buf.WriteString(corps)
	if len(corps)%2 == 1 {
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

func rembourrer(s string, n int) string { return s + strings.Repeat(" ", n-len(s)) }

// paquet ajoute un paquet téléversé.
func (b *banc) paquet(version, arch string) Paquet {
	b.t.Helper()
	p, err := ajouterPaquet(context.Background(), b.d, admin, version, arch, OrigineTeleverse, fauxDeb(version, arch))
	if err != nil {
		b.t.Fatal(err)
	}
	return p
}

// pret rend un hub avec la clé, la version 0.5.1 (arm64, armhf) signée.
func pret(t *testing.T) *banc {
	b := nouveauBanc(t)
	b.creerCle()
	b.paquet("0.5.1", "arm64")
	b.paquet("0.5.1", "armhf")
	if err := signerVersion(context.Background(), b.d, admin, "0.5.1", "", nil); err != nil {
		t.Fatal(err)
	}
	return b
}

// connecter met en ligne les boîtiers ids.
func (b *banc) connecter(ids ...int64) {
	for _, id := range ids {
		b.agents.Connecter(id)
	}
}

// avancer fait passer le temps de dt puis fait avancer les déploiements.
func (b *banc) avancer(dt time.Duration) {
	b.heure = b.heure.Add(dt)
	b.s.avancer(context.Background())
}

// envois rend, par boîtier, les demandes maj.agent envoyées.
func (b *banc) envois() map[int64][]agentproto.MajAgent {
	b.t.Helper()
	m := map[int64][]agentproto.MajAgent{}
	for _, e := range b.agents.Envois() {
		if e.Message.Type != agentproto.TMajAgent {
			continue
		}
		var v agentproto.MajAgent
		if err := e.Message.Lire(&v); err != nil {
			b.t.Fatal(err)
		}
		m[e.BoitierID] = append(m[e.BoitierID], v)
	}
	return m
}

// etat simule un maj.etat du boîtier pour sa dernière demande.
func (b *banc) etat(boitierID int64, etat, version, raison string) {
	b.t.Helper()
	l := b.envois()[boitierID]
	if len(l) == 0 {
		b.t.Fatalf("boîtier %d : aucune demande reçue", boitierID)
	}
	m, err := agentproto.Nouveau(agentproto.TMajEtat, agentproto.MajEtat{ID: l[len(l)-1].ID, Etat: etat, Version: version, Raison: raison})
	if err != nil {
		b.t.Fatal(err)
	}
	b.agents.Recevoir(boitierID, m)
}

func (b *banc) compter(q string, args ...any) int {
	b.t.Helper()
	var n int
	if err := b.d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		b.t.Fatal(err)
	}
	return n
}

// eleve rend un jeton d'élévation pour la session de u.
func (b *banc) eleve(u *app.Utilisateur) string {
	b.t.Helper()
	c := b.cookies[u.ID]
	jeton := "elevation-" + c.Value
	b.d.DB.Exec(`INSERT OR IGNORE INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix())
	return jeton
}

// envoyer passe une requête de u ; un formulaire non nil est posté avec
// le jeton d'élévation de u si eleve.
func (b *banc) envoyer(u *app.Utilisateur, methode, chemin string, f url.Values, eleve bool) *httptest.ResponseRecorder {
	b.t.Helper()
	var r *http.Request
	if f != nil {
		if eleve {
			f.Set("elevation", b.eleve(u))
		}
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

// telecharger demande un paquet avec le jeton d'agent.
func (b *banc) telecharger(jeton string, id int64) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/agent/v1/updates/"+strconv.FormatInt(id, 10), nil)
	if jeton != "" {
		r.Header.Set("Authorization", "Bearer "+jeton)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /agent/v1/updates/{id}", HandlerTelechargement(b.d))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}
