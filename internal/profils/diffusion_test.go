package profils

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

// envois rend les messages de type typ envoyés au boîtier.
func envois(t *testing.T, d *app.Deps, boitierID int64, typ string) []agentproto.Message {
	t.Helper()
	var ms []agentproto.Message
	for _, e := range d.Agents.(*apptest.FauxAgents).Envois() {
		if e.BoitierID == boitierID && e.Message.Type == typ {
			ms = append(ms, e.Message)
		}
	}
	return ms
}

func listesEnvoyees(t *testing.T, d *app.Deps, boitierID int64) []agentproto.Profils {
	t.Helper()
	var ls []agentproto.Profils
	for _, m := range envois(t, d, boitierID, agentproto.TProfils) {
		var l agentproto.Profils
		if err := m.Lire(&l); err != nil {
			t.Fatal(err)
		}
		ls = append(ls, l)
	}
	return ls
}

func nomsProfils(l agentproto.Profils) []string {
	var n []string
	for _, p := range l.Liste {
		n = append(n, p.Nom)
	}
	return n
}

func message(t *testing.T, typ string, v any) agentproto.Message {
	t.Helper()
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func ecouter(d *app.Deps, typ evenements.Type) func() []evenements.Evenement {
	var mu sync.Mutex
	var recus []evenements.Evenement
	d.Evenements.Abonner(func(e evenements.Evenement) {
		if e.Type == typ {
			mu.Lock()
			recus = append(recus, e)
			mu.Unlock()
		}
	})
	return func() []evenements.Evenement {
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		return append([]evenements.Evenement(nil), recus...)
	}
}

func TestBoitierDeplaceRecoitModeles(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	ada := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", true)
	nord, sud := creerSite(t, d, "Nord"), creerSite(t, d, "Sud")
	Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &nord}, 0, profilFixe("Nord-atelier", "192.0.2.10"), "hub")
	Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &sud}, 0, profilFixe("Sud-atelier", "198.51.100.10"), "hub")
	boitier := creerBoitier(t, d, "Relais-01", &nord)

	s := nouveauService(d)
	s.brancher()
	agents.Connecter(boitier)
	ls := listesEnvoyees(t, d, boitier)
	if len(ls) != 1 || !egales(nomsProfils(ls[0]), []string{"Nord-atelier"}) || ls[0].Version != 1 {
		t.Fatalf("à la connexion : %+v", ls)
	}
	agents.Recevoir(boitier, message(t, agentproto.TProfilsOK, agentproto.ProfilsOK{Version: 1}))
	s.tour(ctx)
	if n := len(listesEnvoyees(t, d, boitier)); n != 1 {
		t.Fatalf("%d envois d'une liste acquittée", n)
	}

	if _, err := d.DB.Exec(`UPDATE boitiers SET site_id = ? WHERE id = ?`, sud, boitier); err != nil {
		t.Fatal(err)
	}
	s.tour(ctx)
	ls = listesEnvoyees(t, d, boitier)
	if len(ls) != 2 || !egales(nomsProfils(ls[1]), []string{"Sud-atelier"}) || ls[1].Version != 2 {
		t.Fatalf("après déplacement : %+v", ls)
	}
	// Un modèle ajouté au site part tout de suite.
	Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &sud}, 0, profilFixe("Sud-bureau", "198.51.100.20"), "hub")
	ls = listesEnvoyees(t, d, boitier)
	if len(ls) != 3 || !egales(nomsProfils(ls[2]), []string{"Sud-atelier", "Sud-bureau"}) {
		t.Fatalf("après ajout d'un modèle : %+v", ls)
	}
}

func TestProfilLocalRemonte(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	ada := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", true)
	nord := creerSite(t, d, "Nord")
	Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &nord}, 0, profilFixe("Atelier", "192.0.2.10"), "hub")
	boitier := creerBoitier(t, d, "Relais-01", &nord)
	nouveauService(d).brancher()
	agents.Connecter(boitier)

	// Le modèle modifié sur le boîtier devient un profil du boîtier.
	p := profilFixe("Atelier", "192.0.2.99")
	p.Version = 1
	agents.Recevoir(boitier, message(t, agentproto.TProfilLocal, p))
	// Un profil créé sur le boîtier.
	agents.Recevoir(boitier, message(t, agentproto.TProfilLocal, profilFixe("Chantier", "203.0.113.10")))
	// Un profil invalide est refusé.
	agents.Recevoir(boitier, message(t, agentproto.TProfilLocal, agentproto.Profil{Nom: "x;reboot"}))

	modeles, _ := ModelesDuSite(ctx, d, nord)
	if len(modeles) != 1 || modeles[0].Profil.Interfaces[0].Adresses[0] != "192.0.2.10/24" {
		t.Fatalf("modèle du site modifié par un boîtier : %+v", modeles)
	}
	propres, _ := ProfilsDuBoitier(ctx, d, boitier)
	if !egales(noms(propres), []string{"Atelier", "Chantier"}) {
		t.Fatalf("profils du boîtier : %v", noms(propres))
	}
	for _, l := range propres {
		if l.Origine != "boitier" {
			t.Errorf("%s : origine %q", l.Profil.Nom, l.Origine)
		}
	}
	ls, _, _ := Liste(ctx, d, boitier)
	if len(ls) != 2 || ls[0].Profil.Interfaces[0].Adresses[0] != "192.0.2.99/24" {
		t.Fatalf("liste : %+v", ls)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'profiles.audit.saved' AND acteur = 'Relais-01' AND acteur_id IS NULL`); n != 2 {
		t.Errorf("%d enregistrements journalisés au nom du boîtier", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'profiles.audit.local_refused'`); n != 1 {
		t.Errorf("refus non journalisé")
	}
}

