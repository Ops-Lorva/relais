package equipements

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

const scriptInventaire = 50

// TestOperationPrepareeNeBloquePas : une opération seulement préparée
// (gardée sur le boîtier jusqu'à 7 jours) laisse relire ; seule une
// opération lancée, ni terminée ni annulée, occupe le boîtier.
func TestOperationPrepareeNeBloquePas(t *testing.T) {
	b := nouveauBanc(t)
	b.publierInventaire()
	ctx := context.Background()
	now := time.Now()
	if _, err := b.d.DB.Exec(`INSERT INTO operations (id, boitier_id, script_id, jusqua) VALUES (3, 1, ?, ?)`,
		scriptInventaire, now.Add(7*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if occupe, err := boitierOccupe(ctx, b.d, 1, "console1", now); err != nil || occupe {
		t.Fatalf("préparée : occupé %v (%v)", occupe, err)
	}
	if _, err := b.d.DB.Exec(`UPDATE operations SET lancee_le = ? WHERE id = 3`, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if occupe, err := boitierOccupe(ctx, b.d, 1, "console1", now); err != nil || !occupe {
		t.Fatalf("lancée : occupé %v (%v)", occupe, err)
	}
	if _, err := b.d.DB.Exec(`UPDATE operations SET terminee_le = ? WHERE id = 3`, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if occupe, err := boitierOccupe(ctx, b.d, 1, "console1", now); err != nil || occupe {
		t.Fatalf("terminée : occupé %v (%v)", occupe, err)
	}
}

// publierInventaire publie vers tous les boîtiers un script signé du rôle
// inventaire pour les deux familles Cisco.
func (b *banc) publierInventaire() {
	b.t.Helper()
	m := "nom: Inventaire\nversion: \"1.0.0\"\npublic: technicien\nbesoin: [equipement]\nexecutable: run.sh\nroles: [inventaire]\nfamilles: [cisco-ios, cisco-iosxe]\n"
	for _, q := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (?, 'inventaire', 'Inventaire', '1.0.0', 'technicien', '', ?, 'brouillon')`,
			[]any{scriptInventaire, m}},
		{`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
			VALUES ('script', ?, '0123456789abcdef', 'c', 'c2lnbmF0dXJl', 0, 1, ?, 100)`, []any{scriptInventaire, strings.Repeat("a", 64)}},
		{`INSERT INTO publications (script_id, cible, publie_le) VALUES (?, 'tous', 1)`, []any{scriptInventaire}},
	} {
		if _, err := b.d.DB.Exec(q.q, q.args...); err != nil {
			b.t.Fatal(err)
		}
	}
}

// lancements rend les exécutions envoyées aux boîtiers.
func (b *banc) lancements() []agentproto.ExecutionLancer {
	b.t.Helper()
	var l []agentproto.ExecutionLancer
	for _, e := range b.fa.Envois() {
		if e.Message.Type == agentproto.TExecutionLancer {
			var x agentproto.ExecutionLancer
			if err := e.Message.Lire(&x); err != nil {
				b.t.Fatal(err)
			}
			l = append(l, x)
		}
	}
	return l
}

func (b *banc) finir(boitier int64, id string) {
	b.t.Helper()
	m, err := agentproto.Nouveau(agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Debut: time.Now().Unix(), Fin: time.Now().Unix()})
	if err != nil {
		b.t.Fatal(err)
	}
	b.fa.Recevoir(boitier, m)
	if e := b.texte(`SELECT etat FROM executions WHERE id = ?`, id); e != "ok" {
		b.t.Fatalf("exécution %s : %s", id, e)
	}
}

// TestRelectureConsoleLibre (décision 5) : inventaire à la première
// réponse d'une console sans équipement connu, toutes les 15 min console
// libre, et après chaque exécution sur l'équipement ; une à la fois par
// boîtier ; jamais pendant une session au clavier, une exécution ou une
// opération préparée en cours.
func TestRelectureConsoleLibre(t *testing.T) {
	b := nouveauBanc(t)
	b.publierInventaire()
	ctx := context.Background()
	p := nouveauPlanificateur(b.d)
	t0 := time.Now()

	// console1 répond, sans équipement connu : inventaire ; console2 ne
	// répond pas. Rien sur le boîtier 2, sans port.
	p.tour(ctx, t0)
	l := b.lancements()
	if len(l) != 1 || l[0].Connexion != "console:console1" || l[0].Script.Slug != "inventaire" || l[0].UtilisateurID != 0 {
		t.Fatalf("lancements %+v", l)
	}
	premiere := l[0].ID
	if s := b.texte(`SELECT declencheur FROM executions WHERE id = ?`, premiere); s != "systeme" {
		t.Fatalf("déclencheur %q", s)
	}
	// En cours : rien d'autre sur le boîtier.
	if _, err := b.d.DB.Exec(`UPDATE ports_console SET repond = 1 WHERE port_id = 'console2'`); err != nil {
		t.Fatal(err)
	}
	p.tour(ctx, t0.Add(time.Minute))
	if n := len(b.lancements()); n != 1 {
		t.Fatalf("%d lancements pendant une exécution", n)
	}
	b.donnees(1, premiere, 1, true, `@equipement serie=FOC1 nom=SW version=15.2(7)E9`)
	b.finir(1, premiere)
	// console2 maintenant (une à la fois) ; console1 lue il y a moins de 15 min.
	p.tour(ctx, t0.Add(2*time.Minute))
	l = b.lancements()
	if len(l) != 2 || l[1].Connexion != "console:console2" {
		t.Fatalf("lancements %+v", l)
	}
	b.finir(1, l[1].ID)
	// console2 ne répond plus : plus de relecture de ce port.
	if _, err := b.d.DB.Exec(`UPDATE ports_console SET repond = 0 WHERE port_id = 'console2'`); err != nil {
		t.Fatal(err)
	}
	p.tour(ctx, t0.Add(5*time.Minute))
	if n := len(b.lancements()); n != 2 {
		t.Fatalf("%d lancements avant 15 min", n)
	}

	// Session ouverte au clavier sur console1 : pas de relecture.
	if _, err := b.d.DB.Exec(`INSERT INTO sessions_terminal (id, boitier_id, port_id, type, debut) VALUES (7, 1, 'console1', 'console', ?)`, t0.Unix()); err != nil {
		t.Fatal(err)
	}
	p.tour(ctx, t0.Add(20*time.Minute))
	if n := len(b.lancements()); n != 2 {
		t.Fatalf("%d lancements pendant une session", n)
	}
	if _, err := b.d.DB.Exec(`UPDATE sessions_terminal SET fin = ? WHERE id = 7`, t0.Unix()); err != nil {
		t.Fatal(err)
	}
	// Opération préparée en cours sur le boîtier : pas de relecture.
	if _, err := b.d.DB.Exec(`INSERT INTO operations (id, boitier_id, script_id, jusqua, lancee_le) VALUES (3, 1, ?, ?, ?)`,
		scriptInventaire, t0.Add(24*time.Hour).Unix(), t0.Unix()); err != nil {
		t.Fatal(err)
	}
	p.tour(ctx, t0.Add(21*time.Minute))
	if n := len(b.lancements()); n != 2 {
		t.Fatalf("%d lancements pendant une opération", n)
	}
	if _, err := Relire(ctx, b.d, b.id("FOC1"), manifeste.RoleInventaire, nil); !errors.Is(err, ErrIndisponible) {
		t.Fatalf("Relire pendant une opération : %v", err)
	}
	if _, err := b.d.DB.Exec(`UPDATE operations SET terminee_le = ? WHERE id = 3`, t0.Unix()); err != nil {
		t.Fatal(err)
	}
	// Console libre depuis plus de 15 min : relecture de FOC1 sur console1.
	p.tour(ctx, t0.Add(22*time.Minute))
	l = b.lancements()
	if len(l) != 3 || l[2].Connexion != "console:console1" {
		t.Fatalf("lancements %+v", l)
	}
	b.finir(1, l[2].ID)

	// Après une exécution d'un technicien sur l'équipement : relecture
	// tout de suite, même avant 15 min.
	b.exec("h-tech", 1, "console:console1")
	if _, err := b.d.DB.Exec(`UPDATE executions SET etat = 'ok', fin = ? WHERE id = 'h-tech'`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	p.tour(ctx, t0.Add(23*time.Minute))
	l = b.lancements()
	if len(l) != 4 || l[3].Connexion != "console:console1" {
		t.Fatalf("après une exécution : %+v", l)
	}
	b.finir(1, l[3].ID)
	p.tour(ctx, t0.Add(24*time.Minute))
	if n := len(b.lancements()); n != 4 {
		t.Fatalf("%d lancements : la relecture elle-même en redéclenche une", n)
	}

	// Boîtier hors ligne : rien, et Relire le dit.
	b.fa.Deconnecter(1)
	p.tour(ctx, t0.Add(60*time.Minute))
	if n := len(b.lancements()); n != 4 {
		t.Fatalf("%d lancements hors ligne", n)
	}
	if _, err := Relire(ctx, b.d, b.id("FOC1"), manifeste.RoleInventaire, nil); !errors.Is(err, ErrIndisponible) {
		t.Fatalf("Relire hors ligne : %v", err)
	}
}

// TestRelireIdentifiant : une relecture vers une connexion déclarée emporte
// l'identifiant du coffre le plus proche du boîtier (port, boîtier, site ;
// jamais le global, red team J6) si le script en prend un ; vers une
// adresse non déclarée, aucun.
func TestRelireIdentifiant(t *testing.T) {
	b := nouveauBanc(t)
	b.publierInventaire()
	m := "nom: Inventaire\nversion: \"1.0.0\"\npublic: technicien\nbesoin: [equipement]\nexecutable: run.sh\nroles: [inventaire]\nfamilles: [cisco-ios, cisco-iosxe]\nparametres:\n  - id: acces\n    type: identifiant\n"
	if _, err := b.d.DB.Exec(`UPDATE scripts SET manifeste = ? WHERE id = ?`, m, scriptInventaire); err != nil {
		t.Fatal(err)
	}
	sceller := func(s string) []byte {
		x, err := b.d.Cles.Sceller([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	for _, q := range []struct {
		nom, portee string
		site, boit  any
	}{{"global", "global", nil, nil}, {"site-1", "site", 1, nil}, {"site-2", "site", 2, nil}} {
		if _, err := b.d.DB.Exec(`INSERT INTO identifiants (nom, utilisateur, mdp, portee, site_id, boitier_id, cree_le) VALUES (?, ?, ?, ?, ?, ?, 0)`,
			q.nom, sceller("admin"), sceller("MotDePasse-"+q.nom), q.portee, q.site, q.boit); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW version=15.2(7)E9`)
	b.clore("h-1")
	if _, err := Relire(ctx, b.d, b.id("FOC1"), manifeste.RoleInventaire, nil); err != nil {
		t.Fatal(err)
	}
	l := b.lancements()
	if len(l) != 1 || l[0].Connexion != "console:console1" || l[0].Secrets["RELAIS_ACCES_PASS"] != "MotDePasse-site-1" {
		t.Fatalf("lancement %+v", l)
	}
	b.finir(1, l[0].ID)
	// Lu seulement par une adresse libre : aucun identifiant.
	b.exec("h-2", 1, "ssh:203.0.113.7")
	b.donnees(1, "h-2", 1, true, `@equipement serie=FOC9 nom=AUTRE version=15.2(7)E9`)
	b.clore("h-2")
	if _, err := Relire(ctx, b.d, b.id("FOC9"), manifeste.RoleInventaire, nil); err != nil {
		t.Fatal(err)
	}
	l = b.lancements()
	if x := l[len(l)-1]; x.Connexion != "ssh:203.0.113.7" || len(x.Secrets) != 0 {
		t.Fatalf("lancement %+v", x)
	}
	b.finir(1, l[len(l)-1].ID)

	// Demandée par un humain autorisé (décision du 04/12) : même règle.
	if _, err := RelirePour(ctx, b.d, lea, b.id("FOC1"), manifeste.RoleInventaire); err != nil {
		t.Fatal(err)
	}
	l = b.lancements()
	if x := l[len(l)-1]; x.UtilisateurID != lea.ID || x.Connexion != "console:console1" || x.Secrets["RELAIS_ACCES_PASS"] != "MotDePasse-site-1" {
		t.Fatalf("relecture de Léa, connexion déclarée : %+v", x)
	}
	b.finir(1, l[len(l)-1].ID)
	if _, err := RelirePour(ctx, b.d, lea, b.id("FOC9"), manifeste.RoleInventaire); err != nil {
		t.Fatal(err)
	}
	l = b.lancements()
	if x := l[len(l)-1]; x.UtilisateurID != lea.ID || x.Connexion != "ssh:203.0.113.7" || len(x.Secrets) != 0 {
		t.Fatalf("relecture de Léa, connexion non déclarée : %+v", x)
	}
	b.finir(1, l[len(l)-1].ID)

	// Plus d'identifiant du site : le global ne le remplace pas, ni pour la
	// relecture automatique ni pour celle de Léa.
	if _, err := b.d.DB.Exec(`UPDATE identifiants SET retire_le = 1 WHERE nom = 'site-1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := Relire(ctx, b.d, b.id("FOC1"), manifeste.RoleInventaire, nil); err != nil {
		t.Fatal(err)
	}
	l = b.lancements()
	if x := l[len(l)-1]; x.Connexion != "console:console1" || len(x.Secrets) != 0 {
		t.Fatalf("relecture automatique, global seul : %+v", x)
	}
	b.finir(1, l[len(l)-1].ID)
	if _, err := RelirePour(ctx, b.d, lea, b.id("FOC1"), manifeste.RoleInventaire); err != nil {
		t.Fatal(err)
	}
	l = b.lancements()
	if x := l[len(l)-1]; x.UtilisateurID != lea.ID || len(x.Secrets) != 0 {
		t.Fatalf("relecture de Léa, global seul : %+v", x)
	}
}

// TestRelireALaDemande : « Relire » sur la fiche exige un admin ou un
// technicien du site ; un client ou un compte en lecture seule n'obtient
// rien (ni bouton, ni lancement). La relecture est attribuée à celui qui
// la demande, jamais lancée par le chemin système.
func TestRelireALaDemande(t *testing.T) {
	b := nouveauBanc(t)
	b.publierInventaire()
	ctx := context.Background()
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW version=15.2(7)E9`)
	b.clore("h-1")
	id := b.id("FOC1")
	chemin := fmt.Sprintf("/equipment/%d/reread", id)
	client := &app.Utilisateur{ID: 9, Nom: "Client", Role: "client", TousSites: true}
	lecteur := &app.Utilisateur{ID: 10, Nom: "Lecteur", Role: "lecture", Sites: []int64{1}}
	for _, u := range []*app.Utilisateur{client, lecteur} {
		if w := b.faire(u, http.MethodPost, chemin, url.Values{}); w.Code != http.StatusForbidden {
			t.Fatalf("%s : %d", u.Nom, w.Code)
		}
		if _, err := RelirePour(ctx, b.d, u, id, manifeste.RoleInventaire); !errors.Is(err, ErrInterdit) {
			t.Fatalf("%s : %v", u.Nom, err)
		}
		if corps := b.faire(u, http.MethodGet, fmt.Sprintf("/equipment/%d", id), nil).Body.String(); strings.Contains(corps, chemin) {
			t.Fatalf("%s voit le bouton Relire", u.Nom)
		}
	}
	if l := b.lancements(); len(l) != 0 {
		t.Fatalf("lancé : %+v", l)
	}
	if corps := b.faire(lea, http.MethodGet, fmt.Sprintf("/equipment/%d", id), nil).Body.String(); !strings.Contains(corps, chemin) {
		t.Fatal("Léa ne voit pas le bouton Relire")
	}
	w := b.faire(lea, http.MethodPost, chemin, url.Values{})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("Léa : %d %s", w.Code, w.Body.String())
	}
	l := b.lancements()
	if len(l) != 1 || l[0].UtilisateurID != lea.ID || l[0].Connexion != "console:console1" {
		t.Fatalf("lancements %+v", l)
	}
	var lancePar sql.NullInt64
	var declencheur sql.NullString
	if err := b.d.DB.QueryRow(`SELECT lance_par, declencheur FROM executions WHERE id = ?`, l[0].ID).Scan(&lancePar, &declencheur); err != nil {
		t.Fatal(err)
	}
	if lancePar.Int64 != lea.ID || declencheur.Valid {
		t.Fatalf("lancée par %v, déclencheur %v", lancePar, declencheur)
	}
	if n := b.entier(`SELECT COUNT(*) FROM journal WHERE action = 'executions.audit.started' AND acteur_id = ? AND detail LIKE ?`, lea.ID, l[0].ID+"%"); n != 1 {
		t.Fatalf("journal au nom de Léa : %d", n)
	}
	// Un technicien d'un autre site n'y a pas droit non plus.
	if _, err := RelirePour(ctx, b.d, marc, id, manifeste.RoleInventaire); err == nil {
		t.Fatal("Marc a relu un équipement d'un autre site")
	}
}
