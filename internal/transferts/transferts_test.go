package transferts_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/transferts"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

var (
	bruno = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	lea   = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
)

const (
	jeton04 = "jeton-du-boitier-quatre"
	jeton02 = "jeton-du-boitier-deux"
)

// banc prépare un hub : Bruno (admin), Léa (technicienne du site 1) ;
// Relais-04 sur Clinique Nord (1), Relais-02 sur Cabinet Est (2), tous
// deux en ligne ; le routeur des agents sert /agent/v1/files/{id}.
func banc(t *testing.T) (*app.Deps, *apptest.FauxAgents, http.Handler) {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@example.test', 'Bruno', 'admin', 1, 'x', 0), (2, 'lea@example.test', 'Léa', 'technicien', 0, 'x', 0)`, nil},
		{`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0)`, nil},
		{`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (2, 1)`, nil},
		{`INSERT INTO boitiers (id, nom, site_id, jeton_hash, cree_le) VALUES (4, 'Relais-04', 1, ?, 0), (2, 'Relais-02', 2, ?, 0)`,
			[]any{store.HashJeton(jeton04), store.HashJeton(jeton02)}},
	} {
		if _, err := d.DB.Exec(q.q, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Connecter(4)
	fa.Connecter(2)
	transferts.Brancher(d)
	mux := http.NewServeMux()
	mux.Handle("GET /agent/v1/files/{id}", transferts.Handler(d))
	return d, fa, mux
}

// fichier ajoute un fichier à la bibliothèque et rend son identifiant.
func fichier(t *testing.T, d *app.Deps, nom string, contenu io.Reader) int64 {
	t.Helper()
	dossier, err := bibliotheque.CreerDossier(context.Background(), d, nil, "Cisco-"+nom)
	if err != nil {
		t.Fatal(err)
	}
	id, err := bibliotheque.AjouterFichier(context.Background(), d, dossier, nom, contenu, 1)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func aleatoire(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func telecharger(h http.Handler, id int64, jeton, plage string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/agent/v1/files/"+strconv.FormatInt(id, 10), nil)
	r.Header.Set("Authorization", "Bearer "+jeton)
	if plage != "" {
		r.Header.Set("Range", plage)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func preparer(t *testing.T, d *app.Deps, u *app.Utilisateur, boitier, fichier int64) int64 {
	t.Helper()
	id, err := transferts.Preparer(context.Background(), d, u, boitier, fichier, 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestTelechargementSansPreparation : un boîtier authentifié ne télécharge
// rien sans préparation ; un jeton inconnu est refusé.
func TestTelechargementSansPreparation(t *testing.T) {
	d, _, h := banc(t)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 4096)))
	if w := telecharger(h, id, jeton04, ""); w.Code != http.StatusNotFound {
		t.Errorf("sans préparation : %d", w.Code)
	}
	preparer(t, d, bruno, 4, id)
	if w := telecharger(h, id, "jeton-inconnu", ""); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "revoque") {
		t.Errorf("jeton inconnu : %d %q", w.Code, w.Body.String())
	}
	if w := telecharger(h, 999, jeton04, ""); w.Code != http.StatusNotFound {
		t.Errorf("fichier inconnu : %d", w.Code)
	}
	if _, err := d.DB.Exec(`UPDATE boitiers SET revoque_le = 1 WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	w := telecharger(h, id, jeton04, "")
	if w.Code != http.StatusUnauthorized || w.Header().Get("Content-Type") != "application/json" ||
		strings.TrimSpace(w.Body.String()) != `{"erreur":"revoque"}` {
		t.Errorf("boîtier révoqué : %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
}

// TestTelechargementAutreBoitier : la préparation d'un boîtier ne vaut pas
// pour un autre.
func TestTelechargementAutreBoitier(t *testing.T) {
	d, _, h := banc(t)
	contenu := aleatoire(t, 10000)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(contenu))
	preparer(t, d, bruno, 4, id)
	if w := telecharger(h, id, jeton02, ""); w.Code != http.StatusNotFound {
		t.Errorf("autre boîtier : %d", w.Code)
	}
	w := telecharger(h, id, jeton04, "")
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), contenu) {
		t.Fatalf("boîtier préparé : %d, %d octets", w.Code, w.Body.Len())
	}
	somme := sha512.Sum512(contenu)
	if w.Header().Get("X-Relais-SHA512") != hex.EncodeToString(somme[:]) || w.Header().Get("X-Relais-MD5") == "" {
		t.Errorf("en-têtes : %v", w.Header())
	}
	if w.Header().Get("Content-Length") != "10000" {
		t.Errorf("Content-Length : %q", w.Header().Get("Content-Length"))
	}
}

// TestTelechargementExpire : une préparation expirée ou annulée ne sert
// plus rien.
func TestTelechargementExpire(t *testing.T) {
	d, _, h := banc(t)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 100)))
	tid := preparer(t, d, bruno, 4, id)
	if _, err := d.DB.Exec(`UPDATE transferts SET jusqua = ? WHERE id = ?`, time.Now().Add(-time.Second).Unix(), tid); err != nil {
		t.Fatal(err)
	}
	if w := telecharger(h, id, jeton04, ""); w.Code != http.StatusNotFound {
		t.Errorf("expirée : %d", w.Code)
	}
	if _, err := d.DB.Exec(`UPDATE transferts SET jusqua = ?, annule_le = 1 WHERE id = ?`, time.Now().Add(time.Hour).Unix(), tid); err != nil {
		t.Fatal(err)
	}
	if w := telecharger(h, id, jeton04, ""); w.Code != http.StatusNotFound {
		t.Errorf("annulée : %d", w.Code)
	}
}

// TestTelechargementReprise : Range: bytes=1000- rend 206 et la suite.
func TestTelechargementReprise(t *testing.T) {
	d, _, h := banc(t)
	contenu := aleatoire(t, 200<<10)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(contenu))
	preparer(t, d, bruno, 4, id)
	w := telecharger(h, id, jeton04, "bytes=1000-")
	if w.Code != http.StatusPartialContent {
		t.Fatalf("reprise : %d", w.Code)
	}
	if !bytes.Equal(w.Body.Bytes(), contenu[1000:]) {
		t.Errorf("suite différente : %d octets", w.Body.Len())
	}
	if cr := w.Header().Get("Content-Range"); cr != "bytes 1000-"+strconv.Itoa(len(contenu)-1)+"/"+strconv.Itoa(len(contenu)) {
		t.Errorf("Content-Range : %q", cr)
	}
	if w.Header().Get("Content-Length") != strconv.Itoa(len(contenu)-1000) {
		t.Errorf("Content-Length : %q", w.Header().Get("Content-Length"))
	}
	if w := telecharger(h, id, jeton04, "bytes="+strconv.Itoa(len(contenu))+"-"); w.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("plage au-delà : %d", w.Code)
	}
}

// compteur est un ResponseWriter qui ne garde rien du corps.
type compteur struct {
	h http.Header
	n int64
	c int
}

func (c *compteur) Header() http.Header         { return c.h }
func (c *compteur) WriteHeader(code int)        { c.c = code }
func (c *compteur) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

type repetition struct {
	bloc  []byte
	reste int
}

func (r *repetition) Read(p []byte) (int, error) {
	if r.reste == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.bloc[:min(len(r.bloc), r.reste, len(p))])
	r.reste -= n
	return n, nil
}

// TestFluxNonCharge : un fichier de 64 Mio est servi sans être chargé en
// mémoire.
func TestFluxNonCharge(t *testing.T) {
	d, _, h := banc(t)
	const taille = 64 << 20
	id := fichier(t, d, "image.bin", &repetition{bloc: aleatoire(t, 64<<10), reste: taille})
	preparer(t, d, bruno, 4, id)
	r := httptest.NewRequest("GET", "/agent/v1/files/"+strconv.FormatInt(id, 10), nil)
	r.Header.Set("Authorization", "Bearer "+jeton04)
	w := &compteur{h: http.Header{}}

	runtime.GC()
	var avant, apres runtime.MemStats
	runtime.ReadMemStats(&avant)
	h.ServeHTTP(w, r)
	runtime.ReadMemStats(&apres)
	if w.n != taille {
		t.Fatalf("%d octets servis (code %d)", w.n, w.c)
	}
	alloue := apres.TotalAlloc - avant.TotalAlloc
	t.Logf("%d Kio alloués pour %d Mio servis", alloue>>10, taille>>20)
	if alloue > 16<<20 {
		t.Errorf("%d Mio alloués pour %d Mio servis", alloue>>20, taille>>20)
	}
}

// TestPreparerTechnicienAutreSite : un technicien ne prépare rien sur un
// boîtier qu'il ne voit pas.
func TestPreparerTechnicienAutreSite(t *testing.T) {
	d, fa, _ := banc(t)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 100)))
	if _, err := transferts.Preparer(context.Background(), d, lea, 2, id, 2*time.Hour); !errors.Is(err, transferts.ErrIntrouvable) {
		t.Errorf("autre site : %v", err)
	}
	if _, err := transferts.Preparer(context.Background(), d, lea, 4, 999, 2*time.Hour); !errors.Is(err, transferts.ErrIntrouvable) {
		t.Errorf("fichier inconnu : %v", err)
	}
	if len(fa.Envois()) != 0 {
		t.Errorf("envois : %v", fa.Envois())
	}
	preparer(t, d, lea, 4, id)
	e := fa.Envois()
	if len(e) != 1 || e[0].BoitierID != 4 || e[0].Message.Type != agentproto.TFichierPreparer {
		t.Fatalf("envois : %+v", e)
	}
	var m agentproto.FichierPreparer
	if err := e[0].Message.Lire(&m); err != nil {
		t.Fatal(err)
	}
	if m.ID != id || m.Nom != "c9200.bin" || m.Taille != 100 || len(m.SHA512) != 128 || len(m.MD5) != 32 {
		t.Errorf("message : %+v", m)
	}
	if j := time.Unix(m.Jusqua, 0); j.Before(time.Now().Add(119*time.Minute)) || j.After(time.Now().Add(121*time.Minute)) {
		t.Errorf("fenêtre : %v", j)
	}
}

// TestPreparerHorsLigne : rien n'est envoyé ni enregistré pour un boîtier
// hors ligne.
func TestPreparerHorsLigne(t *testing.T) {
	d, fa, _ := banc(t)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 100)))
	fa.Deconnecter(2)
	if _, err := transferts.Preparer(context.Background(), d, bruno, 2, id, 2*time.Hour); !errors.Is(err, transferts.ErrHorsLigne) {
		t.Errorf("hors ligne : %v", err)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM transferts`).Scan(&n)
	if n != 0 || len(fa.Envois()) != 0 {
		t.Errorf("%d transferts, %d envois", n, len(fa.Envois()))
	}
}

// TestDejaPresentProlonge : un fichier déjà prêt sur le boîtier n'ouvre
// pas de nouveau transfert : la fenêtre est prolongée.
func TestDejaPresentProlonge(t *testing.T) {
	d, fa, _ := banc(t)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 100)))
	tid := preparer(t, d, bruno, 4, id)
	pret, _ := agentproto.Nouveau(agentproto.TFichierPret, agentproto.FichierPret{ID: id, Nom: "c9200.bin"})
	fa.Recevoir(4, pret)
	tid2, err := transferts.Preparer(context.Background(), d, bruno, 4, id, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if tid2 != tid {
		t.Errorf("nouveau transfert %d au lieu de %d", tid2, tid)
	}
	var jusqua int64
	var pretLe *int64
	if err := d.DB.QueryRow(`SELECT jusqua, pret_le FROM transferts WHERE id = ?`, tid).Scan(&jusqua, &pretLe); err != nil {
		t.Fatal(err)
	}
	if time.Unix(jusqua, 0).Before(time.Now().Add(23 * time.Hour)) {
		t.Errorf("fenêtre non prolongée : %v", time.Unix(jusqua, 0))
	}
	if pretLe == nil {
		t.Error("transfert prolongé plus prêt")
	}
	e := fa.Envois()
	var m agentproto.FichierPreparer
	if len(e) != 2 || e[1].Message.Lire(&m) != nil || m.Jusqua != jusqua {
		t.Errorf("prolongation non transmise : %+v", e)
	}
}

// TestPretEtErreur : fichier.pret et fichier.erreur mettent à jour l'état
// vu par Etat ; un boîtier invisible n'y figure pas.
func TestPretEtErreur(t *testing.T) {
	d, fa, _ := banc(t)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 100)))
	preparer(t, d, bruno, 4, id)
	preparer(t, d, bruno, 2, id)
	etats := func(u *app.Utilisateur) map[int64]transferts.Presence {
		l, err := transferts.Etat(context.Background(), d, id, u)
		if err != nil {
			t.Fatal(err)
		}
		m := map[int64]transferts.Presence{}
		for _, p := range l {
			m[p.BoitierID] = p
		}
		return m
	}
	if m := etats(bruno); m[4].Etat != "en_cours" || m[2].Etat != "en_cours" {
		t.Errorf("en cours : %+v", m)
	}
	pret, _ := agentproto.Nouveau(agentproto.TFichierPret, agentproto.FichierPret{ID: id, Nom: "c9200.bin"})
	fa.Recevoir(4, pret)
	erreur, _ := agentproto.Nouveau(agentproto.TFichierErreur, agentproto.FichierErreur{ID: id, Raison: "place insuffisante"})
	fa.Recevoir(2, erreur)
	m := etats(bruno)
	if m[4].Etat != "pret" || m[4].Jusqua == 0 || m[4].Boitier != "Relais-04" {
		t.Errorf("prêt : %+v", m[4])
	}
	if m[2].Etat != "erreur" || m[2].Erreur != "place insuffisante" {
		t.Errorf("erreur : %+v", m[2])
	}
	if m := etats(lea); len(m) != 1 || m[4].Etat != "pret" {
		t.Errorf("vu par Léa : %+v", m)
	}
	// Un message pour un fichier sans préparation est ignoré.
	autre, _ := agentproto.Nouveau(agentproto.TFichierPret, agentproto.FichierPret{ID: 999})
	fa.Recevoir(4, autre)
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'transfers.audit.ready'`).Scan(&n)
	if n != 1 {
		t.Errorf("%d lignes de journal « prêt »", n)
	}
}

// TestSourceTunnelUsurpee : par le tunnel, un jeton valide venu d'une
// autre adresse que celle du boîtier est refusé et journalisé ; depuis son
// adresse de tunnel, ou par l'URL publique, il est servi.
func TestSourceTunnelUsurpee(t *testing.T) {
	d, _, h := banc(t)
	if _, err := d.DB.Exec(`UPDATE boitiers SET ip_tunnel = '10.77.0.4' WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	id := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 100)))
	preparer(t, d, bruno, 4, id)
	demander := func(source string, viaTunnel bool) int {
		r := httptest.NewRequest("GET", "/agent/v1/files/"+strconv.FormatInt(id, 10), nil)
		r.Header.Set("Authorization", "Bearer "+jeton04)
		r.RemoteAddr = source
		if viaTunnel {
			r = r.WithContext(tunnel.AvecViaTunnel(r.Context()))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := demander("10.77.0.9:40000", true); c != http.StatusUnauthorized {
		t.Errorf("source usurpée : %d", c)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'gateway.audit.tunnel_source_refused' AND boitier_id = 4`).Scan(&n)
	if n != 1 {
		t.Errorf("%d refus au journal", n)
	}
	if c := demander("10.77.0.4:40000", true); c != http.StatusOK {
		t.Errorf("source du boîtier : %d", c)
	}
	if c := demander("203.0.113.7:40000", false); c != http.StatusOK {
		t.Errorf("URL publique : %d", c)
	}
}

// TestPreparerSensible : un fichier d'un dossier sensible ne part vers un
// boîtier que sous élévation, si l'utilisateur peut agir sur le site du
// fichier et que le boîtier est de ce site ; chaque envoi est journalisé
// comme un envoi sensible. Sinon rien n'est préparé ni envoyé. Une
// configuration sans site (Résultats › Configurations) ne part que par un
// admin, vers un boîtier sans site.
func TestPreparerSensible(t *testing.T) {
	d, fa, _ := banc(t)
	ctx := context.Background()
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id, jeton_hash, cree_le) VALUES (7, 'Relais-07', NULL, 'h7', 0)`); err != nil {
		t.Fatal(err)
	}
	fa.Connecter(7)
	dos, err := bibliotheque.DossierSensibleDuSite(ctx, d, 1, bibliotheque.DossierConfigurations)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := bibliotheque.AjouterFichier(ctx, d, dos, "sw-01_2026-12-05_0100.cfg", strings.NewReader("hostname sw-01\n"), 0)
	if err != nil {
		t.Fatal(err)
	}
	sansSite, err := bibliotheque.DossierResultatsSensible(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	cfgSansSite, err := bibliotheque.AjouterFichier(ctx, d, sansSite, "sw-07_2026-12-05_0100.cfg", strings.NewReader("hostname sw-07\n"), 0)
	if err != nil {
		t.Fatal(err)
	}
	eleve := auth.MarquerEleve(ctx)
	refus := []struct {
		nom       string
		ctx       context.Context
		u         *app.Utilisateur
		boitier   int64
		fichierID int64
		attendu   error
	}{
		{"technicien du site sans élévation", ctx, lea, 4, cfg, transferts.ErrElevation},
		{"admin sans élévation", ctx, bruno, 4, cfg, transferts.ErrElevation},
		{"boîtier d'un autre site", eleve, bruno, 2, cfg, transferts.ErrSensible},
		{"boîtier sans site", eleve, bruno, 7, cfg, transferts.ErrSensible},
		{"sans site, par un technicien", eleve, lea, 7, cfgSansSite, transferts.ErrIntrouvable}, // boîtier sans site : admin seulement (I2)
		{"sans site, vers un boîtier de site", eleve, bruno, 4, cfgSansSite, transferts.ErrSensible},
	}
	for _, c := range refus {
		if _, err := transferts.Preparer(c.ctx, d, c.u, c.boitier, c.fichierID, 2*time.Hour); !errors.Is(err, c.attendu) {
			t.Errorf("%s : %v, %v attendu", c.nom, err, c.attendu)
		}
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM transferts`).Scan(&n)
	if n != 0 || len(fa.Envois()) != 0 {
		t.Fatalf("après des refus : %d transferts, %d envois", n, len(fa.Envois()))
	}
	if _, err := transferts.Preparer(eleve, d, lea, 4, cfg, 2*time.Hour); err != nil {
		t.Fatalf("technicien du site, élevé, boîtier du site : %v", err)
	}
	if _, err := transferts.Preparer(eleve, d, bruno, 7, cfgSansSite, 2*time.Hour); err != nil {
		t.Fatalf("admin, élevé, sans site : %v", err)
	}
	rows, err := d.DB.Query(`SELECT detail FROM journal WHERE action = 'library.audit.sensitive_sent' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var j []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		j = append(j, s)
	}
	if len(j) != 2 || j[0] != "sw-01_2026-12-05_0100.cfg" || j[1] != "sw-07_2026-12-05_0100.cfg" {
		t.Errorf("journal des envois sensibles : %q", j)
	}
}

// TestPreparerFichierDeSite : un fichier ordinaire rangé dans l'arbre d'un
// site ne part que vers un boîtier de ce site, même pour un admin ; un
// fichier de la bibliothèque part vers tout boîtier visible.
func TestPreparerFichierDeSite(t *testing.T) {
	d, fa, _ := banc(t)
	ctx := context.Background()
	racine, err := bibliotheque.RacineSite(ctx, d, 1)
	if err != nil {
		t.Fatal(err)
	}
	rapport, err := bibliotheque.AjouterFichier(ctx, d, racine, "rapport-nord.md", strings.NewReader("relevé"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transferts.Preparer(ctx, d, bruno, 2, rapport, 2*time.Hour); !errors.Is(err, transferts.ErrAutreSite) {
		t.Errorf("vers un boîtier d'un autre site : %v", err)
	}
	if len(fa.Envois()) != 0 {
		t.Fatalf("envois : %v", fa.Envois())
	}
	preparer(t, d, bruno, 4, rapport)
	commun := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 10)))
	preparer(t, d, bruno, 2, commun)
}

// TestPreparerSensibleBureau : une configuration rangée hors de tout site
// (Résultats › Configurations, d'avant le site par défaut) part, par un
// admin élevé, vers un boîtier du site par défaut, successeur des boîtiers
// sans site ; jamais par un technicien, ni vers un boîtier client. Une
// configuration du site par défaut part vers ses boîtiers par tout
// technicien élevé.
func TestPreparerSensibleBureau(t *testing.T) {
	d, fa, _ := banc(t)
	ctx := context.Background()
	apptest.SiteParDefaut(t, d.DB, 9, "Bureau")
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id, jeton_hash, cree_le) VALUES (8, 'Relais-08', 9, 'h8', 0)`); err != nil {
		t.Fatal(err)
	}
	fa.Connecter(8)
	sansSite, err := bibliotheque.DossierResultatsSensible(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	cfgSansSite, err := bibliotheque.AjouterFichier(ctx, d, sansSite, "sw-08_2026-12-05_0100.cfg", strings.NewReader("hostname sw-08\n"), 0)
	if err != nil {
		t.Fatal(err)
	}
	dos, err := bibliotheque.DossierSensibleDuSite(ctx, d, 9, bibliotheque.DossierConfigurations)
	if err != nil {
		t.Fatal(err)
	}
	cfgBureau, err := bibliotheque.AjouterFichier(ctx, d, dos, "sw-08_2026-12-05_0200.cfg", strings.NewReader("hostname sw-08\n"), 0)
	if err != nil {
		t.Fatal(err)
	}
	marc := &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{9}}
	eleve := auth.MarquerEleve(ctx)
	for _, c := range []struct {
		nom       string
		u         *app.Utilisateur
		boitier   int64
		fichierID int64
	}{
		{"sans site, par un technicien", marc, 8, cfgSansSite},
		{"Bureau vers un boîtier client", bruno, 4, cfgBureau},
	} {
		if _, err := transferts.Preparer(eleve, d, c.u, c.boitier, c.fichierID, 2*time.Hour); !errors.Is(err, transferts.ErrSensible) && !errors.Is(err, transferts.ErrAutreSite) {
			t.Errorf("%s : %v", c.nom, err)
		}
	}
	if _, err := transferts.Preparer(eleve, d, bruno, 8, cfgSansSite, 2*time.Hour); err != nil {
		t.Errorf("admin, sans site vers le Bureau : %v", err)
	}
	if _, err := transferts.Preparer(eleve, d, marc, 8, cfgBureau, 2*time.Hour); err != nil {
		t.Errorf("technicien, configuration du Bureau : %v", err)
	}
}
