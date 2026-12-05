package equipements

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Utilisateurs du banc : Léa voit le site 1, Marc le site 2, Bruno est admin.
var (
	lea   = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Sites: []int64{1}}
	marc  = &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Sites: []int64{2}}
	bruno = &app.Utilisateur{ID: 3, Nom: "Bruno", Role: "admin"}
)

type banc struct {
	t   *testing.T
	d   *app.Deps
	fa  *apptest.FauxAgents
	mux *http.ServeMux

	mu  sync.Mutex
	evs []evenements.Evenement
}

// nouveauBanc : deux sites, le boîtier 1 (deux ports console) au site 1,
// le boîtier 2 au site 2, tous deux en ligne.
func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id, version_agent, jeton_hash) VALUES (1, 'Relais-01', 1, '0.6.0', '` + store.HashJeton("jeton-1") + `'),
			(2, 'Relais-02', 2, '0.6.0', '` + store.HashJeton("jeton-2") + `')`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le, tous_sites, langue) VALUES (1, 'lea@example.test', 'Léa', 'technicien', 'x', 0, 0, 'fr'),
			(2, 'marc@example.test', 'Marc', 'technicien', 'x', 0, 0, 'fr'), (3, 'bruno@example.test', 'Bruno', 'admin', 'x', 0, 1, 'fr')`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (1, 1), (2, 2)`,
		`INSERT INTO ports_console (boitier_id, port_id, nom, adaptateur, repond) VALUES (1, 'console1', 'baie A', 1, 1), (1, 'console2', '', 1, 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &banc{t: t, d: d, fa: d.Agents.(*apptest.FauxAgents), mux: http.NewServeMux()}
	d.Evenements.Abonner(func(e evenements.Evenement) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.evs = append(b.evs, e)
	})
	executions.Register(b.mux, d)
	Register(b.mux, d)
	b.fa.Connecter(1)
	b.fa.Connecter(2)
	return b
}

// exec inscrit une exécution lancée par le hub sur la connexion.
func (b *banc) exec(id string, boitier int64, connexion string) {
	b.t.Helper()
	var cx any
	if connexion != "" {
		cx = connexion
	}
	if _, err := b.d.DB.Exec(`INSERT INTO executions (id, boitier_id, site_id, slug, version, origine, connexion, etat, debut)
		VALUES (?, ?, (SELECT site_id FROM boitiers WHERE id = ?), 'inventaire', '1.0.0', 'hub', ?, 'encours', ?)`,
		id, boitier, boitier, cx, time.Now().Unix()); err != nil {
		b.t.Fatal(err)
	}
}

// clore termine en base une exécution inscrite par exec.
func (b *banc) clore(id string) {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`UPDATE executions SET etat = 'ok', fin = ? WHERE id = ?`, time.Now().Unix(), id); err != nil {
		b.t.Fatal(err)
	}
}

// donnees fait recevoir au hub une partie des lignes de l'exécution id.
func (b *banc) donnees(boitier int64, id string, partie int, derniere bool, textes ...string) {
	b.t.Helper()
	var l []lignes.Ligne
	for _, s := range textes {
		x, ok := lignes.Analyser(s)
		if !ok {
			b.t.Fatalf("ligne mal formée dans le test : %q", s)
		}
		l = append(l, x)
	}
	b.brut(boitier, agentproto.ExecutionDonnees{ID: id, Partie: partie, Derniere: derniere, Lignes: l})
}

// brut range les lignes telles quelles (non revalidées côté agent :
// boîtier hostile), avec les contrôles de l'ancien abonnement à
// execution.donnees (refonte 0.7 : le hub n'ingère plus rien, ce paquet
// sort en F10).
func (b *banc) brut(boitier int64, x agentproto.ExecutionDonnees) {
	b.t.Helper()
	if !agentproto.IDExecutionValide(x.ID) || len(x.Lignes) > lignes.ParExecutionMax {
		return
	}
	if err := Ingerer(context.Background(), b.d, boitier, x.ID, x.Lignes); err != nil {
		b.t.Fatal(err)
	}
}

func (b *banc) entier(q string, args ...any) int64 {
	b.t.Helper()
	var n int64
	if err := b.d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		b.t.Fatalf("%s : %v", q, err)
	}
	return n
}

func (b *banc) texte(q string, args ...any) string {
	b.t.Helper()
	var s string
	if err := b.d.DB.QueryRow(q, args...).Scan(&s); err != nil {
		b.t.Fatalf("%s : %v", q, err)
	}
	return s
}

func (b *banc) id(serie string) int64 {
	b.t.Helper()
	return b.entier(`SELECT id FROM equipements WHERE serie = ?`, serie)
}

// declaree rend declaree de la connexion (type, adresse) de l'équipement,
// -1 si absente.
func (b *banc) declaree(serie, typ, adresse string) int64 {
	b.t.Helper()
	var n int64 = -1
	b.d.DB.QueryRow(`SELECT declaree FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
		WHERE e.serie = ? AND c.type = ? AND c.adresse = ?`, serie, typ, adresse).Scan(&n)
	return n
}

func (b *banc) evenements(t evenements.Type, n int) []evenements.Evenement {
	b.t.Helper()
	limite := time.Now().Add(2 * time.Second)
	for {
		b.mu.Lock()
		var l []evenements.Evenement
		for _, e := range b.evs {
			if e.Type == t {
				l = append(l, e)
			}
		}
		b.mu.Unlock()
		if len(l) >= n || time.Now().After(limite) {
			return l
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (b *banc) faire(u *app.Utilisateur, methode, chemin string, form url.Values) *httptest.ResponseRecorder {
	b.t.Helper()
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(methode, chemin, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(methode, chemin, nil)
	}
	w := httptest.NewRecorder()
	b.mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
	return w
}

// eleve poste le formulaire par une vraie session de l'utilisateur id,
// ouverte par passkey (l'élévation est acquise), derrière
// auth.Middleware.
func (b *banc) eleve(id int64, chemin string, form url.Values) *httptest.ResponseRecorder {
	b.t.Helper()
	jeton := fmt.Sprintf("session-%d-%d", id, time.Now().UnixNano())
	if _, err := b.d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'passkey')`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		b.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, chemin, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "text/html")
	r.AddCookie(&http.Cookie{Name: "relais_session", Value: jeton})
	w := httptest.NewRecorder()
	auth.Middleware(b.d, b.mux).ServeHTTP(w, apptest.EnLangue(r, "fr"))
	return w
}
