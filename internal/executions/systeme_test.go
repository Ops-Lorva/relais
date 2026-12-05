package executions

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// publierTous publie les scripts vers tous les boîtiers ; la sauvegarde
// y prend le rôle sauvegarde-config (relecture automatique).
func (b *banc) publierTous(scripts ...int64) {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`UPDATE scripts SET manifeste = ? WHERE id = ?`,
		manifestes[scriptSauvegard]+"roles: [sauvegarde-config]\nfamilles: [cisco-ios]\n", scriptSauvegard); err != nil {
		b.t.Fatal(err)
	}
	for _, s := range scripts {
		if _, err := b.d.DB.Exec(`INSERT INTO publications (script_id, cible, publie_le) VALUES (?, 'tous', 1)`, s); err != nil {
			b.t.Fatal(err)
		}
	}
}

// TestLancerSysteme : une exécution sans utilisateur (relecture
// automatique, opération préparée) part comme celle d'un technicien,
// secrets du coffre compris, sans aucun secret en base ; la ligne dit son
// déclencheur ; sa fin en échec est notifiée sans acteur.
func TestLancerSysteme(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard, scriptDiag)
	g := b.identifiant("admin-nord", "site", 1, nil, nil, "admin-nord", "MotDePasseDuCoffre")
	ctx := context.Background()

	id, err := LancerSysteme(ctx, b.d, 1, scriptSauvegard, nil, g, "console:console1", DeclencheurSysteme)
	if err != nil {
		t.Fatal(err)
	}
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 {
		t.Fatalf("lancements %+v", l)
	}
	x := l[0]
	if x.ID != id || x.Script.Slug != "sauvegarde" || x.Origine != agentproto.OrigineHub || x.UtilisateurID != 0 || x.Connexion != "console:console1" ||
		x.Secrets["RELAIS_ACCES_PASS"] != "MotDePasseDuCoffre" || x.Secrets["RELAIS_ACCES_USER"] != "admin-nord" {
		t.Fatalf("lancement %+v", x)
	}
	var origine, declencheur, params string
	var identifiant int64
	var lancePar any
	if err := b.d.DB.QueryRow(`SELECT origine, declencheur, IFNULL(params, ''), identifiant_id, lance_par FROM executions WHERE id = ?`, id).
		Scan(&origine, &declencheur, &params, &identifiant, &lancePar); err != nil {
		t.Fatal(err)
	}
	if origine != "hub" || declencheur != DeclencheurSysteme || identifiant != g || lancePar != nil || strings.Contains(params, "MotDePasse") {
		t.Fatalf("ligne : %s %s %d %v %s", origine, declencheur, identifiant, lancePar, params)
	}
	if j := b.journal("journal.credential_used"); len(j) != 1 || !strings.Contains(j[0], id) {
		t.Fatalf("journal de l'identifiant %q", j)
	}
	if j := b.journal("executions.audit.started"); len(j) != 1 || !strings.Contains(j[0], id) {
		t.Fatalf("journal %q", j)
	}
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Code: 2, DerniereErreur: "pas de réponse"})
	if b.etat(id) != EtatEchec {
		t.Fatalf("état %s", b.etat(id))
	}
	if e := b.evenements(evenements.ExecutionEchec, 1); len(e) != 1 || e[0].Acteur != "" || e[0].ActeurID != nil || e[0].Detail["execution"] != id {
		t.Fatalf("événement %+v", e)
	}

	// Opération du client : script public client, origine client.
	id, err = LancerSysteme(ctx, b.d, 1, scriptDiag, map[string]string{"cible": "192.0.2.1"}, 0, "", DeclencheurClient)
	if err != nil {
		t.Fatal(err)
	}
	l = envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if x := l[len(l)-1]; x.ID != id || x.Origine != agentproto.OrigineClient || x.Params["cible"] != "192.0.2.1" || len(x.Secrets) != 0 {
		t.Fatalf("lancement client %+v", x)
	}
	if err := b.d.DB.QueryRow(`SELECT declencheur FROM executions WHERE id = ?`, id).Scan(&declencheur); err != nil || declencheur != DeclencheurClient {
		t.Fatalf("déclencheur %q %v", declencheur, err)
	}
}

