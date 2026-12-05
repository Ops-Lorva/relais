package configs

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func deposerTFTP(h http.Handler, jeton, nom, sha string, corps []byte) *httptest.ResponseRecorder {
	return deposerTFTPPour(h, jeton, "", nom, sha, corps)
}

// deposerTFTPPour est deposerTFTP avec l'exécution qui attendait le dépôt
// (agent 0.8.0 et suivants).
func deposerTFTPPour(h http.Handler, jeton, execution, nom, sha string, corps []byte) *httptest.ResponseRecorder {
	cible := "/agent/v1/depots?origine=tftp"
	if execution != "" {
		cible += "&execution=" + url.QueryEscape(execution)
	}
	r := httptest.NewRequest(http.MethodPost, cible, strings.NewReader(string(corps)))
	if jeton != "" {
		r.Header.Set("Authorization", "Bearer "+jeton)
	}
	r.Header.Set(agentproto.EnteteNom, url.PathEscape(nom))
	r.Header.Set(agentproto.EnteteSHA256, sha)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func somme(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// TestDepotTFTPNomDuFichier : codes du dépôt TFTP remonté ; le fichier
// est rangé comme un dépôt de script, nommé d'après le hostname du
// fichier (pas d'après le nom TFTP) ; un boîtier sans site le range dans
// le dossier sensible des configurations sans site.
func TestDepotTFTPNomDuFichier(t *testing.T) {
	d := preparer(t)
	h := HandlerTFTP(d)
	c := configEssai(t)
	for _, cas := range []struct {
		nom, jeton, fichier, sha string
		corps                    []byte
		code                     int
	}{
		{"sans jeton", "", "sw-etage2-confg", somme(c), c, http.StatusUnauthorized},
		{"nom refusé", "jeton-1", "../x", somme(c), c, http.StatusBadRequest},
		{"sans empreinte", "jeton-1", "sw-etage2-confg", "", c, http.StatusBadRequest},
		{"empreinte fausse", "jeton-1", "sw-etage2-confg", somme([]byte("x")), c, http.StatusBadRequest},
		{"gardé", "jeton-1", "router-confg", somme(c), c, http.StatusCreated},
		{"renvoyé", "jeton-1", "router-confg", somme(c), c, http.StatusCreated},
		{"sans site", "jeton-3", "router-confg", somme(c), c, http.StatusCreated},
	} {
		if w := deposerTFTP(h, cas.jeton, cas.fichier, cas.sha, cas.corps); w.Code != cas.code {
			t.Errorf("%s : %d %s, attendu %d", cas.nom, w.Code, w.Body.String(), cas.code)
		}
	}
	var ids []int64
	rows, err := d.DB.Query(`SELECT id FROM fichiers ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) != 3 {
		t.Fatalf("%d fichiers, 3 attendus", len(ids))
	}
	for i, attendu := range []rangement{
		{"sw-etage2_2026-12-05_0930.cfg", 1, "Configurations", true},
		{"sw-etage2_2026-12-05_0930-2.cfg", 1, "Configurations", true},
		{"sw-etage2_2026-12-05_0930.cfg", 0, "Configurations", true},
	} {
		if r := ranger(t, d, ids[i]); r != attendu {
			t.Errorf("fichier %d : %+v, attendu %+v", i, r, attendu)
		}
		if !bytes.Equal(contenuFichier(t, d, ids[i]), c) {
			t.Errorf("fichier %d : contenu différent", i)
		}
	}
	// Arrivé par TFTP, hors de toute action du hub : marqué (M2).
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE depose_reseau = 1`); n != 3 {
		t.Errorf("%d dépôts TFTP marqués « déposé par le réseau », 3 attendus", n)
	}
	// Le dossier des configurations sans site est sous celui des résultats.
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers c JOIN dossiers r ON r.id = c.parent_id
		WHERE c.site_id IS NULL AND c.nom = 'Configurations' AND r.parent_id IS NULL AND r.site_id IS NULL`); n != 1 {
		t.Error("dossier des configurations sans site mal placé")
	}
	tailleMax = 8
	defer func() { tailleMax = 8 << 20 }()
	if w := deposerTFTP(h, "jeton-1", "gros-confg", somme(c), c); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("trop gros : %d", w.Code)
	}
}

// TestDepotTFTPAttenduParUneExecution : un dépôt TFTP admis dans la
// fenêtre d'une exécution (agent 0.8.0) est rangé avec le site de
// l'exécution, sans la puce « Déposé par le réseau » ; un boîtier sans
// site le range comme avant ; l'exécution d'un autre boîtier est refusée,
// une exécution du hub inconnue aussi (comme HandlerDepots), un
// identifiant mal formé aussi (M2 de l'audit v1).
func TestDepotTFTPAttenduParUneExecution(t *testing.T) {
	d := preparer(t)
	h := HandlerTFTP(d)
	c := configEssai(t)
	for _, cas := range []struct {
		nom, jeton, exec string
		code             int
	}{
		{"exécution du boîtier", "jeton-1", "h-0000000000000001", http.StatusCreated},
		{"exécution locale pas encore connue", "jeton-1", "l-0000000000000009", http.StatusCreated},
		{"boîtier sans site", "jeton-3", "h-0000000000000003", http.StatusCreated},
		{"exécution d'un autre boîtier", "jeton-1", "h-0000000000000002", http.StatusNotFound},
		{"exécution du hub inconnue", "jeton-1", "h-00000000000000ff", http.StatusNotFound},
		{"identifiant mal formé", "jeton-1", "../x", http.StatusBadRequest},
	} {
		if w := deposerTFTPPour(h, cas.jeton, cas.exec, "router-confg", somme(c), c); w.Code != cas.code {
			t.Errorf("%s : %d %s, attendu %d", cas.nom, w.Code, w.Body.String(), cas.code)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 3 {
		t.Fatalf("%d fichiers, 3 attendus", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE depose_reseau = 1`); n != 0 {
		t.Errorf("%d dépôts attendus marqués « déposé par le réseau »", n)
	}
}
