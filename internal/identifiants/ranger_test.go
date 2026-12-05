package identifiants

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestGlobalArchiveJamaisPropose : un global archivé (migration 730)
// n'est ni listé, ni proposé, ni ouvert, pour personne ; un global non
// archivé (ligne d'avant la 0.7 restée telle quelle) non plus.
func TestGlobalArchiveJamaisPropose(t *testing.T) {
	d, h, c := hub(t)
	ctx := apptestFr()
	g := globalArchive(t, d, "Accès global")
	brut, err := d.Cles.Sceller([]byte(mdpEssai))
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.DB.Exec(`INSERT INTO identifiants (nom, mdp, portee, cree_le) VALUES ('Global vivant', ?, 'global', 0)`, brut)
	if err != nil {
		t.Fatal(err)
	}
	vivant, _ := res.LastInsertId()
	for _, id := range []int64{g, vivant} {
		if opts, defaut := Choisir(ctx, d, admin, 4, "console1"); len(opts) != 0 || defaut != 0 {
			t.Errorf("proposé : %+v", opts)
		}
		if _, err := Secrets(ctx, d, admin, id); err == nil {
			t.Errorf("%d : secrets rendus", id)
		}
		if _, err := SecretsSysteme(ctx, d, 4, "console1", id, "h-0001 sauvegarde"); err == nil {
			t.Errorf("%d : secrets système rendus", id)
		}
		if _, err := lire(ctx, d, id); err == nil {
			t.Errorf("%d : lu", id)
		}
	}
	if l, err := lister(ctx, d, admin, 1); err != nil || len(l) != 0 {
		t.Errorf("listés : %+v %v", l, err)
	}
	w := envoyer(h, "GET", "/sites/1/credentials", nil, c[lea.ID])
	if strings.Contains(w.Body.String(), "Accès global") || strings.Contains(w.Body.String(), "Global vivant") {
		t.Error("global visible d'un technicien")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_used'`); n != 0 {
		t.Errorf("coffre ouvert : %d", n)
	}
}