// TestLancerSystemeRefus : script non publié vers ce boîtier, public
// technicien pour le client, boîtier hors ligne ou trop ancien,
// déclencheur ou paramètre inconnu : rien ne part.
func TestLancerSystemeRefus(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptDiag, scriptSauvegard)
	ctx := context.Background()
	b.fa.Deconnecter(2)
	for _, c := range []struct {
		nom             string
		boitier, script int64
		params          map[string]string
		connexion, decl string
		attendu         error
	}{
		{"non publié", 1, scriptMaj, nil, "", DeclencheurSysteme, ErrNonPublie},
		{"technicien pour le client", 1, scriptSauvegard, nil, "console:console1", DeclencheurClient, ErrPublic},
		{"hors ligne", 2, scriptDiag, map[string]string{"cible": "192.0.2.1"}, "", DeclencheurClient, ErrHorsLigne},
		{"agent ancien", 3, scriptDiag, map[string]string{"cible": "192.0.2.1"}, "", DeclencheurClient, ErrAgentAncien},
		{"déclencheur", 1, scriptDiag, nil, "", "cron", ErrDemande},
		{"relecture sans rôle", 1, scriptDiag, map[string]string{"cible": "192.0.2.1"}, "", DeclencheurSysteme, ErrDemande},
		{"secret en paramètre", 1, scriptSauvegard, map[string]string{"enable": "x"}, "console:console1", DeclencheurSysteme, ErrDemande},
		{"paramètre inconnu", 1, scriptDiag, map[string]string{"cible": "192.0.2.1", "autre": "x"}, "", DeclencheurClient, ErrDemande},
		{"connexion mal formée", 1, scriptDiag, nil, "ssh:", DeclencheurClient, ErrDemande},
		{"boîtier inconnu", 99, scriptDiag, nil, "", DeclencheurClient, ErrIntrouvable},
		{"script inconnu", 1, 999, nil, "", DeclencheurClient, ErrIntrouvable},
	} {
		t.Run(c.nom, func(t *testing.T) {
			if _, err := LancerSysteme(ctx, b.d, c.boitier, c.script, c.params, 0, c.connexion, c.decl); !errors.Is(err, c.attendu) {
				t.Fatalf("erreur %v, %v attendue", err, c.attendu)
			}
		})
	}
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 0 {
		t.Fatalf("lancements %+v", l)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM executions`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d exécutions inscrites", n)
	}
}

// TestLancerSystemeCoffre (règle du coffre, jalon 5 et décision du
// 04/12) : sans utilisateur, un identifiant du coffre ne part que vers une
// connexion déclarée : port console du boîtier, équipement lu (non
// candidat) du boîtier ou du site, ou connexion marquée déclarée. Un
// candidat du scan, un voisin CDP, une connexion seulement découverte, une
// adresse hors inventaire ou l'absence de connexion : refusés. Jamais
// d'exception « admin » ici.
func TestLancerSystemeCoffre(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	g := b.identifiant("admin-nord", "site", 1, nil, nil, "admin-nord", "MotDePasseDuCoffre")
	est := b.identifiant("est", "site", 2, nil, nil, "est", "MotDePasseEst")
	ctx := context.Background()
	for _, q := range []string{
		// Candidat posé sans lecture : jamais déclaré.
		`INSERT INTO archive_equipements (id, serie, nom, adresse_gestion, boitier_id, site_id, candidat) VALUES (20, 'CAND-1', 'inconnu', '203.0.113.9', 1, 1, 1)`,
		`INSERT INTO archive_candidats (site_id, boitier_id, adresse, source) VALUES (1, 1, '203.0.113.10', 'scan'), (1, 1, '203.0.113.11', 'cdp')`,
		// Connexions de l'équipement lu FOC1 : l'une découverte, l'autre
		// ajoutée à la main (déclarée).
		`INSERT INTO archive_equipement_connexions (equipement_id, type, boitier_id, adresse, source, declaree)
			SELECT id, 'ssh', 1, '203.0.113.20', 'scan', 0 FROM archive_equipements WHERE serie = 'FOC1'`,
		`INSERT INTO archive_equipement_connexions (equipement_id, type, boitier_id, adresse, source, declaree)
			SELECT id, 'telnet', 1, '203.0.113.21', 'manuel', 1 FROM archive_equipements WHERE serie = 'FOC1'`,
		// Connexion déclarée, mais d'un candidat : refusée.
		`INSERT INTO archive_equipement_connexions (equipement_id, type, boitier_id, adresse, source, declaree) VALUES (20, 'ssh', 1, '203.0.113.22', 'manuel', 1)`,
		// Refonte 0.7 : déclarée par connexions_declarees (l'inventaire ne
		// déclare plus).
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (1, 'telnet', '203.0.113.21', 23, 0)`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		connexion   string
		identifiant int64
		attendu     error
	}{
		{"console:console1", g, nil},
		{"console:console2", g, nil},
		{"ssh:192.0.2.2", g, nil},       // connexion déclarée (banc)
		{"telnet:203.0.113.21", g, nil}, // connexion déclarée
		{"console:console9", g, ErrNonDeclaree},
		{"ssh:198.51.100.2", g, ErrNonDeclaree}, // équipement d'un autre site
		{"ssh:203.0.113.9", g, ErrNonDeclaree},  // candidat
		{"ssh:203.0.113.10", g, ErrNonDeclaree}, // hôte du scan
		{"ssh:203.0.113.11", g, ErrNonDeclaree}, // voisin CDP
		{"ssh:203.0.113.20", g, ErrNonDeclaree}, // découverte seule
		{"ssh:203.0.113.22", g, ErrNonDeclaree}, // déclarée sur un candidat
		{"telnet:192.0.2.2", g, ErrNonDeclaree}, // type non déclaré
		{"ssh:127.0.0.1", g, ErrNonDeclaree},
		{"", g, ErrNonDeclaree},
		{"console:console1", est, ErrIdentifiant}, // hors portée du boîtier
	} {
		t.Run(c.connexion, func(t *testing.T) {
			_, err := LancerSysteme(ctx, b.d, 1, scriptSauvegard, nil, c.identifiant, c.connexion, DeclencheurSysteme)
			if !errors.Is(err, c.attendu) {
				t.Fatalf("erreur %v, %v attendue", err, c.attendu)
			}
		})
	}
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 4 {
		t.Fatalf("%d lancements, 4 attendus", len(l))
	}
	if j := b.journal("journal.credential_used"); len(j) != 4 {
		t.Fatalf("journal de l'identifiant %q", j)
	}
	// Sans identifiant, une connexion non déclarée reste permise (le
	// script n'emporte rien du coffre).
	if _, err := LancerSysteme(ctx, b.d, 1, scriptSauvegard, nil, 0, "ssh:203.0.113.10", DeclencheurSysteme); err != nil {
		t.Fatalf("sans identifiant : %v", err)
	}
}

