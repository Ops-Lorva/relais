package notifications

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// destinatairesDe returns the ids of the users the event is sent to by
// mail.
func destinatairesDe(t *testing.T, s *service, e evenements.Evenement) []int64 {
	t.Helper()
	ds, err := s.destinataires(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, d := range ds {
		ids = append(ids, d.id)
	}
	slices.Sort(ids)
	return ids
}

// TestTechnicienAutreSite: a site event only goes to the admins and to
// the technicians who see the box's current site.
func TestTechnicienAutreSite(t *testing.T) {
	d := banc(t)
	s := nouveauService(d)
	b := int64(4)
	e := evenements.Evenement{Type: evenements.BoitierTechnicien, BoitierID: &b}
	if ids := destinatairesDe(t, s, e); !slices.Equal(ids, []int64{1, 2}) {
		t.Errorf("Relais-04 (Clinique Nord) : %v", ids)
	}
	// The box changes site: the current site is what counts.
	d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 4`)
	if ids := destinatairesDe(t, s, e); !slices.Equal(ids, []int64{1, 3}) {
		t.Errorf("Relais-04 (Cabinet Est) : %v", ids)
	}
	// An admin event never goes to a technician; a disabled one receives
	// nothing.
	if ids := destinatairesDe(t, s, evenements.Evenement{Type: evenements.BoitierAppaire, BoitierID: &b}); !slices.Equal(ids, []int64{1}) {
		t.Errorf("appairage : %v", ids)
	}
	d.DB.Exec(`UPDATE utilisateurs SET actif = 0, desactive_le = 1 WHERE id = 3`)
	if ids := destinatairesDe(t, s, e); !slices.Equal(ids, []int64{1}) {
		t.Errorf("Marc désactivé : %v", ids)
	}
	// By mail: Léa receives nothing for Relais-02.
	f := nouveauFauxSMTP(t, false)
	configurerSMTP(t, d, f)
	b2 := int64(2)
	if err := s.recevoir(context.Background(), evenements.Evenement{Type: evenements.BoitierTechnicien, BoitierID: &b2}); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM envois WHERE cible = 'utilisateur:2'`); n != 0 {
		t.Errorf("%d mail(s) pour Léa", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM envois WHERE cible = 'utilisateur:1'`); n != 1 {
		t.Errorf("%d mail(s) pour Bruno", n)
	}
}

// TestSecuriteObligatoire: compte.securite only goes to the subject, even
// unchecked; it cannot be unchecked.
func TestSecuriteObligatoire(t *testing.T) {
	d := banc(t)
	s := nouveauService(d)
	ctx := context.Background()
	if err := EcrireAbonnements(ctx, d, lea, nil); err != nil {
		t.Fatal(err)
	}
	sujet := int64(2)
	if ids := destinatairesDe(t, s, evenements.Evenement{Type: evenements.CompteSecurite, SujetID: &sujet}); !slices.Equal(ids, []int64{2}) {
		t.Errorf("compte.securite : %v", ids)
	}
	abos, err := Abonnements(ctx, d, lea)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range abos {
		if a.Type == evenements.CompteSecurite && (!a.Actif || !a.Obligatoire) {
			t.Errorf("compte.securite : %+v", a)
		}
		if a.Type != evenements.CompteSecurite && a.Actif {
			t.Errorf("%s resté actif", a.Type)
		}
		if a.Type == evenements.BoitierAppaire || a.Type == evenements.UtilisateurCree {
			t.Errorf("%s proposé à une technicienne", a.Type)
		}
	}
	// Léa has unchecked everything: nothing else any more.
	b := int64(4)
	if ids := destinatairesDe(t, s, evenements.Evenement{Type: evenements.BoitierTechnicien, BoitierID: &b}); slices.Contains(ids, 2) {
		t.Errorf("Léa reçoit encore : %v", ids)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM abonnements WHERE utilisateur_id = 2 AND evenement = 'compte.securite' AND actif = 1`); n != 1 {
		t.Error("compte.securite décoché en base")
	}
}

// TestHorsLigneRetabli: boitier.hors_ligne waits; nothing goes out if the
// box has come back in the meantime.
func TestHorsLigneRetabli(t *testing.T) {
	d := banc(t)
	configurerSMTP(t, d, nouveauFauxSMTP(t, false))
	s := nouveauService(d)
	s.delaiHorsLigne = 50 * time.Millisecond
	ctx := context.Background()
	b := int64(4)
	hl := evenements.Evenement{Type: evenements.BoitierHorsLigne, BoitierID: &b}
	if err := s.recevoir(ctx, hl); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM envois`); n != 0 {
		t.Fatal("envoyé sans attendre")
	}
	d.Agents.(*apptest.FauxAgents).Connecter(4)
	time.Sleep(200 * time.Millisecond)
	if n := compter(t, d, `SELECT COUNT(*) FROM envois`); n != 0 {
		t.Fatalf("%d envoi(s) pour un boîtier revenu", n)
	}
	d.Agents.(*apptest.FauxAgents).Deconnecter(4)
	if err := s.recevoir(ctx, hl); err != nil {
		t.Fatal(err)
	}
	attendreQue(t, func() bool { return compter(t, d, `SELECT COUNT(*) FROM envois WHERE cible = 'utilisateur:1'`) == 1 })
}

// TestParDefaut: without a choice, the subscriptions follow the catalog;
// the messages are in each recipient's language.
func TestParDefaut(t *testing.T) {
	d := banc(t)
	s := nouveauService(d)
	b := int64(4)
	if ids := destinatairesDe(t, s, evenements.Evenement{Type: evenements.BoitierDeplace, BoitierID: &b}); len(ids) != 0 {
		t.Errorf("boitier.deplace (non par défaut) : %v", ids)
	}
	if err := EcrireAbonnements(context.Background(), d, bruno, []evenements.Type{evenements.BoitierDeplace}); err != nil {
		t.Fatal(err)
	}
	if ids := destinatairesDe(t, s, evenements.Evenement{Type: evenements.BoitierDeplace, BoitierID: &b}); !slices.Equal(ids, []int64{1}) {
		t.Errorf("boitier.deplace choisi : %v", ids)
	}
	ds, err := s.destinataires(context.Background(), evenements.Evenement{Type: evenements.BoitierTechnicien, BoitierID: &b})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ds {
		sujet, texte := message(x.langue, evenements.Evenement{Type: evenements.BoitierTechnicien, BoitierID: &b, Acteur: "Léa"}, "Relais-04", "Clinique Nord", "")
		if x.id == 2 && (!strings.Contains(sujet, "Relais-04") || !strings.Contains(texte, "técnico")) {
			t.Errorf("Léa (es) : %q, %q", sujet, texte)
		}
		if x.id == 1 && !strings.Contains(texte, "technicien") {
			t.Errorf("Bruno (fr) : %q", texte)
		}
	}
}

// TestEvenementsInternes: utilisateur.cle_retiree never goes out, neither
// by mail nor by webhook, even entered by hand in a target.
func TestEvenementsInternes(t *testing.T) {
	d := banc(t)
	s := nouveauService(d)
	configurerSMTP(t, d, nouveauFauxSMTP(t, false))
	webhook(t, d, "Tout", "json", "https://hooks.example.test/x", evenements.BoitierTechnicien)
	if _, err := d.DB.Exec(`UPDATE webhooks SET evenements = ?`,
		joindre([]evenements.Type{evenements.UtilisateurCleRetiree})); err != nil {
		t.Fatal(err)
	}
	lea := int64(2)
	e := evenements.Evenement{Type: evenements.UtilisateurCleRetiree, SujetID: &lea, Detail: map[string]string{"empreinte": "SHA256:x"}}
	if err := s.recevoir(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM envois`); n != 0 {
		t.Errorf("%d envoi(s)", n)
	}
}

