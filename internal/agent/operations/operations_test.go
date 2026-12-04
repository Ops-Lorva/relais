package operations

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// horloge est une heure réglable.
type horloge struct {
	mu sync.Mutex
	t  time.Time
}

func (h *horloge) maintenant() time.Time   { h.mu.Lock(); defer h.mu.Unlock(); return h.t }
func (h *horloge) avancer(d time.Duration) { h.mu.Lock(); h.t = h.t.Add(d); h.mu.Unlock() }

// fauxMoteur joue une exécution : deux étapes, puis la fin.
type fauxMoteur struct {
	scripts.Indisponible
	mu    sync.Mutex
	execs map[string]agentproto.ExecutionFin
}

func (m *fauxMoteur) lancer(id string, code int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.execs == nil {
		m.execs = map[string]agentproto.ExecutionFin{}
	}
	m.execs[id] = agentproto.ExecutionFin{ID: id, Code: code}
}

func (m *fauxMoteur) Suivre(id string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error) {
	m.mu.Lock()
	fin, ok := m.execs[id]
	m.mu.Unlock()
	if !ok {
		return nil, nil, nil, scripts.ErrInconnu
	}
	etapes, lignes := make(chan agentproto.ExecutionEtat, 4), make(chan string, 1)
	etapes <- agentproto.ExecutionEtat{ID: id, Etape: 1, Statut: agentproto.StatutOK}
	if fin.Code == 0 {
		etapes <- agentproto.ExecutionEtat{ID: id, Etape: 2, Statut: agentproto.StatutOK}
	} else {
		etapes <- agentproto.ExecutionEtat{ID: id, Etape: 2, Statut: agentproto.StatutKO}
	}
	lignes <- "Image vérifiée"
	close(etapes)
	close(lignes)
	return etapes, lignes, func() agentproto.ExecutionFin { return fin }, nil
}

// hub note les messages envoyés ; horsLigne : ErrHorsLigne.
type hub struct {
	mu        sync.Mutex
	horsLigne bool
	recus     []agentproto.Message
}

func (h *hub) envoyer(m agentproto.Message) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.horsLigne {
		return agentclient.ErrHorsLigne
	}
	h.recus = append(h.recus, m)
	return nil
}

func (h *hub) types(typ string) []agentproto.Message {
	h.mu.Lock()
	defer h.mu.Unlock()
	var l []agentproto.Message
	for _, m := range h.recus {
		if m.Type == typ {
			l = append(l, m)
		}
	}
	return l
}

type banc struct {
	s       *Service
	h       *hub
	m       *fauxMoteur
	clock   *horloge
	dossier string
	prepare []agentproto.FichierPreparer
	mu      sync.Mutex
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	b := &banc{h: &hub{}, m: &fauxMoteur{}, clock: &horloge{t: time.Unix(1796227200, 0)}, dossier: t.TempDir()}
	b.s = b.ouvrir()
	return b
}

func (b *banc) ouvrir() *Service {
	s := Nouveau(Composants{Dossier: b.dossier, Moteur: b.m, Maintenant: b.clock.maintenant})
	s.Relier(context.Background(), b.h.envoyer, func(_ context.Context, f agentproto.FichierPreparer) error {
		b.mu.Lock()
		b.prepare = append(b.prepare, f)
		b.mu.Unlock()
		return nil
	})
	return s
}