// TestScriptDeRole (décision 4) : le script publié vers le boîtier, de
// plus haute version, qui porte le rôle pour la famille ; un script non
// publié vers ce boîtier, retiré ou d'une autre famille n'est jamais
// choisi.
func TestScriptDeRole(t *testing.T) {
	b := nouveauBanc(t)
	inv := func(id int64, slug, version, familles string, publie, retire bool) {
		m := "nom: Inventaire\nversion: \"" + version + "\"\npublic: technicien\nbesoin: [equipement]\nexecutable: run.sh\nroles: [inventaire]\nfamilles: [" + familles + "]\n"
		if _, err := b.d.DB.Exec(`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (?, ?, 'Inventaire', ?, 'technicien', '', ?, 'brouillon')`,
			id, slug, version, m); err != nil {
			t.Fatal(err)
		}
		if _, err := b.d.DB.Exec(`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
			VALUES ('script', ?, '0123456789abcdef', 'c', 'c2ln', 0, 1, ?, 100)`, id, strings.Repeat("b", 64)); err != nil {
			t.Fatal(err)
		}
		if publie {
			if _, err := b.d.DB.Exec(`INSERT INTO publications (script_id, cible, publie_le) VALUES (?, '{"boitiers":[1]}', ?)`, id, id); err != nil {
				t.Fatal(err)
			}
		}
		if retire {
			if _, err := b.d.DB.Exec(`UPDATE scripts SET retire_le = 1 WHERE id = ?`, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Deux slugs portent le rôle : la plus haute version gagne, quel que
	// soit l'ordre des publications.
	inv(21, "inventaire", "1.10.0", "cisco-ios, cisco-iosxe", true, false)
	inv(20, "inventaire-ancien", "1.2.0", "cisco-ios", true, false)
	inv(22, "inventaire-neuf", "2.0.0", "cisco-ios", false, false) // non publié
	inv(23, "inventaire-retire", "3.0.0", "cisco-ios", true, true) // retiré
	ctx := context.Background()
	if id, err := ScriptDeRole(ctx, b.d, 1, "inventaire", "cisco-ios"); err != nil || id != 21 {
		t.Fatalf("cisco-ios : %d %v, 21 attendu", id, err)
	}
	if id, err := ScriptDeRole(ctx, b.d, 1, "inventaire", "cisco-iosxe"); err != nil || id != 21 {
		t.Fatalf("cisco-iosxe : %d %v, 21 attendu", id, err)
	}
	for _, c := range []struct {
		boitier       int64
		role, famille string
	}{{1, "inventaire-stockage", "cisco-ios"}, {1, "inventaire", "juniper"}, {2, "inventaire", "cisco-ios"}} {
		if id, err := ScriptDeRole(ctx, b.d, c.boitier, c.role, c.famille); !errors.Is(err, ErrAucunScript) {
			t.Errorf("%+v : %d %v", c, id, err)
		}
	}
}

// TestCandidatNonDeclare : pour un technicien aussi, un équipement
// candidat n'est pas une connexion déclarée (coffre refusé).
func TestCandidatNonDeclare(t *testing.T) {
	b := nouveauBanc(t)
	g := b.identifiant("admin-global", "global", nil, nil, nil, "admin-global", "MotDePasseDuCoffre")
	if _, err := b.d.DB.Exec(`INSERT INTO archive_equipements (serie, nom, adresse_gestion, boitier_id, site_id, candidat) VALUES ('CAND-1', 'x', '203.0.113.9', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	w := poster(b.hub(lea), "/devices/1/scripts/11", url.Values{"acces": {itoa(g)}, "_connexion": {"ssh:203.0.113.9"}})
	if w.Code != 422 {
		t.Fatalf("coffre vers un candidat : %d", w.Code)
	}
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 0 {
		t.Fatalf("lancement %+v", l)
	}
}

// TestScriptDeRoleToutesFamilles : famille vide, le script du rôle de
// plus haute version publié vers le boîtier, quelle que soit sa famille
// (« Lire » : la famille de l'équipement n'est pas connue).
func TestScriptDeRoleToutesFamilles(t *testing.T) {
	b := nouveauBanc(t)
	for _, x := range []struct {
		id       int64
		slug, v  string
		familles string
	}{{24, "inventaire-ios", "1.0.0", "cisco-ios"}, {25, "inventaire-xe", "1.3.0", "cisco-iosxe"}} {
		m := "nom: Inventaire\nversion: \"" + x.v + "\"\npublic: technicien\nbesoin: [equipement]\nexecutable: run.sh\nroles: [inventaire]\nfamilles: [" + x.familles + "]\n"
		if _, err := b.d.DB.Exec(`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (?, ?, 'Inventaire', ?, 'technicien', '', ?, 'brouillon')`,
			x.id, x.slug, x.v, m); err != nil {
			t.Fatal(err)
		}
		if _, err := b.d.DB.Exec(`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
			VALUES ('script', ?, '0123456789abcdef', 'c', 'c2ln', 0, 1, ?, 100)`, x.id, strings.Repeat("b", 64)); err != nil {
			t.Fatal(err)
		}
		if _, err := b.d.DB.Exec(`INSERT INTO publications (script_id, cible, publie_le) VALUES (?, '{"boitiers":[1]}', 1)`, x.id); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	if id, err := ScriptDeRole(ctx, b.d, 1, "inventaire", ""); err != nil || id != 25 {
		t.Fatalf("toutes familles : %d %v, 25 attendu", id, err)
	}
	if id, err := ScriptDeRole(ctx, b.d, 2, "inventaire", ""); !errors.Is(err, ErrAucunScript) {
		t.Fatalf("boîtier sans publication : %d %v", id, err)
	}
}
