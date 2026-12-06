package majagent

import (
	"context"
	"encoding/hex"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// lancer démarre le déploiement de version et rend son id.
func (b *banc) lancer(version string) int64 {
	b.t.Helper()
	id, err := b.s.lancer(context.Background(), admin, version)
	if err != nil {
		b.t.Fatal(err)
	}
	return id
}

// servis rend les boîtiers qui ont reçu une demande, triés.
func (b *banc) servis() []int64 {
	var l []int64
	for id := range b.envois() {
		l = append(l, id)
	}
	slices.Sort(l)
	return l
}

func (b *banc) etatDe(dep, boitierID int64) string {
	b.t.Helper()
	var e string
	if err := b.d.DB.QueryRow(`SELECT etat FROM deploiement_boitiers WHERE deploiement_id = ? AND boitier_id = ?`, dep, boitierID).Scan(&e); err != nil {
		b.t.Fatalf("boîtier %d : %v", boitierID, err)
	}
	return e
}

func ids(de, a int64) []int64 {
	var l []int64
	for i := de; i <= a; i++ {
		l = append(l, i)
	}
	return l
}

// TestDeploiementProgressif (décision 7) : un boîtier en ligne d'abord,
// puis des lots de 5, chacun 10 min après le dernier succès sans échec ;
// chaque boîtier reçoit le paquet signé de son architecture.
func TestDeploiementProgressif(t *testing.T) {
	b := pret(t)
	b.connecter(ids(4, 13)...)
	dep := b.lancer("0.5.1")
	if got := b.servis(); !slices.Equal(got, []int64{4}) {
		t.Fatalf("premier envoi : %v", got)
	}
	m := b.envois()[4][0]
	sha, _ := hex.DecodeString(m.SHA256)
	if m.Version != "0.5.1" || m.Arch != "arm64" || m.Taille == 0 || m.CleID == "" ||
		!signature.Verifier(b.cle, signature.ChargeAgent("0.5.1", "arm64", sha), m.Signature) {
		t.Errorf("demande : %+v", m)
	}
	var cible string
	b.d.DB.QueryRow(`SELECT IFNULL(version_cible, '') FROM boitiers WHERE id = 4`).Scan(&cible)
	if cible != "0.5.1" {
		t.Errorf("version_cible : %q", cible)
	}
	b.avancer(11 * time.Minute)
	if got := b.servis(); len(got) != 1 {
		t.Fatalf("premier boîtier en cours, lot envoyé : %v", got)
	}
	b.etat(4, agentproto.MajTelecharge, "0.5.0", "")
	b.etat(4, agentproto.MajApplique, "0.5.0", "")
	b.etat(4, agentproto.MajOK, "0.5.1", "")
	b.avancer(5 * time.Minute)
	if got := b.servis(); len(got) != 1 {
		t.Fatalf("lot envoyé moins de 10 min après le succès : %v", got)
	}
	b.avancer(6 * time.Minute)
	if got := b.servis(); !slices.Equal(got, ids(4, 9)) {
		t.Fatalf("premier lot : %v", got)
	}
	for _, id := range ids(5, 9) {
		b.etat(id, agentproto.MajOK, "0.5.1", "")
	}
	b.avancer(9 * time.Minute)
	if got := b.servis(); len(got) != 6 {
		t.Fatalf("second lot trop tôt : %v", got)
	}
	b.avancer(2 * time.Minute)
	if got := b.servis(); !slices.Equal(got, ids(4, 13)) {
		t.Fatalf("second lot : %v", got)
	}
	if m := b.envois()[13][0]; m.Arch != "armhf" {
		t.Errorf("boîtier armhf : paquet %s", m.Arch)
	}
	for _, id := range ids(10, 12) {
		b.etat(id, agentproto.MajOK, "0.5.1", "")
	}
	// Le boîtier 13 revient avec la nouvelle version sans avoir remonté
	// maj.etat : il est compté à jour.
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.5.1' WHERE id = 13`)
	b.agents.Deconnecter(13)
	b.connecter(13)
	if e := b.etatDe(dep, 13); e != agentproto.MajOK {
		t.Errorf("boîtier revenu en 0.5.1 : %s", e)
	}
	b.avancer(time.Minute)
	if b.compter(`SELECT COUNT(*) FROM deploiements WHERE id = ? AND fini_le IS NOT NULL`, dep) != 1 {
		t.Error("déploiement non fini")
	}
	if e := b.etatDe(dep, 14); e != EtatIgnore {
		t.Errorf("agent 0.4.0 : %s", e)
	}
	if b.compter(`SELECT COUNT(*) FROM deploiement_boitiers WHERE boitier_id = 15`) != 0 {
		t.Error("boîtier révoqué visé")
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'majagent.audit.deployed' AND detail LIKE '0.5.1%'`) != 1 {
		t.Error("lancement non journalisé")
	}
}

// TestArretAuPremierEchec : un retour arrête le déploiement, publie
// maj_agent.echec ; la reprise est manuelle (élévation).
func TestArretAuPremierEchec(t *testing.T) {
	b := pret(t)
	echecs := make(chan evenements.Evenement, 4)
	b.d.Evenements.Abonner(func(e evenements.Evenement) {
		if e.Type == evenements.MajAgentEchec {
			echecs <- e
		}
	})
	b.connecter(ids(4, 13)...)
	dep := b.lancer("0.5.1")
	b.etat(4, agentproto.MajOK, "0.5.1", "")
	b.avancer(11 * time.Minute)
	if got := b.servis(); len(got) != 6 {
		t.Fatalf("premier lot : %v", got)
	}
	b.etat(6, agentproto.MajRetour, "0.5.0", "pas sain en 120 s")
	for _, id := range []int64{5, 7, 8, 9} {
		b.etat(id, agentproto.MajOK, "0.5.1", "")
	}
	if b.compter(`SELECT COUNT(*) FROM deploiements WHERE id = ? AND arrete_le IS NOT NULL`, dep) != 1 {
		t.Fatal("déploiement non arrêté")
	}
	select {
	case e := <-echecs:
		if e.BoitierID == nil || *e.BoitierID != 6 || e.Detail["version"] != "0.5.1" || e.Detail["raison"] != "pas sain en 120 s" {
			t.Errorf("événement : %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("maj_agent.echec non publié")
	}
	if b.compter(`SELECT COUNT(*) FROM journal WHERE action = 'majagent.audit.failed' AND boitier_id = 6`) != 1 {
		t.Error("échec non journalisé")
	}
	b.avancer(time.Hour)
	if got := b.servis(); len(got) != 6 {
		t.Fatalf("envois après l'arrêt : %v", got)
	}
	chemin := "/settings/agent/deployments/" + strconv.FormatInt(dep, 10) + "/resume"
	if w := b.envoyer(admin, "POST", chemin, url.Values{}, false); w.Code == http.StatusSeeOther {
		t.Fatal("reprise sans élévation")
	}
	if w := b.envoyer(lea, "POST", chemin, url.Values{}, true); w.Code != http.StatusForbidden {
		t.Fatalf("reprise par une technicienne : %d", w.Code)
	}
	if w := b.envoyer(admin, "POST", chemin, url.Values{}, true); w.Code != http.StatusSeeOther {
		t.Fatalf("reprise : %d\n%s", w.Code, w.Body)
	}
	b.avancer(time.Second)
	if got := b.servis(); !slices.Equal(got, ids(4, 13)) {
		t.Fatalf("après reprise : %v", got)
	}
	if len(b.envois()[6]) != 1 || b.etatDe(dep, 6) != agentproto.MajRetour {
		t.Error("boîtier en échec relancé seul")
	}
}

// TestSansReponseArrete : un boîtier en ligne qui ne remonte rien 30 min
// après la demande est en échec.
func TestSansReponseArrete(t *testing.T) {
	b := pret(t)
	b.connecter(4, 5)
	dep := b.lancer("0.5.1")
	b.avancer(29 * time.Minute)
	if e := b.etatDe(dep, 4); e != EtatEnvoye {
		t.Fatalf("avant le délai : %s", e)
	}
	b.avancer(2 * time.Minute)
	if e := b.etatDe(dep, 4); e != agentproto.MajErreur {
		t.Fatalf("après le délai : %s", e)
	}
	if b.compter(`SELECT COUNT(*) FROM deploiements WHERE id = ? AND arrete_le IS NOT NULL`, dep) != 1 {
		t.Error("déploiement non arrêté")
	}
}

// TestBoitierHorsLigneNeBloquePas : les boîtiers hors ligne attendent leur
// tour sans retenir les autres, même partis en pleine mise à jour ; ils
// sont servis à leur retour.
func TestBoitierHorsLigneNeBloquePas(t *testing.T) {
	b := pret(t)
	b.connecter(ids(5, 11)...) // 4, 12 et 13 hors ligne
	dep := b.lancer("0.5.1")
	if got := b.servis(); !slices.Equal(got, []int64{5}) {
		t.Fatalf("premier envoi : %v", got)
	}
	b.etat(5, agentproto.MajOK, "0.5.1", "")
	b.avancer(11 * time.Minute)
	if got := b.servis(); !slices.Equal(got, ids(5, 10)) {
		t.Fatalf("premier lot : %v", got)
	}
	b.agents.Deconnecter(7) // parti sans rien dire
	for _, id := range []int64{6, 8, 9, 10} {
		b.etat(id, agentproto.MajOK, "0.5.1", "")
	}
	b.avancer(11 * time.Minute)
	if got := b.servis(); !slices.Equal(got, ids(5, 11)) {
		t.Fatalf("second lot : %v", got)
	}
	b.etat(11, agentproto.MajOK, "0.5.1", "")
	b.avancer(time.Hour)
	if e := b.etatDe(dep, 7); e != EtatEnvoye {
		t.Errorf("boîtier parti : %s", e)
	}
	b.connecter(4)
	b.avancer(time.Minute)
	if got := b.envois()[4]; len(got) != 1 {
		t.Fatalf("boîtier revenu non servi : %v", got)
	}
	if b.compter(`SELECT COUNT(*) FROM deploiements WHERE id = ? AND fini_le IS NULL AND arrete_le IS NULL`, dep) != 1 {
		t.Error("déploiement clos avec des boîtiers en attente")
	}
}

// TestPolitiqueManuelle : rien ne part seul ; l'admin met à jour un
// boîtier en ligne, pas un boîtier hors ligne.
func TestPolitiqueManuelle(t *testing.T) {
	b := pret(t)
	if _, err := b.d.DB.Exec(`INSERT INTO reglages (cle, valeur) VALUES ('maj_agent', 'manuel')`); err != nil {
		t.Fatal(err)
	}
	b.connecter(4, 5)
	dep := b.lancer("0.5.1")
	b.avancer(time.Hour)
	if got := b.servis(); len(got) != 0 {
		t.Fatalf("envois en manuel : %v", got)
	}
	base := "/settings/agent/deployments/" + strconv.FormatInt(dep, 10) + "/devices/"
	if w := b.envoyer(admin, "POST", base+"5/update", url.Values{}, true); w.Code != http.StatusSeeOther {
		t.Fatalf("mise à jour : %d\n%s", w.Code, w.Body)
	}
	if got := b.servis(); !slices.Equal(got, []int64{5}) {
		t.Fatalf("envois : %v", got)
	}
	if w := b.envoyer(admin, "POST", base+"12/update", url.Values{}, true); w.Code != http.StatusConflict {
		t.Errorf("boîtier hors ligne : %d", w.Code)
	}
	if got := b.servis(); len(got) != 1 {
		t.Errorf("envois : %v", got)
	}
}

// TestMiseAJourBoitierEcarte (QA 0.5.0) : l'action manuelle respecte la
// garde du déploiement ; un boîtier écarté (agent antérieur à 0.5.0,
// architecture inconnue, pas de paquet pour son architecture) est refusé
// en 409, sans envoi.
func TestMiseAJourBoitierEcarte(t *testing.T) {
	b := pret(t)
	if _, err := b.d.DB.Exec(`INSERT INTO reglages (cle, valeur) VALUES ('maj_agent', 'manuel')`); err != nil {
		t.Fatal(err)
	}
	b.d.DB.Exec(`UPDATE boitiers SET arch = NULL WHERE id = 12`)
	b.d.DB.Exec(`UPDATE boitiers SET arch = 'amd64' WHERE id = 11`)
	b.connecter(11, 12, 14)
	dep := b.lancer("0.5.1")
	base := "/settings/agent/deployments/" + strconv.FormatInt(dep, 10) + "/devices/"
	for id, motif := range map[int64]string{14: "0.5.0", 12: "architecture inconnue", 11: "pas de paquet"} {
		w := b.envoyer(admin, "POST", base+strconv.FormatInt(id, 10)+"/update", url.Values{}, true)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), motif) {
			t.Errorf("boîtier %d : %d, %q attendu\n%s", id, w.Code, motif, w.Body)
		}
		if e := b.etatDe(dep, id); e != EtatIgnore {
			t.Errorf("boîtier %d : état %s", id, e)
		}
	}
	if got := b.servis(); len(got) != 0 {
		t.Fatalf("envois : %v", got)
	}
}

// TestArchitectureDuBoitier : l'architecture vient de la colonne, sinon de
// l'appairage (armv7 → armhf) ; inconnue, le boîtier est écarté.
func TestArchitectureDuBoitier(t *testing.T) {
	b := pret(t)
	ctx := context.Background()
	for id, veut := range map[int64]string{4: "arm64", 13: "armhf"} {
		if a, err := archBoitier(ctx, b.d, id); err != nil || a != veut {
			t.Errorf("boîtier %d : %q, %v", id, a, err)
		}
	}
	var a string
	b.d.DB.QueryRow(`SELECT IFNULL(arch, '') FROM boitiers WHERE id = 13`).Scan(&a)
	if a != "armhf" {
		t.Errorf("architecture non gardée : %q", a)
	}
	b.d.DB.Exec(`UPDATE boitiers SET arch = NULL WHERE id = 12`)
	if a, err := archBoitier(ctx, b.d, 12); err != nil || a != "" {
		t.Errorf("inconnue : %q, %v", a, err)
	}
	dep := b.lancer("0.5.1")
	if e := b.etatDe(dep, 12); e != EtatIgnore {
		t.Errorf("architecture inconnue : %s", e)
	}
}

// TestRetrogradationRefusee : un boîtier qui tourne une version plus
// récente est écarté, avec une raison traduite ; un refus d'anti-retour
// remonté par le boîtier s'affiche traduit, pas en texte brut.
func TestRetrogradationRefusee(t *testing.T) {
	b := pret(t)
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.6.0' WHERE id = 5`)
	b.connecter(ids(4, 13)...)
	dep := b.lancer("0.5.1")
	raison := func(id int64) string {
		var r string
		b.d.DB.QueryRow(`SELECT IFNULL(raison, '') FROM deploiement_boitiers WHERE deploiement_id = ? AND boitier_id = ?`, dep, id).Scan(&r)
		return r
	}
	if e, r := b.etatDe(dep, 5), raison(5); e != EtatIgnore || r != RaisonPlusRecent {
		t.Fatalf("boîtier plus récent : %s %q", e, r)
	}
	w := b.envoyer(admin, "POST", "/settings/agent/deployments/"+strconv.FormatInt(dep, 10)+"/devices/5/update", url.Values{}, true)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "version plus récente") {
		t.Errorf("relance : %d\n%s", w.Code, w.Body)
	}
	// Boîtier 4 mis à jour sur place entre-temps : il refuse.
	b.etat(4, agentproto.MajErreur, "0.6.0", "maj : version inférieure ou égale à celle installée : 0.5.1, 0.6.0 tourne")
	if r := raison(4); r != RaisonRetrogradation {
		t.Fatalf("refus du boîtier : %q", r)
	}
	page := b.envoyer(admin, "GET", "/settings/devices", nil, false).Body.String()
	for _, attendu := range []string{"version plus ancienne que celle installée, refusée par le boîtier", "version installée plus récente"} {
		if !strings.Contains(html.UnescapeString(page), attendu) {
			t.Errorf("carte sans %q", attendu)
		}
	}
	// Lisible sans survol (écran tactile) : en clair, pas seulement en infobulle.
	if !strings.Contains(page, ">"+i18n.T("fr", "majagent.reason.plus_recent")+"<") {
		t.Error("raison de l'écart en infobulle seulement")
	}
	if slices.Contains(b.servis(), 5) {
		t.Error("paquet plus ancien envoyé")
	}
}
