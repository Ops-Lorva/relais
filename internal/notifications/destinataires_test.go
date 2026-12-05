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

// destinatairesDe rend les ids des utilisateurs à qui l'événement est
// envoyé par mail.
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

// TestTechnicienAutreSite : un événement de site ne va qu'aux admins et
// aux techniciens qui voient le site courant du boîtier.
func TestTechnicienAutreSite(t *testing.T) {
	d := banc(t)
	s := nouveauService(d)
	b := int64(4)
	e := evenements.Evenement{Type: evenements.BoitierTechnicien, BoitierID: &b}
	if ids := destinatairesDe(t, s, e); !slices.Equal(ids, []int64{1, 2}) {
		t.Errorf("Relais-04 (Clinique Nord) : %v", ids)
	}
	// Le boîtier change de site : c'est le site courant qui compte.
	d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 4`)
	if ids := destinatairesDe(t, s, e); !slices.Equal(ids, []int64{1, 3}) {
		t.Errorf("Relais-04 (Cabinet Est) : %v", ids)
	}
	// Un événement d'admin ne va jamais à un technicien ; un désactivé ne
	// reçoit rien.
	if ids := destinatairesDe(t, s, evenements.Evenement{Type: evenements.BoitierAppaire, BoitierID: &b}); !slices.Equal(ids, []int64{1}) {
		t.Errorf("appairage : %v", ids)
	}
	d.DB.Exec(`UPDATE utilisateurs SET actif = 0, desactive_le = 1 WHERE id = 3`)
	if ids := destinatairesDe(t, s, e); !slices.Equal(ids, []int64{1}) {
		t.Errorf("Marc désactivé : %v", ids)
	}
	// Par mail : Léa ne reçoit rien pour Relais-02.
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

// TestSecuriteObligatoire : compte.securite va au seul sujet, même
// décoché ; il ne se décoche pas.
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
	// Léa a tout décoché : plus rien d'autre.
	b := int64(4)
	if ids := destinatairesDe(t, s, evenements.Evenement{Type: evenements.BoitierTechnicien, BoitierID: &b}); slices.Contains(ids, 2) {
		t.Errorf("Léa reçoit encore : %v", ids)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM abonnements WHERE utilisateur_id = 2 AND evenement = 'compte.securite' AND actif = 1`); n != 1 {
		t.Error("compte.securite décoché en base")
	}
}

// TestHorsLigneRetabli : boitier.hors_ligne attend ; rien ne part si le
// boîtier est revenu entre-temps.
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

// TestParDefaut : sans choix, les abonnements suivent le catalogue ; les
// messages sont dans la langue de chaque destinataire.
func TestParDefaut(t *testing.T) {
	d := banc(t)
	s := nouveauService(d)
	b := int64(4)
	if ids := destinatairesDe(t, s, evenements.Evenement{Type: evenements.BoitierEnLigne, BoitierID: &b}); len(ids) != 0 {
		t.Errorf("boitier.en_ligne (non par défaut) : %v", ids)
	}
	if err := EcrireAbonnements(context.Background(), d, bruno, []evenements.Type{evenements.BoitierEnLigne}); err != nil {
		t.Fatal(err)
	}
	if ids := destinatairesDe(t, s, evenements.Evenement{Type: evenements.BoitierEnLigne, BoitierID: &b}); !slices.Equal(ids, []int64{1}) {
		t.Errorf("boitier.en_ligne choisi : %v", ids)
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

// TestEvenementsInternes : utilisateur.droits et utilisateur.cle_retiree
// ne partent jamais, ni par mail ni par webhook, même inscrits à la main
// dans une cible.
func TestEvenementsInternes(t *testing.T) {
	d := banc(t)
	s := nouveauService(d)
	configurerSMTP(t, d, nouveauFauxSMTP(t, false))
	webhook(t, d, "Tout", "json", "https://hooks.example.test/x", evenements.BoitierTechnicien)
	if _, err := d.DB.Exec(`UPDATE webhooks SET evenements = ?`,
		joindre([]evenements.Type{evenements.UtilisateurDroits, evenements.UtilisateurCleRetiree})); err != nil {
		t.Fatal(err)
	}
	lea := int64(2)
	for _, typ := range []evenements.Type{evenements.UtilisateurDroits, evenements.UtilisateurCleRetiree} {
		e := evenements.Evenement{Type: typ, SujetID: &lea, Detail: map[string]string{"empreinte": "SHA256:x"}}
		if err := s.recevoir(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM envois`); n != 0 {
		t.Errorf("%d envoi(s)", n)
	}
}

// TestDestinatairesParGroupe : Marc (Cabinet Est) reçoit l'événement d'un
// boîtier de la Clinique Nord quand un groupe lui ouvre ce site ; Léa,
// qui l'a en direct et par groupe, n'est comptée qu'une fois ; le groupe
// archivé, Marc ne reçoit plus rien.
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
