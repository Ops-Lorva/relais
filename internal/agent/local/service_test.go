package local

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/pin"
)

// Données communes aux tests de contrat.
const (
	codeTest  = "K7Q49MZT"
	pinTest   = "482193"
	identTest = "jdupont"
	nomTest   = "Jeanne Dupont"
)

// fauxHubAppairage répond à POST /api/v1/pairing pour le seul code codeTest.
func fauxHubAppairage(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d agentproto.DemandeAppairage
		if r.URL.Path != "/api/v1/pairing" || json.NewDecoder(r.Body).Decode(&d) != nil || agentproto.NormaliserCode(d.Code) != codeTest {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"erreur":"code refusé"}`))
			return
		}
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{
			BoitierID: 4, Nom: "Relais-04", JetonAgent: "jeton", URLAgent: "https://relais.example.test/agent/v1",
		})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// nouveauReel rend le service réel sur un dossier d'état neuf, avec un
// technicien et un faux hub d'appairage.
func nouveauReel(t *testing.T) (Service, string) {
	t.Helper()
	dossier, echange := t.TempDir(), t.TempDir()
	kdf, err := pin.Nouveaux()
	if err != nil {
		t.Fatal(err)
	}
	e, err := pin.Empreinte(pinTest, kdf)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(agentproto.Techniciens{Version: 1, Liste: []agentproto.Technicien{
		{UtilisateurID: 7, Identifiant: identTest, Nom: nomTest, KDF: kdf, Empreinte: base64.StdEncoding.EncodeToString(e)},
	}})
	if err := os.WriteFile(filepath.Join(dossier, "techniciens.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	hub := fauxHubAppairage(t)
	etat := filepath.Join(dossier, "agent.json")
	s := Nouveau(Composants{
		Dossier: dossier,
		Echange: echange,
		Etat:    func() agentproto.Etat { return agentproto.Etat{} },
		Hub: func() EtatHub {
			e, ok, _ := agentclient.LireEtat(etat)
			return EtatHub{Provisionne: ok, Nom: e.Nom, BoitierID: e.BoitierID}
		},
		// Même chemin que relais-agent appairer, sans le tunnel.
		Appairer: func(ctx context.Context, url, code string) error {
			if url != "https://relais.example.test" {
				return errors.New("hub inattendu " + url)
			}
			rep, err := agentclient.Appairer(ctx, hub, true, agentproto.DemandeAppairage{Code: code, NomHote: "relais-04"})
			if err != nil {
				return err
			}
			return agentclient.EcrireEtat(etat, agentclient.EtatDepuisAppairage(rep, "privee", nil))
		},
		Reglages: func() agentproto.Reglages { return agentproto.Reglages{} },
	})
	return s, dossier
}

func nouveauFaux(t *testing.T) Service {
	return &Faux{
		CodeAppairage:    codeTest,
		ListeTechniciens: []agentproto.Technicien{{UtilisateurID: 7, Identifiant: identTest, Nom: nomTest, Empreinte: "x"}},
		PINs:             map[string]string{identTest: pinTest},
	}
}

// contrat vérifie ce que la page web et le menu attendent de tout Service.
func contrat(t *testing.T, s Service) {
	t.Run("techniciens", func(t *testing.T) {
		l := s.Techniciens()
		if len(l) != 1 || l[0].Identifiant != identTest || l[0].Nom != nomTest || l[0].Empreinte != "" || len(l[0].KDF.Sel) != 0 {
			t.Fatalf("liste %+v", l)
		}
		id, err := s.EntrerTechnicien(identTest, pinTest, "ssh", "")
		if err != nil || id.UtilisateurID != 7 || id.Identifiant != identTest || id.Nom != nomTest || id.Origine != "ssh" {
			t.Fatalf("%+v %v", id, err)
		}
		_, e1 := s.EntrerTechnicien(identTest, "000000", "ssh", "")
		_, e2 := s.EntrerTechnicien("inconnu", pinTest, "ssh", "")
		if !errors.Is(e1, ErrRefuse) || !errors.Is(e2, ErrRefuse) || e1.Error() != e2.Error() {
			t.Fatalf("refus discernables : %v / %v", e1, e2)
		}
	})
	t.Run("fichiers", func(t *testing.T) {
		id := Identite{Identifiant: identTest, Origine: "web"}
		f, err := s.DeposerFichier(id, "show-run.txt", strings.NewReader("hostname SW1"))
		if err != nil || f.Nom != "show-run.txt" || f.Dossier != "echange" || f.Taille != 12 {
			t.Fatalf("%+v %v", f, err)
		}
		if _, err := s.DeposerFichier(id, "show-run.txt", strings.NewReader("x")); !errors.Is(err, ErrExiste) {
			t.Fatalf("écrasement : %v", err)
		}
		l, err := s.Fichiers("echange")
		if err != nil || len(l) != 1 || l[0].Nom != "show-run.txt" || l[0].Taille != 12 {
			t.Fatalf("%+v %v", l, err)
		}
		r, fi, err := s.OuvrirFichier("echange", "show-run.txt")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		r.Close()
		if string(b) != "hostname SW1" || fi.Taille != 12 {
			t.Fatalf("%q %+v", b, fi)
		}
		if _, err := s.Fichiers("ailleurs"); err == nil {
			t.Fatal("dossier inconnu accepté")
		}
		if _, _, err := s.OuvrirFichier("echange", "absent.txt"); err == nil {
			t.Fatal("fichier absent ouvert")
		}
	})
	t.Run("appairage", func(t *testing.T) {
		if s.Hub().Provisionne {
			t.Fatal("provisionné d'emblée")
		}
		if err := s.Appairer(context.Background(), "https://relais.example.test", "AAAA-BBBB"); err == nil || s.Hub().Provisionne {
			t.Fatalf("mauvais code accepté : %v", err)
		}
		if err := s.Appairer(context.Background(), "https://relais.example.test", "k7q4-9mzt"); err != nil || !s.Hub().Provisionne {
			t.Fatalf("%v %+v", err, s.Hub())
		}
		// Appairé, le Wi‑Fi se change sur le hub, et un second appairage
		// est refusé.
		if err := s.ChangerWifiLocal(Identite{}, "autre", "mot-de-passe"); !errors.Is(err, ErrGereParLeHub) {
			t.Fatalf("Wi‑Fi : %v", err)
		}
		if err := s.Appairer(context.Background(), "https://relais.example.test", "k7q4-9mzt"); err == nil {
			t.Fatal("réappairé par-dessus un appairage")
		}
	})
}

// Le Faux, le service réel et le client de la socket passent les mêmes
// tests de contrat.
func TestFauxConforme(t *testing.T) {
	t.Run("faux", func(t *testing.T) { contrat(t, nouveauFaux(t)) })
	t.Run("reel", func(t *testing.T) { s, _ := nouveauReel(t); contrat(t, s) })
	t.Run("socket-faux", func(t *testing.T) { contrat(t, parLaSocket(t, nouveauFaux(t))) })
	t.Run("socket-reel", func(t *testing.T) { s, _ := nouveauReel(t); contrat(t, parLaSocket(t, s)) })
}

func TestAppairerLocal(t *testing.T) {
	s, dossier := nouveauReel(t)
	if err := s.Appairer(context.Background(), "https://relais.example.test", "K7Q4-9MZT"); err != nil {
		t.Fatal(err)
	}
	e, ok, err := agentclient.LireEtat(filepath.Join(dossier, "agent.json"))
	if err != nil || !ok || e.Jeton != "jeton" || e.BoitierID != 4 {
		t.Fatalf("agent.json : %+v %v %v", e, ok, err)
	}
	if h := s.Hub(); !h.Provisionne || h.Nom != "Relais-04" {
		t.Fatalf("%+v", h)
	}
}

func TestRevocationNonProvisionne(t *testing.T) {
	s, dossier := nouveauReel(t)
	if err := s.Appairer(context.Background(), "https://relais.example.test", codeTest); err != nil {
		t.Fatal(err)
	}
	if err := agentclient.Revoquer(filepath.Join(dossier, "agent.json"), time.Now()); err != nil {
		t.Fatal(err)
	}
	// Non provisionné : plus de techniciens, le service reste en local et
	// se réappaire.
	if s.Hub().Provisionne || len(s.Techniciens()) != 0 {
		t.Fatalf("%+v %+v", s.Hub(), s.Techniciens())
	}
	if _, err := s.EntrerTechnicien(identTest, pinTest, "web", ""); !errors.Is(err, ErrRefuse) {
		t.Fatalf("technicien d'un boîtier révoqué : %v", err)
	}
	if _, err := s.DeposerFichier(Identite{}, "note.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if err := s.Appairer(context.Background(), "https://relais.example.test", codeTest); err != nil || !s.Hub().Provisionne {
		t.Fatalf("réappairage : %v", err)
	}
	if l, _ := filepath.Glob(filepath.Join(dossier, "*.revoque-*")); len(l) != 2 {
		t.Fatalf("renommés : %v", l)
	}
}

func TestWifiLocalAvantRattachement(t *testing.T) {
	f := &Faux{EtatWifi: agentproto.EtatWifi{SSID: "Relais-04", Source: "local"}}
	if err := f.ChangerWifiLocal(Identite{}, "autre", "mot-de-passe"); err != nil {
		t.Fatal(err)
	}
	f.EtatHub.Provisionne = true
	if err := f.ChangerWifiLocal(Identite{}, "encore", "mot-de-passe"); !errors.Is(err, ErrGereParLeHub) {
		t.Fatal(err)
	}
}

func TestConnexionSSHRemontee(t *testing.T) {
	var recus []agentproto.Message
	s := Nouveau(Composants{Dossier: t.TempDir(), Envoyer: func(m agentproto.Message) error { recus = append(recus, m); return nil }})
	c := agentproto.SSHConnexion{UtilisateurID: 7, Empreinte: "SHA256:abc", Origine: "192.0.2.40", Action: "entree", Quand: 1796227200}
	if err := s.ConnexionSSH(c); err != nil {
		t.Fatal(err)
	}
	var lu agentproto.SSHConnexion
	if len(recus) != 1 || recus[0].Type != agentproto.TSSHConnexion || recus[0].Lire(&lu) != nil || lu != c {
		t.Fatalf("%+v", recus)
	}
}

// moteurLancements note les lancements.
type moteurLancements struct {
	scripts.Indisponible
	lances []scripts.Demande
}

func (m *moteurLancements) Lancer(_ context.Context, d scripts.Demande) (string, error) {
	m.lances = append(m.lances, d)
	return "l-1", nil
}

// TestOperationEnCoursBloqueLeClient : une opération préparée démarrée,
// le client ne lance rien d'autre (script, profil) ; le technicien garde
// la main.
func TestOperationEnCoursBloqueLeClient(t *testing.T) {
	ops := operations.Nouveau(operations.Composants{Dossier: t.TempDir()})
	ops.Relier(context.Background(), func(agentproto.Message) error { return nil }, nil)
	m := &moteurLancements{}
	s := Nouveau(Composants{Dossier: t.TempDir(), Echange: t.TempDir(), Scripts: m, Operations: ops})
	if s.Operations() != ops {
		t.Fatal("opérations non transmises")
	}
	if _, err := s.Scripts().Lancer(context.Background(), scripts.Demande{Slug: "ping"}); err != nil {
		t.Fatalf("sans opération : %v", err)
	}
	o, _ := agentproto.Nouveau(agentproto.TOperation, agentproto.Operation{ID: 42, Titre: "Mise à jour",
		Script: agentproto.ScriptPublie{Slug: "mise-a-jour-ios", Version: "1.0.0", Public: "client"}, Jusqua: time.Now().Add(time.Hour).Unix()})
	if err := ops.Gerer(o); err != nil {
		t.Fatal(err)
	}
	if err := ops.Demarrer(42); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Scripts().Lancer(context.Background(), scripts.Demande{Slug: "ping"}); !errors.Is(err, ErrOperationEnCours) {
		t.Fatalf("client pendant l'opération : %v", err)
	}
	if err := s.ActiverProfil(Identite{Origine: "web"}, "Clinique Nord"); !errors.Is(err, ErrOperationEnCours) {
		t.Fatalf("profil pendant l'opération : %v", err)
	}
	if _, err := s.Scripts().Lancer(context.Background(), scripts.Demande{Slug: "ping", Technicien: true}); err != nil {
		t.Fatalf("technicien : %v", err)
	}
	if len(m.lances) != 2 {
		t.Fatalf("%d lancements", len(m.lances))
	}
}