func TestConflitBoitierGagne(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	ada := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", true)
	boitier := creerBoitier(t, d, "Relais-01", nil)
	v1, _ := Enregistrer(ctx, d, acteur(ada), Cible{BoitierID: &boitier}, 0, profilFixe("Atelier", "192.0.2.10"), "hub")
	nouveauService(d).brancher()

	// Pendant la coupure : Ada passe le profil en v2 sur le hub, le
	// boîtier modifie sa v1.
	if _, err := Enregistrer(ctx, d, acteur(ada), Cible{BoitierID: &boitier}, v1.ID, profilFixe("Atelier", "192.0.2.20"), "hub"); err != nil {
		t.Fatal(err)
	}
	local := profilFixe("Atelier", "192.0.2.30")
	local.Version = 1
	agents.Connecter(boitier)
	agents.Recevoir(boitier, message(t, agentproto.TProfilLocal, local))

	propres, _ := ProfilsDuBoitier(ctx, d, boitier)
	if len(propres) != 1 || propres[0].Profil.Interfaces[0].Adresses[0] != "192.0.2.30/24" || propres[0].Profil.Version != 3 {
		t.Fatalf("la version du boîtier n'a pas gagné : %+v", propres)
	}
	var detail string
	if err := d.DB.QueryRow(`SELECT detail FROM journal WHERE action = 'profiles.audit.conflict' AND boitier_id = ?`, boitier).Scan(&detail); err != nil {
		t.Fatalf("conflit non journalisé : %v", err)
	}
	if !strings.Contains(detail, "Atelier") {
		t.Errorf("détail %q", detail)
	}
	// La nouvelle liste part au boîtier.
	ls := listesEnvoyees(t, d, boitier)
	if len(ls) == 0 || ls[len(ls)-1].Liste[0].Version != 3 {
		t.Errorf("listes : %+v", ls)
	}
}

func TestActiverADistance(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	ada := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", true)
	boitier := creerBoitier(t, d, "Relais-01", nil)
	Enregistrer(ctx, d, acteur(ada), Cible{BoitierID: &boitier}, 0, profilFixe("Atelier", "192.0.2.10"), "hub")

	if err := Activer(ctx, d, acteur(ada), boitier, "Atelier"); err == nil {
		t.Error("activation d'un boîtier hors ligne acceptée")
	}
	agents.Connecter(boitier)
	if err := Activer(ctx, d, acteur(ada), boitier, "Inconnu"); err != ErrIntrouvable {
		t.Errorf("profil inconnu : %v", err)
	}
	avant := time.Now().Unix()
	if err := Activer(ctx, d, acteur(ada), boitier, "Atelier"); err != nil {
		t.Fatal(err)
	}
	ms := envois(t, d, boitier, agentproto.TProfilActiver)
	if len(ms) != 1 {
		t.Fatalf("%d demandes", len(ms))
	}
	var a agentproto.ProfilActiver
	ms[0].Lire(&a)
	if a.Nom != "Atelier" || a.Confirmation != "hub" || a.Demande < avant {
		t.Errorf("demande %+v", a)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'profiles.audit.activated' AND acteur_id = ?`, ada.ID); n != 1 {
		t.Errorf("activation non journalisée")
	}
}

func TestEtatRetour(t *testing.T) {
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	boitier := creerBoitier(t, d, "Relais-01", nil)
	nouveauService(d).brancher()
	agents.Connecter(boitier)
	evts := ecouter(d, evenements.BoitierProfilRetour)

	agents.Recevoir(boitier, message(t, agentproto.TProfilEtat, agentproto.ProfilEtat{Nom: "Atelier", Etat: "essai", Depuis: 1796227200, Precedent: "DHCP"}))
	var actif, etat string
	d.DB.QueryRow(`SELECT profil_actif, profil_etat FROM boitiers WHERE id = ?`, boitier).Scan(&actif, &etat)
	if actif != "Atelier" || etat != "essai" {
		t.Fatalf("essai : %q %q", actif, etat)
	}
	agents.Recevoir(boitier, message(t, agentproto.TProfilEtat, agentproto.ProfilEtat{Nom: "Atelier", Etat: "retour", Raison: "passerelle injoignable", Depuis: 1796227290, Precedent: "DHCP"}))
	var le int64
	d.DB.QueryRow(`SELECT profil_actif, profil_etat, profil_etat_le FROM boitiers WHERE id = ?`, boitier).Scan(&actif, &etat, &le)
	if actif != "DHCP" || etat != "retour" || le != 1796227290 {
		t.Fatalf("retour : %q %q %d", actif, etat, le)
	}
	recus := evts()
	if len(recus) != 1 || *recus[0].BoitierID != boitier || recus[0].Detail["raison"] != "passerelle injoignable" {
		t.Fatalf("événements : %+v", recus)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'profiles.audit.retour' AND detail LIKE '%passerelle injoignable%'`); n != 1 {
		t.Error("retour non journalisé")
	}
}

