package equipements

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/formulaire"
)

// valeurs rend les valeurs des options, dans l'ordre.
func valeurs(l []formulaire.Option) []string {
	var v []string
	for _, o := range l {
		v = append(v, o.Valeur)
	}
	return v
}

func indice(l []string, v string) int {
	for i, x := range l {
		if x == v {
			return i
		}
	}
	return -1
}

// TestConnexionsOrdre : ports console du boîtier, puis équipements du
// site joignables en SSH ou telnet, puis candidats « à identifier » (scan,
// voisins du boîtier, ajouts manuels) ; rien d'un autre site.
func TestConnexionsOrdre(t *testing.T) {
	b := nouveauBanc(t)
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW-COEUR adresse=192.0.2.2`)
	b.exec("h-2", 2, "console:console9")
	b.donnees(2, "h-2", 1, true, `@equipement serie=FOC2 nom=SW-EST adresse=198.51.100.2`)
	// Dernier scan du boîtier 1 (scellé), voisin LLDP du boîtier.
	scan, _ := json.Marshal(agentproto.ResultatOutil{Hotes: []agentproto.HoteScan{
		{IP: "192.0.2.30", Fabricant: "Cisco Systems", Ports: []int{22}, Banniere: "SSH-2.0-Cisco-1.25"},
		{IP: "192.0.2.31", Ports: []int{80}},
		{IP: "192.0.2.2", Ports: []int{22, 23}},
	}})
	scelle, err := b.d.Cles.Sceller(scan)
	if err != nil {
		t.Fatal(err)
	}
	reseau, _ := json.Marshal(agentproto.Reseau{Voisins: []agentproto.Voisin{{Nom: "AP-HALL", Adresse: "192.0.2.40", Protocole: "LLDP", Modele: "AIR-AP"}}})
	for _, q := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le, fini_le, resultat) VALUES ('o-1', 1, 'scan', '{}', 1, 2, ?)`, []any{scelle}},
		{`UPDATE boitiers SET reseau_json = ? WHERE id = 1`, []any{string(reseau)}},
		{`INSERT INTO candidats (site_id, adresse, nom, source, ajoute_par, vu_le) VALUES (1, '192.0.2.50', 'baie C', 'manuel', 1, 1)`, nil},
	} {
		if _, err := b.d.DB.Exec(q.q, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	l, err := Connexions(context.Background(), b.d, lea, 1)
	if err != nil {
		t.Fatal(err)
	}
	v := valeurs(l)
	ordre := []string{"console:console1", "console:console2", "ssh:192.0.2.2", "ssh:192.0.2.30", "ssh:192.0.2.40", "ssh:192.0.2.50", "telnet:192.0.2.50"}
	for i := 1; i < len(ordre); i++ {
		if a, c := indice(v, ordre[i-1]), indice(v, ordre[i]); a < 0 || c < 0 || a > c {
			t.Fatalf("ordre %v : %s (%d) avant %s (%d)", v, ordre[i-1], a, ordre[i], c)
		}
	}
	for _, x := range []string{"ssh:192.0.2.31", "telnet:192.0.2.30", "ssh:198.51.100.2"} {
		if indice(v, x) >= 0 {
			t.Errorf("%s proposé : %v", x, v)
		}
	}
	if l[0].Groupe == "" || l[0].Groupe == l[indice(v, "ssh:192.0.2.2")].Groupe || l[indice(v, "ssh:192.0.2.2")].Groupe == l[indice(v, "ssh:192.0.2.30")].Groupe {
		t.Errorf("groupes %+v", l)
	}
	if !strings.Contains(l[indice(v, "ssh:192.0.2.2")].Libelle, "SW-COEUR") {
		t.Errorf("libellé %+v", l[indice(v, "ssh:192.0.2.2")])
	}
	// L'hôte du scan déjà connu comme équipement n'est pas un candidat.
	if n := b.entier(`SELECT COUNT(*) FROM candidats WHERE adresse = '192.0.2.2'`); n != 0 {
		t.Errorf("équipement connu repris en candidat")
	}
	// Marc ne voit pas le boîtier 1.
	if l, err := Connexions(context.Background(), b.d, marc, 1); err != nil || len(l) != 0 {
		t.Fatalf("autre site : %v %v", l, err)
	}
}

// TestInterfacesFiltres : la dernière lecture fait foi ; filtres poe,
// acces, trunk, actifs, « vlan: N », cumulables par virgule ; VLAN lus.
func TestInterfacesFiltres(t *testing.T) {
	b := nouveauBanc(t)
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW`, `@interface nom=Gi1/0/9 etat=up mode=access vlan=10`)
	b.exec("h-2", 1, "console:console1")
	b.donnees(1, "h-2", 1, true,
		`@equipement serie=FOC1 nom=SW`,
		`@interface nom=Gi1/0/1 etat=up mode=access vlan=10 poe=oui description="Bureau 12"`,
		`@interface nom=Gi1/0/2 etat=down mode=access vlan=20 poe=non`,
		`@interface nom=Gi1/0/48 etat=up mode=trunk`,
		`@vlan id=10 nom=Voix`, `@vlan id=20 nom=Postes`)
	id := b.id("FOC1")
	ctx := context.Background()
	for _, c := range []struct {
		filtre  string
		attendu string
	}{
		{"", "Gi1/0/1 Gi1/0/2 Gi1/0/48"},
		{"poe", "Gi1/0/1"},
		{"acces", "Gi1/0/1 Gi1/0/2"},
		{"trunk", "Gi1/0/48"},
		{"actifs", "Gi1/0/1 Gi1/0/48"},
		{"vlan: 20", "Gi1/0/2"},
		{"acces, actifs", "Gi1/0/1"},
	} {
		l, quand, err := Interfaces(ctx, b.d, id, c.filtre)
		if err != nil || quand.IsZero() {
			t.Fatalf("%q : %v %v", c.filtre, quand, err)
		}
		if s := strings.Join(valeurs(l), " "); s != c.attendu {
			t.Errorf("%q : %s, %s attendu", c.filtre, s, c.attendu)
		}
	}
	l, _, _ := Interfaces(ctx, b.d, id, "poe")
	if len(l) != 1 || !strings.Contains(l[0].Libelle, "Bureau 12") {
		t.Errorf("libellé %+v", l)
	}
	v, quand, err := VLANs(ctx, b.d, id)
	if err != nil || quand.IsZero() || strings.Join(valeurs(v), " ") != "10 20" || !strings.Contains(v[0].Libelle, "Voix") {
		t.Fatalf("VLAN %+v %v %v", v, quand, err)
	}
	if l, quand, err := Interfaces(ctx, b.d, 999, ""); err != nil || len(l) != 0 || !quand.IsZero() {
		t.Fatalf("équipement inconnu : %v %v %v", l, quand, err)
	}
}

// TestEquipementDeConnexion : la connexion choisie dans un formulaire
// désigne l'équipement dont les listes sont lues : celui vu sur ce port
// console, ou à cette adresse sur le boîtier ou son site ; rien pour un
// autre site, une connexion inconnue ou illisible. La source des
// formulaires porte cette résolution et la relecture au nom de u.
func TestEquipementDeConnexion(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW-COEUR adresse=192.0.2.2`)
	b.exec("h-2", 1, "ssh:192.0.2.9")
	b.donnees(1, "h-2", 1, true, `@equipement serie=FOC9 nom=SW-BUREAU`)
	id, id9 := b.id("FOC1"), b.id("FOC9")
	for _, c := range []struct {
		u         *app.Utilisateur
		connexion string
		attendu   int64
	}{
		{lea, "console:console1", id},
		{bruno, "console:console1", id},
		{lea, "ssh:192.0.2.9", id9},
		{lea, "console:console2", 0},
		{lea, "ssh:203.0.113.1", 0},
		{lea, "n'importe quoi", 0},
		{marc, "console:console1", 0},
	} {
		if x, err := EquipementDe(ctx, b.d, c.u, 1, c.connexion); err != nil || x != c.attendu {
			t.Errorf("%s %q : %d %v, %d attendu", c.u.Nom, c.connexion, x, err, c.attendu)
		}
	}
	src := executions.SourceDe(b.d)
	if src.Equipement == nil || src.Relire == nil {
		t.Fatal("source des formulaires incomplète")
	}
	if x, _ := src.Equipement(ctx, b.d, lea, 1, "console:console1"); x != id {
		t.Errorf("source : %d", x)
	}
}
