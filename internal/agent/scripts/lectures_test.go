package scripts

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestHorsLigneDerniereLecture: the last execution of an inventory script
// keeps, per connection, the interfaces and VLANs read; the box finds
// them again after a restart, without the hub. A script without the
// inventory role does not touch the read.
func TestHorsLigneDerniereLecture(t *testing.T) {
	b := nouveauBanc(t)
	b.publier(t, "inventaire", archive(t, map[string]string{
		"relais.yaml": "nom: Inventaire\npublic: technicien\nexecutable: run.sh\nroles: [inventaire]\nfamilles: [cisco-ios]\n",
		"run.sh": "#!/bin/sh\necho '@equipement serie=FOC1'\n" +
			"echo '@interface nom=Gi1/0/1 etat=connected mode=access vlan=30 poe=on description=\"Caméra hall\"'\n" +
			"echo '@interface nom=Gi1/0/2 etat=notconnect mode=access vlan=30 poe=off'\n" +
			"echo '@vlan id=30 nom=Caméras'\n",
	}))
	b.publier(t, "autre", archive(t, map[string]string{
		"relais.yaml": "nom: Autre\npublic: technicien\nexecutable: run.sh\n",
		"run.sh":      "#!/bin/sh\necho '@interface nom=Gi9/9/9'\n",
	}))
	var lecteur Lecteur = b.m
	if _, ok := lecteur.Lecture("console:console1"); ok {
		t.Fatal("lecture avant tout inventaire")
	}
	avant := time.Now().Add(-time.Second)
	suivre(t, b.m, lancer(t, b.m, Demande{Slug: "inventaire", Version: "1.0.0", Connexion: "console:console1", Origine: agentproto.OrigineWeb, Technicien: true}))
	suivre(t, b.m, lancer(t, b.m, Demande{Slug: "autre", Version: "1.0.0", Connexion: "console:console1", Origine: agentproto.OrigineWeb, Technicien: true}))
	l, ok := lecteur.Lecture("console:console1")
	if !ok || len(l.Interfaces) != 2 || l.Interfaces[0].Description != "Caméra hall" || len(l.VLANs) != 1 || l.VLANs[0].ID != 30 {
		t.Fatalf("lecture %+v", l)
	}
	if l.Le.Before(avant.Truncate(time.Second)) {
		t.Errorf("heure de lecture %v", l.Le)
	}
	if _, ok := lecteur.Lecture("console:console2"); ok {
		t.Error("lecture d'une autre connexion")
	}
	// Agent restart: the read is reloaded from the state.
	m, err := nouveauMoteur(context.Background(), Composants{Dossier: b.m.dossier, Executions: filepath.Join(t.TempDir(), "x"), Envoyer: b.hub.envoyer},
		&lanceurDirect{dossier: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if l2, ok := m.Lecture("console:console1"); !ok || len(l2.Interfaces) != 2 || !l2.Le.Equal(l.Le) {
		t.Fatalf("après redémarrage %+v", l2)
	}
}
