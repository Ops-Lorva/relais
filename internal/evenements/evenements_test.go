package evenements

import (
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
