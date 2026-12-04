package scripts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// hubFaux sert GET /agent/v1/scripts/{slug}/{version} pour le jeton
// « jeton-agent ».
func hubFaux(t *testing.T, archives map[string][]byte) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer jeton-agent" {
			http.Error(w, "jeton", http.StatusUnauthorized)
			return
		}
		z, ok := archives[strings.TrimPrefix(r.URL.Path, "/agent/v1/scripts/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(z)
	}))
	t.Cleanup(s.Close)
	return strings.Replace(s.URL, "http", "ws", 1) + "/agent/v1"
}

// messages garde ce que le moteur envoie au hub par Brancher.
type messages struct {
	mu sync.Mutex
	l  []agentproto.Message
}

func (m *messages) envoyer(typ string, v any) {
	msg, _ := agentproto.Nouveau(typ, v)
	m.mu.Lock()
	m.l = append(m.l, msg)
	m.mu.Unlock()
}

func (m *messages) types() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var r []string
	for _, x := range m.l {
		r = append(r, x.Type)
	}
	return r
}

// TestListeDuHub : les versions absentes sont téléchargées, vérifiées et
// rendues visibles ; une archive altérée ou introuvable est refusée et
// reste invisible ; scripts.ok le dit.
func TestListeDuHub(t *testing.T) {
	b := nouveauBanc(t)
	bon := archiveDe(t, "etapes", "")
	altere := append([]byte(nil), bon...)
	altere[100] ^= 1
	diag := archive(t, map[string]string{"relais.yaml": "nom: Diag\npublic: client\nexecutable: run.sh\n", "run.sh": "#!/bin/sh\n"})
	url := hubFaux(t, map[string][]byte{"diag/2.0.0": diag, "etapes/1.1.0": altere})
	c := &agentclient.Client{Jeton: "jeton-agent"}
	Brancher(c, b.m, func() string { return url })
	for _, typ := range []string{agentproto.TScripts, agentproto.TExecutionLancer, agentproto.TExecutionAnnuler, agentproto.TClePublication, agentproto.TListerValeurs} {
		if c.Gestionnaires[typ] == nil {
			t.Errorf("%s non branché", typ)
		}
	}
	liste := agentproto.Scripts{Version: 9, Liste: []agentproto.ScriptPublie{
		publie(b.k, "etapes", "1.0.0", bon, "client"),  // déjà là
		publie(b.k, "diag", "2.0.0", diag, "client"),   // à télécharger
		publie(b.k, "etapes", "1.1.0", bon, "client"),  // le hub sert une archive altérée
		publie(b.k, "absent", "1.0.0", diag, "client"), // 404
	}}
	ok := b.m.recevoirListe(context.Background(), liste)
	if ok.Version != 9 || strings.Join(ok.Refuses, ",") != "etapes@1.1.0,absent@1.0.0" {
		t.Fatalf("scripts.ok %+v", ok)
	}
	var noms []string
	for _, s := range b.m.Lister(true) {
		noms = append(noms, s.Slug+"@"+s.Version)
	}
	if strings.Join(noms, ",") != "diag@2.0.0,etapes@1.0.0" {
		t.Fatalf("visibles %v", noms)
	}
}

// TestLancementDuHub : execution.lancer d'un script signé non publié sur
// ce boîtier le télécharge à la demande, puis remonte étapes, sortie
// regroupée et fin ; un lancement impossible finit en -3 ; un message
// répété ne relance rien.
func TestLancementDuHub(t *testing.T) {
	b := nouveauBanc(t)
	diag := archive(t, map[string]string{"relais.yaml": "nom: Diag\npublic: technicien\nexecutable: run.sh\netapes: [Un]\n",
		"run.sh": "#!/bin/sh\necho \"@etape 1 ok\"\necho un\necho deux\n"})
	url := hubFaux(t, map[string][]byte{"diag/2.0.0": diag})
	Brancher(&agentclient.Client{Jeton: "jeton-agent"}, b.m, func() string { return url })
	hub := &messages{}
	l := agentproto.ExecutionLancer{ID: "x-9", Script: publie(b.k, "diag", "2.0.0", diag, "technicien"), Params: map[string]string{},
		Secrets: map[string]string{"RELAIS_ACCES_PASS": "deux"}, Origine: "hub"}
	b.m.lancerDuHub(l, hub.envoyer)
	types := hub.types()
	if len(types) < 3 || types[0] != agentproto.TExecutionEtat || types[len(types)-1] != agentproto.TExecutionFin {
		t.Fatalf("messages %v", types)
	}
	var lignes []string
	for _, m := range hub.l[1 : len(types)-1] {
		var sortie agentproto.ExecutionSortie
		if m.Type != agentproto.TExecutionSortie || m.Lire(&sortie) != nil || sortie.ID != "x-9" {
			t.Fatalf("message %s %s", m.Type, m.Data)
		}
		lignes = append(lignes, sortie.Lignes...)
	}
	if strings.Join(lignes, "|") != "un|"+Masque {
		t.Fatalf("sortie %q", lignes)
	}
	var fin agentproto.ExecutionFin
	hub.l[len(types)-1].Lire(&fin)
	if fin.ID != "x-9" || fin.Code != 0 {
		t.Fatalf("fin %+v", fin)
	}
	if b.m.g.visible("diag", "2.0.0") {
		t.Fatal("script téléchargé à la demande rendu visible")
	}

	// Répété : rien de plus.
	b.m.lancerDuHub(l, hub.envoyer)
	if len(hub.types()) != len(types) {
		t.Fatalf("message répété : %v", hub.types())
	}
	// Signature fausse : -3, rien de lancé.
	l.ID = "x-10"
	l.Script.Signature = publie(nouvelleCle(t), "diag", "2.0.0", diag, "technicien").Signature
	l.Script.Version = "2.0.1"
	b.m.lancerDuHub(l, hub.envoyer)
	dernier := hub.l[len(hub.l)-1]
	dernier.Lire(&fin)
	if len(hub.l) != len(types)+1 || dernier.Type != agentproto.TExecutionFin || fin.ID != "x-10" || fin.Code != agentproto.CodeLancement || fin.DerniereErreur == "" {
		t.Fatalf("lancement refusé : %s %+v", dernier.Type, fin)
	}
}

