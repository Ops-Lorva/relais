package executions

import (
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/lignes"
)

// execSur inscrit une exécution du boîtier sur la connexion et rend son id.
func (b *banc) execSur(id string, boitier int64, connexion string) string {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`INSERT INTO executions (id, boitier_id, script_id, slug, version, local, origine, connexion, etat, etapes, debut)
		VALUES (?, ?, ?, 'maj', '1.0.0', 0, 'hub', ?, ?, '[]', 1)`, id, boitier, scriptMaj, connexion, EtatEnCours); err != nil {
		b.t.Fatal(err)
	}
	return id
}

// TestAlerteNonRevenu : un @alerte publie equipement.non_revenu, avec la
// connexion de l'exécution, son nom affiché et le message ; aucun id
// d'équipement. Une exécution d'un autre boîtier ne publie rien.
func TestAlerteNonRevenu(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`UPDATE ports_console SET nom_lu = 'sw-coeur' WHERE boitier_id = 1 AND port_id = 'console1'`); err != nil {
		t.Fatal(err)
	}
	id := b.execSur("h-00a1", 1, "console:console1")
	b.recevoir(1, agentproto.TExecutionDonnees, agentproto.ExecutionDonnees{ID: id, Partie: 1, Derniere: true,
		Lignes: []lignes.Ligne{ligne(t, `@alerte niveau=erreur message="pas revenu après 20 min"`)}})
	l := b.evenements(evenements.EquipementNonRevenu, 1)
	if len(l) != 1 {
		t.Fatalf("%d alertes", len(l))
	}
	e := l[0]
	if e.BoitierID == nil || *e.BoitierID != 1 || e.Detail["connexion"] != "console:console1" || e.Detail["nom"] != "sw-coeur" ||
		e.Detail["message"] != "pas revenu après 20 min" {
		t.Fatalf("événement %+v", e)
	}
	if _, ok := e.Detail["equipement"]; ok {
		t.Fatalf("id d'équipement dans le détail : %+v", e.Detail)
	}
	// Exécution d'un autre boîtier : ignorée.
	b.recevoir(2, agentproto.TExecutionDonnees, agentproto.ExecutionDonnees{ID: id, Partie: 2, Derniere: true,
		Lignes: []lignes.Ligne{ligne(t, `@alerte niveau=erreur message="usurpée"`)}})
	if l := b.evenements(evenements.EquipementNonRevenu, 2); len(l) != 1 {
		t.Fatalf("%d alertes après une exécution d'un autre boîtier", len(l))
	}
}

// comptes rend le nombre de lignes de chaque table de la base.
func (b *banc) comptes() map[string]int {
	b.t.Helper()
	rows, err := b.d.DB.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		b.t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	c := map[string]int{}
	for _, n := range tables {
		var x int
		if err := b.d.DB.QueryRow(`SELECT COUNT(*) FROM "` + n + `"`).Scan(&x); err != nil {
			b.t.Fatal(err)
		}
		c[n] = x
	}
	return c
}

// TestLignesInventaireIgnorees : les lignes d'inventaire qu'un agent
// 0.6.1 envoie encore (@equipement, @interface, @vlan, @voisin,
// @stockage, @fichier) sont reçues sans erreur et n'écrivent rien en
// base ; aucun événement n'est publié.
func TestLignesInventaireIgnorees(t *testing.T) {
	b := nouveauBanc(t)
	id := b.execSur("h-00b1", 1, "console:console1")
	avant := b.comptes()
	var l []lignes.Ligne
	for _, s := range []string{
		`@equipement serie=FOC9 modele=WS-C2960X-24PS-L version=15.2(7)E9 nom=sw-neuf`,
		`@interface nom=Gi1/0/1 etat=connected`,
		`@vlan id=30 nom=Caméras`,
		`@voisin nom=sw-b adresse=192.0.2.9 protocole=cdp`,
		`@stockage fs=flash: total=120000000 libre=20000000`,
		`@fichier fs=flash: nom=c2960x.bin taille=26000000 etat=en_service`,
	} {
		l = append(l, ligne(t, s))
	}
	b.recevoir(1, agentproto.TExecutionDonnees, agentproto.ExecutionDonnees{ID: id, Partie: 1, Derniere: true, Lignes: l})
	// Message illisible ou trop gros : ignoré aussi.
	b.fa.Recevoir(1, agentproto.Message{Type: agentproto.TExecutionDonnees, Data: []byte(`{"id":`)})
	b.recevoir(1, agentproto.TExecutionDonnees, agentproto.ExecutionDonnees{ID: id, Partie: 2, Lignes: make([]lignes.Ligne, lignes.ParExecutionMax+1)})
	apres := b.comptes()
	for n, x := range avant {
		if apres[n] != x {
			t.Errorf("table %s : %d lignes, %d avant", n, apres[n], x)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.evs {
		if strings.HasPrefix(string(e.Type), "equipement.") {
			t.Fatalf("événement %+v", e)
		}
	}
}
