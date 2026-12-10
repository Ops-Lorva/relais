package clesssh

import (
	"database/sql"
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

// ligneJournal is a log line read by the tests.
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

func connexion(t *testing.T, c agentproto.SSHConnexion) agentproto.Message {
	t.Helper()
	m, err := agentproto.Nouveau(agentproto.TSSHConnexion, c)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type ligneConnexion struct {
	boitierID, utilisateurID sql.NullInt64
	empreinte, origine       string
	action                   string
	quand, recuLe            int64
}

func lignesConnexions(t *testing.T, d *app.Deps) []ligneConnexion {
	t.Helper()
	rows, err := d.DB.Query(`SELECT boitier_id, utilisateur_id, empreinte, origine, action, quand, recu_le FROM connexions_ssh ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lignes []ligneConnexion
	for rows.Next() {
		var l ligneConnexion
		if err := rows.Scan(&l.boitierID, &l.utilisateurID, &l.empreinte, &l.origine, &l.action, &l.quand, &l.recuLe); err != nil {
			t.Fatal(err)
		}
		lignes = append(lignes, l)
	}
	return lignes
}

func TestConnexionJournalisee(t *testing.T) {
	d := apptest.Deps(t)
	agents := d.Agents.(*apptest.FauxAgents)
	nord := creerSite(t, d, "Nord")
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	marc := creerUtilisateur(t, d, "marc@example.test", "Marc", "technicien", true)
	_, empreinte := ajouterCle(t, d, lea)
	boitier := creerBoitier(t, d, "Relais-04", &nord)
	nouveauService(d).brancher()
	agents.Connecter(boitier)
	evts := ecouter(d, evenements.BoitierSSH)
	if _, err := d.DB.Exec(`INSERT INTO reglages (cle, valeur, chiffre) VALUES ('fuseau', 'America/Chicago', 0)`); err != nil {
		t.Fatal(err)
	}

	quand := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC).Unix()
	for _, c := range []agentproto.SSHConnexion{
		{UtilisateurID: lea.ID, Empreinte: empreinte, Origine: "192.0.2.40", Action: "entree", Quand: quand},
		{UtilisateurID: lea.ID, Empreinte: empreinte, Origine: "192.0.2.40", Action: "sortie", Quand: quand + 60},
		{UtilisateurID: 0, Origine: "192.0.2.41", Action: "entree", Quand: quand + 120},                             // anonymous (milestone 3 agent)
		{UtilisateurID: marc.ID, Empreinte: empreinte, Origine: "192.0.2.42", Action: "entree", Quand: quand + 180}, // someone else's key
		{UtilisateurID: lea.ID, Empreinte: empreinte, Origine: "192.0.2.40", Action: "detruire", Quand: quand},      // unknown action
	} {
		agents.Recevoir(boitier, connexion(t, c))
	}

	lignes := lignesConnexions(t, d)
	if len(lignes) != 4 {
		t.Fatalf("connexions : %+v", lignes)
	}
	if l := lignes[0]; l.boitierID.Int64 != boitier || l.utilisateurID.Int64 != lea.ID || l.empreinte != empreinte ||
		l.origine != "192.0.2.40" || l.action != "entree" || l.quand != quand || l.recuLe == 0 {
		t.Errorf("connexion de Léa : %+v", l)
	}
	if l := lignes[3]; l.utilisateurID.Valid && l.utilisateurID.Int64 != 0 {
		t.Errorf("clé attribuée à tort : %+v", l)
	}

	journal := lignesJournal(t, d, "journal.ssh_")
	if len(journal) != 4 {
		t.Fatalf("journal : %+v", journal)
	}
	for i, action := range []string{"journal.ssh_login", "journal.ssh_logout", "journal.ssh_login", "journal.ssh_unknown"} {
		l := journal[i]
		if l.action != action || l.boitierID.Int64 != boitier {
			t.Errorf("ligne %d : %+v", i, l)
		}
		if !i18n.Connue(action) {
			t.Errorf("clé %q absente des catalogues", action)
		}
	}
	if l := journal[0]; l.acteurID.Int64 != lea.ID || l.acteur != "Léa" ||
		!strings.Contains(l.detail, "192.0.2.40") || !strings.Contains(l.detail, "2026-12-03 04:00:00 CST") {
		t.Errorf("entrée de Léa : %+v", l)
	}
	// Anonymous connection: in the tech account's name, without a user or a
	// "0" in the detail.
	if l := journal[2]; l.acteurID.Valid || l.acteur != "tech" || !strings.Contains(l.detail, "192.0.2.41") || strings.Contains(l.detail, " 0 ") {
		t.Errorf("connexion anonyme : %+v", l)
	}
	if l := journal[3]; l.acteurID.Valid || l.acteur != "Relais-04" {
		t.Errorf("clé attribuée à tort : %+v", l)
	}

	recus := evts()
	if len(recus) != 3 {
		t.Fatalf("événements : %+v", recus)
	}
	if e := recus[0]; *e.BoitierID != boitier || e.ActeurID == nil || *e.ActeurID != lea.ID || e.Acteur != "Léa" || e.Detail["origine"] != "192.0.2.40" {
		t.Errorf("événement de Léa : %+v", e)
	}
	if e := recus[1]; e.ActeurID != nil || e.Acteur != "tech" || e.Detail["origine"] != "192.0.2.41" {
		t.Errorf("événement anonyme : %+v", e)
	}
	if e := recus[2]; e.ActeurID != nil || e.Acteur != "" {
		t.Errorf("événement par une clé attribuée à tort : %+v", e)
	}
}
