package evenements

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPublierNonBloquant(t *testing.T) {
	b := NouveauBus()
	bloque := make(chan struct{})
	defer close(bloque)
	b.Abonner(func(Evenement) { <-bloque })
	debut := time.Now()
	for i := 0; i < 2000; i++ {
		b.Publier(Evenement{Type: BoitierEnLigne})
	}
	if d := time.Since(debut); d > 50*time.Millisecond {
		t.Fatalf("2 000 publications en %v", d)
	}
	if b.Pertes() == 0 {
		t.Fatal("aucune perte comptée malgré un abonné bloqué")
	}
}

func TestAbonnesRecoivent(t *testing.T) {
	b := NouveauBus()
	var mu sync.Mutex
	var recus []Evenement
	fait := make(chan struct{}, 2)
	for range 2 {
		b.Abonner(func(e Evenement) {
			mu.Lock()
			recus = append(recus, e)
			mu.Unlock()
			fait <- struct{}{}
		})
	}
	b.Publier(Evenement{Type: BoitierAppaire, Detail: map[string]string{"nom": "boitier-1"}})
	for range 2 {
		select {
		case <-fait:
		case <-time.After(2 * time.Second):
			t.Fatal("événement non reçu")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, e := range recus {
		if e.Type != BoitierAppaire || e.Quand.IsZero() || e.Detail["nom"] != "boitier-1" {
			t.Fatalf("événement reçu %+v", e)
		}
	}
}

func TestCatalogueComplet(t *testing.T) {
	types := []Type{BoitierEnLigne, BoitierHorsLigne, BoitierAppaire, BoitierRevoque, BoitierDeplace,
		BoitierTechnicien, BoitierPINRefuse, TerminalOuvert, UtilisateurCree, UtilisateurDesactive,
		ConnexionEchecs, CompteSecurite, ReglagesModifies, TunnelRenumerote, HubSauvegardeEchec,
		BoitierProfilRetour, BoitierSSH, ExecutionEchec, MajAgentEchec, CleNonReconnue, IsolementReseau,
		OperationTerminee, OperationEchec, EquipementNonRevenu, CLIRequestPending, UtilisateurDroits, HubSauvegardeRetention}
	vus := map[Type]int{}
	for _, d := range Catalogue {
		vus[d.Type]++
		if d.Audience == 0 {
			t.Errorf("%s sans audience", d.Type)
		}
		if d.Obligatoire && !d.ParDefaut {
			t.Errorf("%s obligatoire mais pas par défaut", d.Type)
		}
	}
	for _, ty := range types {
		if vus[ty] != 1 {
			t.Errorf("%s : %d définition(s)", ty, vus[ty])
		}
	}
	if len(Catalogue) != len(types) {
		t.Errorf("%d définitions, %d types", len(Catalogue), len(types))
	}
	if d, ok := Definir(CompteSecurite); !ok || !d.Obligatoire || d.Audience != AudienceCompte {
		t.Errorf("compte.securite : %+v", d)
	}
	if d, _ := Definir(ConnexionEchecs); d.Audience != AudienceAdmin|AudienceCompte {
		t.Errorf("connexion.echecs : audience %v", d.Audience)
	}
	if d, _ := Definir(BoitierProfilRetour); d.Type != "boitier.profil_retour" || d.Audience != AudienceSite || !d.ParDefaut {
		t.Errorf("boitier.profil_retour : %+v", d)
	}
	if d, _ := Definir(BoitierSSH); d.Type != "boitier.ssh" || d.Audience != AudienceSite || d.ParDefaut {
		t.Errorf("boitier.ssh : %+v", d)
	}
	for ty, a := range map[Type]Audience{"execution.echec": AudienceSite, "maj_agent.echec": AudienceAdmin, "cle.non_reconnue": AudienceAdmin, "scripts.isolement_reseau": AudienceAdmin} {
		if d, ok := Definir(ty); !ok || d.Audience != a || !d.ParDefaut || d.Obligatoire {
			t.Errorf("%s : %+v", ty, d)
		}
	}
	// Milestone 6, decision 8.
	for ty, defaut := range map[Type]bool{"operation.terminee": true, "operation.echec": true, "equipement.non_revenu": true} {
		if d, ok := Definir(ty); !ok || d.Audience != AudienceSite || d.ParDefaut != defaut || d.Obligatoire {
			t.Errorf("%s : %+v", ty, d)
		}
	}
}

// TestAbonnementEquipementNouveauAbsent (0.7 redesign): without an
// inventory, equipement.nouveau is no longer offered for subscription;
// the constant stays (value stored in old subscriptions and webhooks).
func TestAbonnementEquipementNouveauAbsent(t *testing.T) {
	if _, ok := Definir(EquipementNouveau); ok {
		t.Fatal("equipement.nouveau encore au catalogue")
	}
	if EquipementNouveau != "equipement.nouveau" {
		t.Fatalf("constante %q", EquipementNouveau)
	}
	if _, ok := Definir(EquipementNonRevenu); !ok {
		t.Fatal("equipement.non_revenu retiré du catalogue")
	}
}

func TestBusNil(t *testing.T) {
	var b *Bus
	b.Publier(Evenement{Type: BoitierEnLigne})
	b.Abonner(func(Evenement) {})
	if b.Pertes() != 0 {
		t.Fatal("pertes sur un bus nil")
	}
}

// TestEvenementsInternes: utilisateur.cle_retiree travels on the bus but
// stays outside the notifications catalog; utilisateur.droits, also read
// by internal/acces, is notified to the admins, checked by default.
func TestEvenementsInternes(t *testing.T) {
	if UtilisateurDroits != "utilisateur.droits" || UtilisateurCleRetiree != "utilisateur.cle_retiree" {
		t.Fatal("noms des événements internes")
	}
	if _, ok := Definir(UtilisateurCleRetiree); ok {
		t.Errorf("%s au catalogue", UtilisateurCleRetiree)
	}
	if d, ok := Definir(UtilisateurDroits); !ok || d.Audience != AudienceAdmin || !d.ParDefaut || d.Obligatoire {
		t.Errorf("%s : %+v", UtilisateurDroits, d)
	}
}

// TestAccesJamaisPerdus: the events that take an access away
// (internal/acces), and compte.securite, reach a subscriber whose queue is full, in addition to
// what it already holds; only the others are lost.
func TestAccesJamaisPerdus(t *testing.T) {
	b := NouveauBus()
	bloque := make(chan struct{})
	var mu sync.Mutex
	recus := map[Type]int{}
	b.Abonner(func(e Evenement) {
		<-bloque
		mu.Lock()
		recus[e.Type]++
		mu.Unlock()
	})
	for range 2 * tailleFile {
		b.Publier(Evenement{Type: BoitierEnLigne})
	}
	perdus := b.Pertes()
	garantis := []Type{UtilisateurDroits, UtilisateurDesactive, UtilisateurCleRetiree, BoitierDeplace, CompteSecurite}
	for _, ty := range garantis {
		b.Publier(Evenement{Type: ty})
	}
	if b.Pertes() != perdus {
		t.Fatalf("pertes %d après les événements d'accès, %d avant", b.Pertes(), perdus)
	}
	close(bloque)
	limite := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := 0
		for _, ty := range garantis {
			n += recus[ty]
		}
		mu.Unlock()
		if n == len(garantis) {
			return
		}
		if time.Now().After(limite) {
			t.Fatalf("%d événements d'accès reçus sur %d", n, len(garantis))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPertesJournalisees: while events have been lost, a periodic log
// line says how many.
func TestPertesJournalisees(t *testing.T) {
	b := NouveauBus()
	var lignes []string
	var mu sync.Mutex
	ecrire := func(format string, v ...any) {
		mu.Lock()
		lignes = append(lignes, fmt.Sprintf(format, v...))
		mu.Unlock()
	}
	ctx, arreter := context.WithCancel(context.Background())
	defer arreter()
	b.surveiller(ctx, 5*time.Millisecond, ecrire)
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	if len(lignes) != 0 {
		t.Fatalf("lignes sans perte : %v", lignes)
	}
	mu.Unlock()
	b.pertes.Add(3)
	limite := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		ok := len(lignes) > 0 && strings.Contains(lignes[0], "3")
		mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(limite) {
			t.Fatal("pertes non journalisées")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