func TestPretAPartir(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	ada := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", true)
	boitier := creerBoitier(t, d, "Relais-01", nil)
	handshakes := map[int64]time.Time{}
	avant := dernierHandshake
	dernierHandshake = func(_ *app.Deps, id int64) time.Time { return handshakes[id] }
	defer func() { dernierHandshake = avant }()

	verifier := func(etape string, veut ...string) {
		t.Helper()
		manque, err := PretAPartir(ctx, d, boitier)
		if err != nil {
			t.Fatal(err)
		}
		if !egales(manque, veut) {
			t.Errorf("%s : manque %v, %v attendu", etape, manque, veut)
		}
	}
	verifier("neuf", ManqueTunnel, ManqueSite, ManqueProfil, ManquePrevu, ManqueReglages)
	handshakes[boitier] = time.Now().Add(-4 * time.Minute)
	verifier("handshake ancien", ManqueTunnel, ManqueSite, ManqueProfil, ManquePrevu, ManqueReglages)
	handshakes[boitier] = time.Now().Add(-time.Minute)
	verifier("tunnel actif", ManqueSite, ManqueProfil, ManquePrevu, ManqueReglages)
	// Au Bureau (site par défaut) : pas encore de site client.
	apptest.SiteParDefaut(t, d.DB, 90, "Bureau")
	d.DB.Exec(`UPDATE boitiers SET site_id = 90 WHERE id = ?`, boitier)
	verifier("au Bureau", ManqueSite, ManqueProfil, ManquePrevu, ManqueReglages)
	nord := creerSite(t, d, "Nord")
	d.DB.Exec(`UPDATE boitiers SET site_id = ? WHERE id = ?`, nord, boitier)
	verifier("site choisi", ManqueProfil, ManquePrevu, ManqueReglages)
	Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &nord}, 0, profilFixe("Atelier", "192.0.2.10"), "hub")
	verifier("modèle du site", ManquePrevu, ManqueReglages)
	if err := ChoisirPrevu(ctx, d, acteur(ada), boitier, "Inconnu"); err != ErrIntrouvable {
		t.Errorf("prévu inconnu : %v", err)
	}
	if err := ChoisirPrevu(ctx, d, acteur(ada), boitier, "Atelier"); err != nil {
		t.Fatal(err)
	}
	verifier("prévu choisi", ManqueReglages)
	d.DB.Exec(`UPDATE boitiers SET reglages_appliques = 1, reglages_erreur = 'nft : échec' WHERE id = ?`, boitier)
	verifier("réglages en erreur", ManqueReglages)
	d.DB.Exec(`UPDATE boitiers SET reglages_erreur = NULL WHERE id = ?`, boitier)
	verifier("prêt")
	// NTP absent (agent 0.7 : remonté comme erreur) : un avertissement, le
	// boîtier reste prêt.
	courants, _ := reglages.Courants(ctx, d)
	if err := reglages.NoterEtat(ctx, d, boitier, agentproto.Etat{Reglages: &agentproto.EtatReglages{
		Version: courants.Version, Applique: true, Erreur: "NTP : service absent"}}); err != nil {
		t.Fatal(err)
	}
	verifier("NTP absent")
	// Wi‑Fi de gestion coupé volontairement : aucun point d'accès actif,
	// le boîtier reste prêt.
	d.DB.Exec(`UPDATE boitiers SET wifi_gestion = 0, wifi_desactive = 1, wifi_ssid = NULL WHERE id = ?`, boitier)
	verifier("Wi‑Fi de gestion coupé")
}