// TestRangerUnArchive : un global archivé jamais copié est « à ranger » ;
// l'admin, après élévation, le copie dans un site (valeurs identiques,
// copie_de, journal) ; il n'est plus à ranger, l'original reste archivé.
// Un technicien ne range rien ; un identifiant qui n'est pas un global
// archivé ne se range pas.
func TestRangerUnArchive(t *testing.T) {
	d, h, c := hub(t)
	ctx := context.Background()
	g := globalArchive(t, d, "Accès global")
	deja := globalArchive(t, d, "Déjà copié")
	if _, err := ranger(ctx, d, admin, deja, 2); err != nil {
		t.Fatal(err)
	}
	nord := ajouter(t, d, Identifiant{Nom: "Switchs Nord", Portee: PorteeSite, SiteID: 1}, complet())

	l, err := ARanger(ctx, d)
	if err != nil || len(l) != 1 || l[0].ID != g || l[0].Nom != "Accès global" {
		t.Fatalf("à ranger : %+v %v", l, err)
	}
	// La page du site les propose à l'admin seulement.
	if w := envoyer(h, "GET", "/sites/1/credentials", nil, c[admin.ID]); !strings.Contains(w.Body.String(), "/sites/1/credentials/"+strconv.FormatInt(g, 10)+"/file") {
		t.Error("à ranger absent de la page de l'admin")
	}
	if w := envoyer(h, "GET", "/sites/1/credentials", nil, c[marcNord.ID]); strings.Contains(w.Body.String(), "Accès global") {
		t.Error("à ranger montré à un technicien")
	}

	chemin := "/sites/1/credentials/" + strconv.FormatInt(g, 10) + "/file"
	if w := envoyer(h, "POST", chemin, url.Values{}, c[admin.ID]); w.Code != http.StatusForbidden {
		t.Errorf("sans élévation : code %d", w.Code)
	}
	jt := eleve(t, d, c[marcNord.ID])
	if w := envoyer(h, "POST", chemin, url.Values{"elevation": {jt}}, c[marcNord.ID]); w.Code != http.StatusForbidden {
		t.Errorf("technicien : code %d", w.Code)
	}
	j := eleve(t, d, c[admin.ID])
	for _, autre := range []int64{nord, 9999} {
		if w := envoyer(h, "POST", "/sites/1/credentials/"+strconv.FormatInt(autre, 10)+"/file", url.Values{"elevation": {j}}, c[admin.ID]); w.Code != http.StatusNotFound {
			t.Errorf("ranger %d : code %d", autre, w.Code)
		}
	}
	if w := envoyer(h, "POST", "/sites/9/credentials/"+strconv.FormatInt(g, 10)+"/file", url.Values{"elevation": {j}}, c[admin.ID]); w.Code != http.StatusNotFound {
		t.Errorf("site inconnu : code %d", w.Code)
	}
	w := envoyer(h, "POST", chemin, url.Values{"elevation": {j}}, c[admin.ID])
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/credentials" {
		t.Fatalf("ranger : %d %q\n%s", w.Code, w.Header().Get("Location"), w.Body)
	}
	var copie int64
	if err := d.DB.QueryRow(`SELECT id FROM identifiants WHERE copie_de = ? AND portee = 'site' AND site_id = 1 AND archive_le IS NULL`, g).Scan(&copie); err != nil {
		t.Fatal(err)
	}
	s, err := Secrets(ctx, d, marcNord, copie)
	if err != nil || s[agentproto.ChampPass] != mdpEssai {
		t.Errorf("valeurs de la copie : %v", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants WHERE id = ? AND archive_le IS NOT NULL`, g); n != 1 {
		t.Error("original désarchivé")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_filed' AND detail = 'Accès global'`); n != 1 {
		t.Errorf("journal : %d", n)
	}
	if l, _ := ARanger(ctx, d); len(l) != 0 {
		t.Errorf("encore à ranger : %+v", l)
	}
	if opts, _ := Choisir(apptestFr(), d, marcNord, 4, ""); len(opts) != 2 {
		t.Errorf("copie non proposée au site : %+v", opts)
	}
}

// TestRangerDepuisLaListe : la carte « À ranger » de la liste des sites
// range un ancien global dans le site choisi par son nom (admin,
// élévation), puis mène à l'onglet Identifiants de ce site.
func TestRangerDepuisLaListe(t *testing.T) {
	d, h, c := hub(t)
	g := globalArchive(t, d, "Accès global")
	f := func(site string, jeton string) url.Values {
		v := url.Values{"cid": {strconv.FormatInt(g, 10)}, "site": {site}}
		if jeton != "" {
			v.Set("elevation", jeton)
		}
		return v
	}
	if w := envoyer(h, "POST", "/sites/credentials/file", f("Clinique Nord", ""), c[admin.ID]); w.Code != http.StatusForbidden {
		t.Errorf("sans élévation : code %d", w.Code)
	}
	if w := envoyer(h, "POST", "/sites/credentials/file", f("Clinique Nord", eleve(t, d, c[marcNord.ID])), c[marcNord.ID]); w.Code != http.StatusForbidden {
		t.Errorf("technicien : code %d", w.Code)
	}
	j := eleve(t, d, c[admin.ID])
	if w := envoyer(h, "POST", "/sites/credentials/file", f("Site inconnu", j), c[admin.ID]); w.Code != http.StatusNotFound {
		t.Errorf("site inconnu : code %d", w.Code)
	}
	w := envoyer(h, "POST", "/sites/credentials/file", f(" clinique nord ", j), c[admin.ID])
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/credentials" {
		t.Fatalf("ranger : %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM identifiants WHERE copie_de = ? AND portee = 'site' AND site_id = 1`, g); n != 1 {
		t.Errorf("%d copie(s)", n)
	}
}