// TestOrigineDuHub : l'historique local garde l'origine reçue du hub si
// elle est connue (client : opération préparée ; hub), « hub » sinon ; une
// exécution client reste une exécution du hub (script téléchargé à la
// demande, pas d'execution.locale).
func TestOrigineDuHub(t *testing.T) {
	b := nouveauBanc(t)
	diag := archive(t, map[string]string{"relais.yaml": "nom: Diag\npublic: client\nexecutable: run.sh\n", "run.sh": "#!/bin/sh\necho un\n"})
	url := hubFaux(t, map[string][]byte{"diag/2.0.0": diag})
	Brancher(&agentclient.Client{Jeton: "jeton-agent"}, b.m, func() string { return url })
	hub := &messages{}
	for i, c := range []struct{ recue, gardee string }{
		{agentproto.OrigineClient, agentproto.OrigineClient}, {agentproto.OrigineHub, agentproto.OrigineHub},
		{agentproto.OrigineWeb, agentproto.OrigineHub}, {"inventee", agentproto.OrigineHub},
	} {
		id := fmt.Sprintf("x-%d", 20+i)
		b.m.lancerDuHub(agentproto.ExecutionLancer{ID: id, Script: publie(b.k, "diag", "2.0.0", diag, "client"), Params: map[string]string{},
			Origine: c.recue}, hub.envoyer)
		var trouvee bool
		for _, e := range b.m.Historique() {
			if e.ID == id {
				trouvee = true
				if e.Origine != c.gardee {
					t.Errorf("%s : origine %q, %q attendue", c.recue, e.Origine, c.gardee)
				}
			}
		}
		if !trouvee {
			t.Fatalf("%s : %s absente de l'historique (%v)", c.recue, id, hub.types())
		}
	}
	if l := b.hub.de(agentproto.TExecutionLocale); len(l) != 0 {
		t.Fatalf("%d execution.locale pour des exécutions du hub", len(l))
	}
}

// TestClePublicationDuHub : cle_publication répond confiance.etat ;
// Lister répond liste.
func TestClePublicationEtListe(t *testing.T) {
	b := nouveauBanc(t)
	c := &agentclient.Client{Jeton: "jeton-agent"}
	Brancher(c, b.m, func() string { return "" })
	// Sans connexion, l'envoi échoue sans bloquer le gestionnaire.
	autre := nouvelleCle(t)
	msg, _ := agentproto.Nouveau(agentproto.TClePublication, autre.annonce(nil))
	if err := c.Gestionnaires[agentproto.TClePublication](msg); err != nil {
		t.Fatal(err)
	}
	if l := b.m.ClesEnAttente(); len(l) != 1 || l[0].ID != autre.id {
		t.Fatalf("attente %+v", l)
	}
	if err := b.m.AccepterCle("lea", autre.id); err != nil {
		t.Fatal(err)
	}
	if l := b.hub.de(agentproto.TConfianceEtat); len(l) != 1 {
		t.Fatalf("confiance.etat après acceptation : %v", l)
	} else {
		var e agentproto.ConfianceEtat
		l[0].Lire(&e)
		if len(e.Cles) != 2 {
			t.Fatalf("%+v", e)
		}
	}
	v, err := b.m.Valeurs(context.Background(), "etapes", "1.0.0", "vlan")
	if err != nil || len(v) != 2 {
		t.Fatal(v, err)
	}
	j, _ := json.Marshal(agentproto.Liste{ID: "v-1", Valeurs: v})
	if !strings.Contains(string(j), `"valeurs":["10",{"valeur":"20","libelle":"VLAN 20"}]`) {
		t.Fatalf("liste %s", j)
	}
}
