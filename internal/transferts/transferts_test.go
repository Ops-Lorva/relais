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
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/transferts"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

var (
	bruno = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	lea   = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Sites: []int64{1}}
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

// TestPlaces (jalon 6) : pour chaque boîtier visible en ligne, chaque
// équipement lu qui y est branché (jamais un candidat) et si le fichier y
// rentre, d'après la fonction posée par stockagedistant ; sans elle, rien.
func TestPlaces(t *testing.T) {
	d, fa, _ := banc(t)
	id := fichier(t, d, "c9200.bin", bytes.NewReader(aleatoire(t, 4096)))
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO equipements (id, serie, nom, boitier_id, site_id) VALUES (7, 'FOC1', 'sw-accueil', 4, 1), (8, 'FOC2', '', 4, 1), (9, 'FOC3', 'sw-est', 2, 2)`,
		`INSERT INTO equipements (id, serie, nom, boitier_id, site_id, candidat) VALUES (10, 'CAND', 'inconnu', 4, 1, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := transferts.Places(ctx, d, bruno, id); err != nil || len(l) != 0 {
		t.Fatalf("sans fonction : %+v %v", l, err)
	}
	var tailles []int64
	transferts.DefinirPlace(d, func(ctx context.Context, d *app.Deps, equipementID, taille int64) (bool, int64, []string, error) {
		tailles = append(tailles, taille)
		switch equipementID {
		case 7:
			return false, 1000, []string{"flash:ancienne.bin"}, nil
		case 8:
			return false, 0, nil, nil
		}
		return true, 0, nil, nil
	})
	l, err := transferts.Places(ctx, d, bruno, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 3 || l[0].Boitier != "Relais-02" || l[0].Equipement != "sw-est" || !l[0].Rentre || !l[0].Lue ||
		l[1].Equipement != "FOC2" || l[1].Lue || l[1].Rentre ||
		l[2].EquipementID != 7 || l[2].Manque != 1000 || len(l[2].ASupprimer) != 1 || !l[2].Lue {
		t.Fatalf("places %+v", l)
	}
	if tailles[0] != 4096 {
		t.Fatalf("tailles %v", tailles)
	}
	// Léa ne voit que Clinique Nord ; un boîtier hors ligne n'est pas une cible.
	if l, _ = transferts.Places(ctx, d, lea, id); len(l) != 2 || l[0].BoitierID != 4 {
		t.Fatalf("Léa : %+v", l)
	}
	fa.Deconnecter(4)
	if l, _ = transferts.Places(ctx, d, bruno, id); len(l) != 1 || l[0].BoitierID != 2 {
		t.Fatalf("hors ligne : %+v", l)
	}
}