func message(t *testing.T, typ string, v any) agentproto.Message {
	t.Helper()
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func operationTest(b *banc) agentproto.Operation {
	return agentproto.Operation{
		ID: 42, Titre: "Mise à jour de sw-accueil",
		Script:    agentproto.ScriptPublie{Slug: "mise-a-jour-ios", Version: "1.0.0", Public: "client"},
		Params:    map[string]string{"image": "c2960x-universalk9-mz.152-7.E9.bin", "liberer_flash": "true"},
		Connexion: "console:console1",
		Jusqua:    b.clock.maintenant().Add(72 * time.Hour).Unix(),
		Etapes:    []string{"Équipement détecté", "Image vérifiée"},
	}
}

func lancement(o agentproto.Operation, id string) agentproto.ExecutionLancer {
	return agentproto.ExecutionLancer{ID: id, Script: o.Script, Params: o.Params, Connexion: o.Connexion,
		Origine: agentproto.OrigineClient, Secrets: map[string]string{"RELAIS_ID_ADMIN_MDP": "s3cret-du-lancement"}}
}

// attendre attend que la vue courante soit dans l'état etat.
func attendre(t *testing.T, s *Service, etat string) Vue {
	t.Helper()
	for i := 0; i < 300; i++ {
		if v, ok := s.Courante(); ok && v.Etat == etat {
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
	v, ok := s.Courante()
	t.Fatalf("état %q attendu : %+v (%v)", etat, v, ok)
	return Vue{}
}

// TestCycleOperation : reçue, prête, démarrée par le client, liée à
// l'exécution du hub, suivie jusqu'à la fin.
func TestCycleOperation(t *testing.T) {
	b := nouveauBanc(t)
	if _, ok := b.s.Courante(); ok || b.s.Occupe() {
		t.Fatal("opération sans en avoir reçu")
	}
	o := operationTest(b)
	if err := b.s.Gerer(message(t, agentproto.TOperation, o)); err != nil {
		t.Fatal(err)
	}
	v := attendre(t, b.s, EtatPrete)
	if v.ID != 42 || v.Titre != o.Titre || len(v.Etapes) != 2 || v.Etapes[0].Libelle != "Équipement détecté" {
		t.Fatalf("%+v", v)
	}
	if err := b.s.Demarrer(42); err != nil {
		t.Fatal(err)
	}
	d := b.h.types(agentproto.TOperationDemarrer)
	var od agentproto.OperationDemarrer
	if len(d) != 1 || d[0].Lire(&od) != nil || od.ID != 42 {
		t.Fatalf("operation.demarrer %+v", d)
	}
	if !b.s.Occupe() {
		t.Fatal("pas occupé pendant le démarrage")
	}
	// Une seconde pression ne relance rien.
	if err := b.s.Demarrer(42); !errors.Is(err, ErrIndisponible) {
		t.Fatalf("relancée : %v", err)
	}
	b.m.lancer("h-0a1b", 0)
	if !b.s.Accepter(lancement(o, "h-0a1b")) {
		t.Fatal("lancement de l'opération refusé")
	}
	v = attendre(t, b.s, EtatTerminee)
	if v.Etapes[0].Statut != agentproto.StatutOK || v.Etapes[1].Statut != agentproto.StatutOK || b.s.Occupe() {
		t.Fatalf("%+v", v)
	}
	// Terminée : ne se relance pas.
	if err := b.s.Demarrer(42); !errors.Is(err, ErrIndisponible) {
		t.Fatalf("relancée : %v", err)
	}
	// Un échec se lit aussi.
	o2 := operationTest(b)
	o2.ID = 43
	b.s.Gerer(message(t, agentproto.TOperation, o2))
	attendre(t, b.s, EtatPrete)
	b.s.Demarrer(43)
	b.m.lancer("h-0a1c", 1)
	b.s.Accepter(lancement(o2, "h-0a1c"))
	v = attendre(t, b.s, EtatEchec)
	if v.ID != 43 || v.Etapes[1].Statut != agentproto.StatutKO {
		t.Fatalf("%+v", v)
	}
}

// TestClientNeChoisitPas : le boîtier ne lance que l'opération démarrée,
// telle que préparée : ni autre script, ni autres paramètres, ni autre
// connexion, ni script réservé aux techniciens.
func TestClientNeChoisitPas(t *testing.T) {
	b := nouveauBanc(t)
	o := operationTest(b)
	// Une exécution « client » sans opération démarrée est refusée.
	if b.s.Accepter(lancement(o, "h-0001")) {
		t.Fatal("exécution client acceptée sans opération")
	}
	b.s.Gerer(message(t, agentproto.TOperation, o))
	attendre(t, b.s, EtatPrete)
	if b.s.Accepter(lancement(o, "h-0002")) {
		t.Fatal("exécution client acceptée avant le bouton")
	}
	if err := b.s.Demarrer(41); !errors.Is(err, ErrIndisponible) {
		t.Fatalf("opération inconnue : %v", err)
	}
	b.s.Demarrer(42)
	autres := []func(*agentproto.ExecutionLancer){
		func(l *agentproto.ExecutionLancer) {
			l.Params = map[string]string{"image": "autre.bin", "liberer_flash": "true"}
		},
		func(l *agentproto.ExecutionLancer) {
			l.Params = map[string]string{"image": o.Params["image"], "liberer_flash": "true", "forcer": "oui"}
		},
		func(l *agentproto.ExecutionLancer) { l.Script.Slug = "autre" },
		func(l *agentproto.ExecutionLancer) { l.Script.Version = "0.9.0" },
		func(l *agentproto.ExecutionLancer) { l.Connexion = "console:console2" },
		func(l *agentproto.ExecutionLancer) { l.Local = true },
	}
	for i, changer := range autres {
		l := lancement(o, "h-0003")
		changer(&l)
		if b.s.Accepter(l) {
			t.Fatalf("lancement %d accepté : %+v", i, l)
		}
	}
	// Chaque refus est dit au hub (lancement impossible).
	fins := b.h.types(agentproto.TExecutionFin)
	var f agentproto.ExecutionFin
	if len(fins) != len(autres)+2 || fins[0].Lire(&f) != nil || f.Code != agentproto.CodeLancement || f.ID != "h-0001" {
		t.Fatalf("fins %d : %+v", len(fins), f)
	}
	// Une exécution hors mode client n'est pas l'affaire des opérations.
	if !b.s.Accepter(agentproto.ExecutionLancer{ID: "h-0004", Origine: agentproto.OrigineHub}) {
		t.Fatal("exécution du hub refusée")
	}
	// Un script réservé aux techniciens n'est jamais gardé.
	o2 := operationTest(b)
	o2.ID, o2.Script.Public = 44, "technicien"
	if err := b.s.Gerer(message(t, agentproto.TOperation, o2)); err == nil {
		t.Fatal("opération technicien gardée")
	}
	if v, _ := b.s.Courante(); v.ID == 44 {
		t.Fatal("opération technicien proposée")
	}
}

// TestOperationExpiree : 7 jours au plus ; expirée ou annulée, elle ne se
// propose ni ne se lance.
func TestOperationExpiree(t *testing.T) {
	b := nouveauBanc(t)
	o := operationTest(b)
	o.Jusqua = b.clock.maintenant().Add(30 * 24 * time.Hour).Unix()
	o.Fichiers = []agentproto.FichierPreparer{{ID: 7, Nom: "c2960x.bin", Taille: 10, Jusqua: o.Jusqua}}
	b.s.Gerer(message(t, agentproto.TOperation, o))
	v := attendre(t, b.s, EtatPrete)
	if max := b.clock.maintenant().Add(7 * 24 * time.Hour).Unix(); v.Jusqua != max {
		t.Fatalf("gardée jusqu'à %d, %d au plus", v.Jusqua, max)
	}
	b.mu.Lock()
	if len(b.prepare) != 1 || b.prepare[0].Jusqua != v.Jusqua {
		t.Fatalf("fichiers %+v", b.prepare)
	}
	b.mu.Unlock()
	if len(b.h.types(agentproto.TFichierPret)) != 1 {
		t.Fatal("fichier.pret non envoyé")
	}
	b.clock.avancer(7*24*time.Hour + time.Second)
	if _, ok := b.s.Courante(); ok {
		t.Fatal("expirée encore proposée")
	}
	if err := b.s.Demarrer(42); !errors.Is(err, ErrIndisponible) {
		t.Fatalf("expirée lancée : %v", err)
	}
	// Déjà expirée à la réception : ignorée.
	o.ID, o.Jusqua = 45, b.clock.maintenant().Unix()-1
	if err := b.s.Gerer(message(t, agentproto.TOperation, o)); err == nil {
		t.Fatal("expirée gardée")
	}
	if len(b.h.types(agentproto.TOperationDemarrer)) != 0 {
		t.Fatal("operation.demarrer envoyé")
	}
}

func TestOperationAnnulee(t *testing.T) {
	b := nouveauBanc(t)
	o := operationTest(b)
	b.s.Gerer(message(t, agentproto.TOperation, o))
	attendre(t, b.s, EtatPrete)
	if err := b.s.Gerer(message(t, agentproto.TOperationAnnuler, agentproto.OperationAnnuler{ID: 42})); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.s.Courante(); ok {
		t.Fatal("annulée encore proposée")
	}
	if err := b.s.Demarrer(42); !errors.Is(err, ErrIndisponible) {
		t.Fatalf("annulée lancée : %v", err)
	}
	// Renvoyée par le hub après l'annulation : reste annulée.
	b.s.Gerer(message(t, agentproto.TOperation, o))
	if _, ok := b.s.Courante(); ok {
		t.Fatal("annulée ressuscitée")
	}
	// Refusée par le hub après le bouton (expirée, annulée, refus
	// définitif : operation.annuler) : rien ne se lance, et le client le
	// voit.
	o.ID = 46
	b.s.Gerer(message(t, agentproto.TOperation, o))
	attendre(t, b.s, EtatPrete)
	b.s.Demarrer(46)
	b.s.Gerer(message(t, agentproto.TOperationAnnuler, agentproto.OperationAnnuler{ID: 46}))
	if b.s.Accepter(lancement(o, "h-0a1d")) {
		t.Fatal("annulée lancée par le hub")
	}
	if v, ok := b.s.Courante(); !ok || v.ID != 46 || v.Etat != EtatAnnulee || v.Erreur != ErreurRefusee || b.s.Occupe() {
		t.Fatalf("refus non montré : %+v %v", v, ok)
	}
	if err := b.s.Demarrer(46); !errors.Is(err, ErrIndisponible) {
		t.Fatalf("refusée relancée : %v", err)
	}
	// Relue au redémarrage : toujours annulée.
	if v, _ := b.ouvrir().Courante(); v.Etat != EtatAnnulee {
		t.Fatalf("relue %+v", v)
	}
	// operation.annuler renvoyé à chaque connexion, même pour un id
	// inconnu : accepté sans erreur.
	for _, id := range []int64{42, 46, 99} {
		if err := b.s.Gerer(message(t, agentproto.TOperationAnnuler, agentproto.OperationAnnuler{ID: id})); err != nil {
			t.Fatalf("annuler %d : %v", id, err)
		}
	}
	o.ID = 99
	b.s.Gerer(message(t, agentproto.TOperation, o))
	if err := b.s.Demarrer(99); !errors.Is(err, ErrIndisponible) {
		t.Fatalf("annulée avant d'arriver, lancée : %v", err)
	}
}

// TestRenvoiParID : la même opération renvoyée à chaque connexion
// remplace la précédente, sans la repréparer ni la faire disparaître.
func TestRenvoiParID(t *testing.T) {
	b := nouveauBanc(t)
	o := operationTest(b)
	o.Fichiers = []agentproto.FichierPreparer{{ID: 7, Nom: "c2960x.bin", Taille: 10, Jusqua: o.Jusqua}}
	b.s.Gerer(message(t, agentproto.TOperation, o))
	attendre(t, b.s, EtatPrete)
	o.Titre = "Mise à jour de sw-accueil (bis)"
	if err := b.s.Gerer(message(t, agentproto.TOperation, o)); err != nil {
		t.Fatal(err)
	}
	if v, _ := b.s.Courante(); v.Etat != EtatPrete || v.Titre != o.Titre {
		t.Fatalf("%+v", v)
	}
	b.mu.Lock()
	n := len(b.prepare)
	b.mu.Unlock()
	if n != 1 {
		t.Fatalf("fichier préparé %d fois", n)
	}
	// Un autre fichier : repréparé.
	o.Fichiers[0].ID = 8
	b.s.Gerer(message(t, agentproto.TOperation, o))
	attendre(t, b.s, EtatPrete)
	b.mu.Lock()
	n = len(b.prepare)
	b.mu.Unlock()
	if n != 2 {
		t.Fatalf("fichier préparé %d fois", n)
	}
}

// TestSansHubAuLancement : hub injoignable au bouton, rien ne démarre et
// le client le voit ; hub muet après le bouton, l'opération redevient
// prête.
func TestSansHubAuLancement(t *testing.T) {
	b := nouveauBanc(t)
	o := operationTest(b)
	b.s.Gerer(message(t, agentproto.TOperation, o))
	attendre(t, b.s, EtatPrete)
	b.h.mu.Lock()
	b.h.horsLigne = true
	b.h.mu.Unlock()
	if err := b.s.Demarrer(42); !errors.Is(err, ErrHubInjoignable) {
		t.Fatalf("%v", err)
	}
	if v, _ := b.s.Courante(); v.Etat != EtatPrete || v.Erreur != ErreurHub || b.s.Occupe() {
		t.Fatalf("%+v", v)
	}
	// Rien n'est gardé pour plus tard : le hub revenu, rien ne part seul.
	b.h.mu.Lock()
	b.h.horsLigne = false
	b.h.mu.Unlock()
	if len(b.h.types(agentproto.TOperationDemarrer)) != 0 {
		t.Fatal("operation.demarrer gardé")
	}
	// Bouton, puis aucune réponse du hub (refus passager) : prête à
	// nouveau, le client peut réessayer.
	if err := b.s.Demarrer(42); err != nil {
		t.Fatal(err)
	}
	b.clock.avancer(delaiReponse + time.Second)
	if v, _ := b.s.Courante(); v.Etat != EtatPrete || v.Erreur != ErreurSansReponse || b.s.Occupe() {
		t.Fatalf("%+v", v)
	}
	if b.s.Accepter(lancement(o, "h-0a1e")) {
		t.Fatal("lancement tardif accepté")
	}
	// Sans lien au hub du tout (boîtier jamais connecté) : pareil.
	s := Nouveau(Composants{Dossier: t.TempDir(), Moteur: b.m, Maintenant: b.clock.maintenant})
	s.Gerer(message(t, agentproto.TOperation, operationTest(b)))
	if err := s.Demarrer(42); !errors.Is(err, ErrHubInjoignable) {
		t.Fatalf("%v", err)
	}
}

// TestReponseTardiveRefusee : execution.lancer arrivé après le délai est
// refusé ; le hub, qui a clos l'opération, renvoie operation.annuler (au
// refus ou au nouvel appui) : le client voit « annulée, refusée », pas
// « pas de réponse » jusqu'à l'expiration.
func TestReponseTardiveRefusee(t *testing.T) {
	for _, nouvelAppui := range []bool{false, true} {
		b := nouveauBanc(t)
		o := operationTest(b)
		b.s.Gerer(message(t, agentproto.TOperation, o))
		attendre(t, b.s, EtatPrete)
		if err := b.s.Demarrer(42); err != nil {
			t.Fatal(err)
		}
		b.clock.avancer(delaiReponse + time.Second)
		if b.s.Accepter(lancement(o, "h-0a1f")) {
			t.Fatal("lancement tardif accepté")
		}
		if nouvelAppui {
			if err := b.s.Demarrer(42); err != nil {
				t.Fatal(err)
			}
		}
		b.s.Gerer(message(t, agentproto.TOperationAnnuler, agentproto.OperationAnnuler{ID: 42}))
		if v, ok := b.s.Courante(); !ok || v.Etat != EtatAnnulee || v.Erreur != ErreurRefusee || b.s.Occupe() {
			t.Fatalf("nouvel appui %v : %+v %v", nouvelAppui, v, ok)
		}
		if err := b.s.Demarrer(42); !errors.Is(err, ErrIndisponible) {
			t.Fatalf("relancée : %v", err)
		}
	}
}

// TestUneSeuleALaFois : une opération en cours, aucune autre ne démarre.
func TestUneSeuleALaFois(t *testing.T) {
	b := nouveauBanc(t)
	o := operationTest(b)
	b.s.Gerer(message(t, agentproto.TOperation, o))
	o.ID = 47
	b.s.Gerer(message(t, agentproto.TOperation, o))
	attendre(t, b.s, EtatPrete)
	if err := b.s.Demarrer(42); err != nil {
		t.Fatal(err)
	}
	if err := b.s.Demarrer(47); !errors.Is(err, ErrOccupe) {
		t.Fatalf("%v", err)
	}
	if v, _ := b.s.Courante(); v.ID != 42 {
		t.Fatalf("courante %+v", v)
	}
}

// TestSecretsJamaisSurDisque : ni les champs inattendus d'une opération,
// ni les secrets du lancement ne sont écrits sur le boîtier.
func TestSecretsJamaisSurDisque(t *testing.T) {
	b := nouveauBanc(t)
	o := operationTest(b)
	brut, _ := json.Marshal(o)
	var champs map[string]any
	json.Unmarshal(brut, &champs)
	champs["secrets"] = map[string]string{"mdp": "s3cret-de-l-operation"}
	champs["identifiant"] = map[string]string{"mot_de_passe": "s3cret-identifiant"}
	brut, _ = json.Marshal(champs)
	if err := b.s.Gerer(agentproto.Message{Type: agentproto.TOperation, Data: brut}); err != nil {
		t.Fatal(err)
	}
	attendre(t, b.s, EtatPrete)
	b.s.Demarrer(42)
	b.m.lancer("h-0a1f", 0)
	b.s.Accepter(lancement(o, "h-0a1f"))
	attendre(t, b.s, EtatTerminee)
	if _, err := os.Stat(filepath.Join(b.dossier, fichierOperations)); err != nil {
		t.Fatalf("operations.json : %v", err)
	}
	filepath.WalkDir(b.dossier, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		c, _ := os.ReadFile(p)
		if strings.Contains(string(c), "s3cret") {
			t.Fatalf("secret écrit dans %s :\n%s", p, c)
		}
		return nil
	})
}

// TestRelueAuRedemarrage : gardée sur disque ; démarrée sans réponse,
// elle redevient prête ; en cours, l'agent arrêté l'a interrompue.
func TestRelueAuRedemarrage(t *testing.T) {
	b := nouveauBanc(t)
	o := operationTest(b)
	b.s.Gerer(message(t, agentproto.TOperation, o))
	attendre(t, b.s, EtatPrete)
	b.s.Demarrer(42)
	if v, ok := b.ouvrir().Courante(); !ok || v.Etat != EtatPrete || v.Titre != o.Titre {
		t.Fatalf("%+v %v", v, ok)
	}
	b.s.Accepter(lancement(o, "h-0b00")) // jamais lancée par le moteur
	if v, _ := b.ouvrir().Courante(); v.Etat != EtatEchec {
		t.Fatalf("%+v", v)
	}
}
