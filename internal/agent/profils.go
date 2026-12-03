package agent

import (
	"context"
	"errors"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Profils tient les profils réseau du boîtier (profils.json), le profil
// actif et l'essai en cours (profil_essai.json). Tâche 4.
type Profils struct {
	dossier string
	nm      nm.NM
	envoyer func(agentproto.Message) error
}

// NouveauxProfils rend les profils enregistrés sous dossier. envoyer
// remonte profils.ok, profil.etat et profil.local au hub, ou les garde en
// file hors ligne.
func NouveauxProfils(dossier string, n nm.NM, envoyer func(agentproto.Message) error) *Profils {
	return &Profils{dossier: dossier, nm: n, envoyer: envoyer}
}

// Demarrer reprend un essai interrompu (compté comme un échec), active le
// profil prévu s'il le faut et tient le retour automatique, jusqu'à la fin
// de ctx.
func (p *Profils) Demarrer(ctx context.Context) {}

// Gerer traite profils, profil.activer et profil.confirmer.
func (p *Profils) Gerer(m agentproto.Message) error { return errors.ErrUnsupported }

// SurConnecte signale le retour du lien au hub : un profil activé depuis
// le hub avant cette connexion est confirmé.
func (p *Profils) SurConnecte() {}

// Liste rend les profils connus et l'état du profil courant.
func (p *Profils) Liste() (agentproto.Profils, agentproto.ProfilEtat) {
	return agentproto.Profils{}, agentproto.ProfilEtat{}
}

// Enregistrer crée ou remplace un profil sur le boîtier et le remonte
// (profil.local).
func (p *Profils) Enregistrer(pr agentproto.Profil) error { return errors.ErrUnsupported }

// Activer active le profil nom avec retour à 90 s ; confirmation vaut
// "locale" ou "hub".
func (p *Profils) Activer(nom, confirmation string) error { return errors.ErrUnsupported }

// Confirmer confirme le profil en essai.
func (p *Profils) Confirmer() error { return errors.ErrUnsupported }

// Etat rend l'état du profil pour etat.profil ; nil si aucun.
func (p *Profils) Etat() *agentproto.ProfilEtat { return nil }

// Interfaces rend les interfaces physiques du boîtier, VLANs les VLAN des
// profils connus : listes pour choisir plutôt qu'écrire.
func (p *Profils) Interfaces() []string { return nil }
func (p *Profils) VLANs() []int         { return nil }
