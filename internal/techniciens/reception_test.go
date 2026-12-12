package techniciens

import (
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// ligneJournal is a log row read by the tests.
type ligneJournal struct {
	acteurID  sql.NullInt64
	acteur    string
	boitierID sql.NullInt64
	action    string
	detail    string
}

func lignesJournal(t *testing.T, d *app.Deps, prefixe string) []ligneJournal {
	t.Helper()
	rows, err := d.DB.Query(`SELECT acteur_id, acteur, boitier_id, action, detail FROM journal WHERE action LIKE ? ORDER BY id`, prefixe+"%")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lignes []ligneJournal
	for rows.Next() {
		var l ligneJournal
		if err := rows.Scan(&l.acteurID, &l.acteur, &l.boitierID, &l.action, &l.detail); err != nil {
			t.Fatal(err)
		}
		lignes = append(lignes, l)
	}
	return lignes
}

// ecouter returns a function that waits briefly then returns the events
// of the given type published on the bus.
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

func message(t *testing.T, mt agentproto.ModeTechnicien) agentproto.Message {
	t.Helper()
	m, err := agentproto.Nouveau(agentproto.TTechnicien, mt)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// preparer returns a plugged-in service, an online box on the Nord site
// and Léa, admin, with a PIN.
func preparer(t *testing.T) (*app.Deps, *apptest.FauxAgents, int64, *app.Utilisateur) {
	t.Helper()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	nord := creerSite(t, d, "Nord")
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	choisir(t, d, lea, "58392040")
	boitier := creerBoitier(t, d, "Relais-04", &nord)
	nouveauService(d).brancher()
	agents.Connecter(boitier)
	return d, agents, boitier, lea
}

func TestModeTechnicienJournal(t *testing.T) {
	d, agents, boitier, lea := preparer(t)
	evts := ecouter(d, evenements.BoitierTechnicien)
	if _, err := d.DB.Exec(`INSERT INTO reglages (cle, valeur, chiffre) VALUES ('fuseau', 'America/Chicago', 0)`); err != nil {
		t.Fatal(err)
	}
	quand := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC).Unix()
	agents.Recevoir(boitier, message(t, agentproto.ModeTechnicien{
		UtilisateurID: lea.ID, Identifiant: "lea", Nom: "Quelqu'un d'autre", Action: "entree", Origine: "ssh", Quand: quand,
	}))
	agents.Recevoir(boitier, message(t, agentproto.ModeTechnicien{
		UtilisateurID: lea.ID, Identifiant: "LEA", Nom: "Léa", Action: "sortie", Origine: "local", Quand: quand + 60,
	}))
	lignes := lignesJournal(t, d, "journal.technician_mode")
	if len(lignes) != 2 {
		t.Fatalf("journal : %+v", lignes)
	}
	for i, action := range []string{"journal.technician_mode_on", "journal.technician_mode_off"} {
		l := lignes[i]
		if l.action != action || l.acteurID.Int64 != lea.ID || l.acteur != "Léa" || l.boitierID.Int64 != boitier {
			t.Errorf("ligne %d : %+v", i, l)
		}
		if !i18n.Connue(action) {
			t.Errorf("clé %q absente des catalogues", action)
		}
	}
	if !strings.Contains(lignes[0].detail, "ssh") || !strings.Contains(lignes[0].detail, "2026-12-03 04:00:00 CST") {
		t.Errorf("détail : %q", lignes[0].detail)
	}
	recus := evts()
	if len(recus) != 2 || *recus[0].BoitierID != boitier || *recus[0].SujetID != lea.ID || recus[0].Acteur != "Léa" {
		t.Errorf("événements : %+v", recus)
	}
}

func TestTechnicienHorsListe(t *testing.T) {
	d, agents, boitier, lea := preparer(t)
	sud := creerSite(t, d, "Sud")
	sam := creerUtilisateur(t, d, "sam@example.test", "Sam", "technicien", false, sud)
	choisir(t, d, sam, "58392041")
	evts := ecouter(d, evenements.BoitierTechnicien)
	for _, mt := range []agentproto.ModeTechnicien{
		{UtilisateurID: sam.ID, Identifiant: "sam", Action: "entree", Origine: "ssh"},   // other site
		{UtilisateurID: 999, Identifiant: "fantome", Action: "entree", Origine: "ssh"},  // unknown
		{UtilisateurID: lea.ID, Identifiant: "sam", Action: "entree", Origine: "local"}, // someone else's identifier
	} {
		agents.Recevoir(boitier, message(t, mt))
	}
	if n := len(lignesJournal(t, d, "journal.technician_mode")); n != 0 {
		t.Errorf("%d entrées journalisées pour des techniciens hors liste", n)
	}
	lignes := lignesJournal(t, d, "journal.technician_unknown")
	if len(lignes) != 3 {
		t.Fatalf("journal : %+v", lignes)
	}
	if lignes[1].acteurID.Valid || lignes[1].boitierID.Int64 != boitier || !strings.Contains(lignes[1].detail, "999") {
		t.Errorf("ligne inconnue : %+v", lignes[1])
	}
	if !i18n.Connue("journal.technician_unknown") {
		t.Error("clé journal.technician_unknown absente des catalogues")
	}
	if n := len(evts()); n != 0 {
		t.Errorf("%d événements pour des techniciens hors liste", n)
	}
}

func TestTroisRefus(t *testing.T) {
	d, agents, boitier, lea := preparer(t)
	evts := ecouter(d, evenements.BoitierPINRefuse)
	refus := func(identifiant string) {
		agents.Recevoir(boitier, message(t, agentproto.ModeTechnicien{Identifiant: identifiant, Action: "refus", Origine: "ssh"}))
	}
	// Three different identifiers: no event.
	refus("a1")
	refus("a2")
	refus("a3")
	if n := len(evts()); n != 0 {
		t.Fatalf("%d événements pour trois identifiants différents", n)
	}
	// A success resets the run to zero.
	refus("lea")
	refus("lea")
	agents.Recevoir(boitier, message(t, agentproto.ModeTechnicien{UtilisateurID: lea.ID, Identifiant: "lea", Action: "entree", Origine: "ssh"}))
	refus("lea")
	refus("Lea")
	if n := len(evts()); n != 0 {
		t.Fatalf("%d événements avant le troisième refus de suite", n)
	}
	refus("lea")
	recus := evts()
	if len(recus) != 1 || *recus[0].BoitierID != boitier || recus[0].Detail["identifiant"] != "lea" {
		t.Fatalf("événements : %+v", recus)
	}

	lignes := lignesJournal(t, d, "journal.technician_pin_refused")
	if len(lignes) != 8 {
		t.Fatalf("%d refus journalisés, 8 attendus", len(lignes))
	}
	if l := lignes[0]; l.acteurID.Valid || l.acteur != "Relais-04" || !strings.Contains(l.detail, "a1") {
		t.Errorf("refus inconnu : %+v", l)
	}
	if l := lignes[7]; l.acteurID.Int64 != lea.ID || l.acteur != "Léa" || l.boitierID.Int64 != boitier {
		t.Errorf("refus rattaché : %+v", l)
	}
	if !i18n.Connue("journal.technician_pin_refused") || !i18n.Connue("journal.pin_renewed") || !i18n.Connue("journal.pin_chosen") {
		t.Error("clés de refus ou de PIN absentes des catalogues")
	}
}

// preparerService is preparer with the service itself, and its clock
// moved by the returned function.
func preparerService(t *testing.T) (*service, *apptest.FauxAgents, int64, *app.Utilisateur, func(time.Duration)) {
	t.Helper()
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	nord := creerSite(t, d, "Nord")
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	choisir(t, d, lea, "58392040")
	boitier := creerBoitier(t, d, "Relais-04", &nord)
	s := nouveauService(d)
	var decale time.Duration
	s.maintenant = func() time.Time { return time.Now().Add(decale) }
	s.brancher()
	agents.Connecter(boitier)
	return s, agents, boitier, lea, func(de time.Duration) { decale += de }
}

// TestBoxEventsBudget: a box that sends technician messages in a loop
// gets at most budgetEvenements events of each type published per
// window; the surplus is told by the first event of the next window.
func TestBoxEventsBudget(t *testing.T) {
	s, agents, boitier, lea, avancer := preparerService(t)
	entrees := ecouter(s.d, evenements.BoitierTechnicien)
	alertes := ecouter(s.d, evenements.BoitierPINRefuse)
	for range 100 {
		agents.Recevoir(boitier, message(t, agentproto.ModeTechnicien{UtilisateurID: lea.ID, Identifiant: "lea", Action: "entree", Origine: "ssh"}))
	}
	for range 3 * 100 {
		agents.Recevoir(boitier, message(t, agentproto.ModeTechnicien{Identifiant: "lea", Action: "refus", Origine: "ssh"}))
	}
	if n := len(entrees()); n != budgetEvenements {
		t.Fatalf("%d boitier.technicien published, %d expected", n, budgetEvenements)
	}
	if n := len(alertes()); n != budgetEvenements {
		t.Fatalf("%d boitier.pin_refuse published, %d expected", n, budgetEvenements)
	}
	// Every message is still in the journal.
	if n := len(lignesJournal(t, s.d, "journal.technician_mode_on")); n != 100 {
		t.Fatalf("%d entries in the journal", n)
	}
	avancer(budgetFenetre)
	agents.Recevoir(boitier, message(t, agentproto.ModeTechnicien{UtilisateurID: lea.ID, Identifiant: "lea", Action: "sortie", Origine: "ssh"}))
	recus := entrees()
	if len(recus) != budgetEvenements+1 || recus[budgetEvenements].Detail["held_back"] != "95" {
		t.Fatalf("event after the window: %+v", recus[len(recus)-1])
	}
}

// TestRefusalRunsBounded: identifiers made up by a box do not grow the
// table of refusal runs without bound.
func TestRefusalRunsBounded(t *testing.T) {
	s, agents, boitier, _, _ := preparerService(t)
	for i := range 3 * refusParBoitier {
		agents.Recevoir(boitier, message(t, agentproto.ModeTechnicien{Identifiant: fmt.Sprintf("x%d", i), Action: "refus", Origine: "ssh"}))
	}
	s.mu.Lock()
	n := len(s.refus[boitier])
	s.mu.Unlock()
	if n > refusParBoitier {
		t.Fatalf("%d runs kept for one box, at most %d expected", n, refusParBoitier)
	}
}