// TestDroitsNotifies: utilisateur.droits goes out to the admins only, by
// default, with the account's name and its rights group.
func TestDroitsNotifies(t *testing.T) {
	d := banc(t)
	s := nouveauService(d)
	configurerSMTP(t, d, nouveauFauxSMTP(t, false))
	lea := int64(2)
	e := evenements.Evenement{Type: evenements.UtilisateurDroits, SujetID: &lea, Acteur: "Bruno", Detail: map[string]string{"nom": "Léa", "groupe": "Administrateur"}}
	if err := s.recevoir(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	var cibles []string
	rows, err := d.DB.Query(`SELECT u.role FROM envois e JOIN utilisateurs u ON 'utilisateur:' || u.id = e.cible WHERE e.canal = 'mail' AND e.evenement = ?`, string(evenements.UtilisateurDroits))
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r string
		rows.Scan(&r)
		cibles = append(cibles, r)
	}
	rows.Close()
	if len(cibles) == 0 {
		t.Fatal("aucun mail")
	}
	for _, r := range cibles {
		if r != "admin" {
			t.Errorf("mail à un compte %s", r)
		}
	}
}

// TestDestinatairesParGroupe: Marc (Cabinet Est) receives the event of a
// Clinique Nord box when a group opens that site to him; Léa, who has it
// directly and through a group, is only counted once; with the group
// archived, Marc no longer receives anything.
func TestDestinatairesParGroupe(t *testing.T) {
	d := banc(t)
	s := nouveauService(d)
	b := int64(4)
	e := evenements.Evenement{Type: evenements.BoitierTechnicien, BoitierID: &b}
	g := apptest.AccorderGroupe(t, d.DB, 3, "Nord pour Marc", 1)
	apptest.AccorderGroupe(t, d.DB, 2, "Nord pour Léa", 1, 2)
	if ids := destinatairesDe(t, s, e); !slices.Equal(ids, []int64{1, 2, 3}) {
		t.Fatalf("par groupe : %v", ids)
	}
	apptest.ArchiverGroupe(t, d.DB, g)
	if ids := destinatairesDe(t, s, e); !slices.Equal(ids, []int64{1, 2}) {
		t.Fatalf("groupe archivé : %v", ids)
	}
}

// TestBackOnlineAfterToldOffline: boitier.en_ligne is told only for a box
// whose boitier.hors_ligne was told, and once.
func TestBackOnlineAfterToldOffline(t *testing.T) {
	d := banc(t)
	configurerSMTP(t, d, nouveauFauxSMTP(t, false))
	s := nouveauService(d)
	s.delaiHorsLigne = 0
	ctx := context.Background()
	b := int64(4)
	enLigne := evenements.Evenement{Type: evenements.BoitierEnLigne, BoitierID: &b}
	envois := func() int { return compter(t, d, `SELECT COUNT(*) FROM envois WHERE evenement = 'boitier.en_ligne'`) }
	if err := s.recevoir(ctx, enLigne); err != nil {
		t.Fatal(err)
	}
	if n := envois(); n != 0 {
		t.Fatalf("%d sending(s) for a connection without a told outage", n)
	}
	if err := s.recevoir(ctx, evenements.Evenement{Type: evenements.BoitierHorsLigne, BoitierID: &b}); err != nil {
		t.Fatal(err)
	}
	if err := s.recevoir(ctx, enLigne); err != nil {
		t.Fatal(err)
	}
	n := envois()
	if n == 0 {
		t.Fatal("no sending for a box back after a told outage")
	}
	if err := s.recevoir(ctx, enLigne); err != nil {
		t.Fatal(err)
	}
	if envois() != n {
		t.Fatal("told back twice")
	}
	// A hub restarted during the outage no longer knows it told so: the
	// time away says it.
	s.delaiHorsLigne = 2 * time.Minute
	court := evenements.Evenement{Type: evenements.BoitierEnLigne, BoitierID: &b, Detail: map[string]string{"absent": "30"}}
	if err := s.recevoir(ctx, court); err != nil {
		t.Fatal(err)
	}
	if envois() != n {
		t.Fatal("told back after a short absence")
	}
	long := evenements.Evenement{Type: evenements.BoitierEnLigne, BoitierID: &b, Detail: map[string]string{"absent": "3600"}}
	if err := s.recevoir(ctx, long); err != nil {
		t.Fatal(err)
	}
	if envois() == n {
		t.Fatal("no sending after a long absence")
	}
}
