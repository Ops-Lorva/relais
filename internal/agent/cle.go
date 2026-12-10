package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/fido"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

var (
	// ErrCleAbsente: no security key is plugged into the box.
	ErrCleAbsente = errors.New("aucune clé de sécurité branchée")
	// ErrCleRefusee: the plugged key belongs to no technician of the box, or
	// its signature does not verify.
	ErrCleRefusee = errors.New("clé de sécurité refusée")
	// ErrCleOccupee: another request is already waiting for the key to be
	// touched.
	ErrCleOccupee = errors.New("clé de sécurité déjà sollicitée")
)

// attenteCle: time allowed to touch the key.
const attenteCle = 30 * time.Second

// Replaceable by the tests.
var (
	cheminsCles = fido.Chemins
	ouvrirCle   = fido.Ouvrir
)

// CleBranchee says whether a security key is plugged into the box.
func CleBranchee() bool { return len(cheminsCles()) > 0 }

// uneCle: only one touch request at a time.
var uneCle sync.Mutex

// EntrerParCle opens technician mode for the technician whose security
// key is plugged into the box: the key signs on touch, the signature is
// verified against the public key received from the hub. The entry, or
// the refusal of a key that belongs to nobody, goes into the event queue.
// ErrCleAbsente without a key, ErrCleRefusee for an unknown key, ctx's
// error if nobody touches it.
func EntrerParCle(ctx context.Context, dossier, origine string, maintenant time.Time) (agentproto.ModeTechnicien, error) {
	if !uneCle.TryLock() {
		return agentproto.ModeTechnicien{}, ErrCleOccupee
	}
	defer uneCle.Unlock()
	chemins := cheminsCles()
	if len(chemins) == 0 {
		return agentproto.ModeTechnicien{}, ErrCleAbsente
	}
	liste, err := lireTechniciens(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	var cles []fido.Cle
	var qui []agentproto.Technicien
	for _, t := range liste.Liste {
		for _, c := range t.Cles {
			id, err1 := base64.StdEncoding.DecodeString(c.ID)
			publique, err2 := base64.StdEncoding.DecodeString(c.Publique)
			if err1 != nil || err2 != nil || len(id) == 0 {
				continue
			}
			cles, qui = append(cles, fido.Cle{ID: id, Publique: publique}), append(qui, t)
		}
	}
	mt := agentproto.ModeTechnicien{Action: "refus", Origine: origine, Quand: maintenant.Unix(), Moyen: "cle"}
	ctx, annuler := context.WithTimeout(ctx, attenteCle)
	defer annuler()
	refus := error(ErrCleRefusee)
	if liste.RP != "" && len(cles) > 0 {
		for _, chemin := range chemins {
			a, err := ouvrirCle(chemin)
			if err != nil {
				refus = err
				continue
			}
			k, err := fido.Affirmer(ctx, a, liste.RP, cles)
			if err == nil {
				mt.Action, mt.UtilisateurID, mt.Identifiant, mt.Nom = "entree", qui[k].UtilisateurID, qui[k].Identifiant, qui[k].Nom
				break
			}
			if ctx.Err() != nil {
				return agentproto.ModeTechnicien{}, ctx.Err()
			}
			if !errors.Is(err, fido.ErrInconnue) && !errors.Is(err, fido.ErrSignature) {
				// Unreadable key (permissions, unplugged along the way): nothing to
				// report to the hub.
				refus = err
			}
		}
	}
	if mt.Action != "entree" && !errors.Is(refus, ErrCleRefusee) {
		return agentproto.ModeTechnicien{}, refus
	}
	s, err := OuvrirSpool(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	m, err := agentproto.Nouveau(agentproto.TTechnicien, mt)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	if err := s.Ajouter(m); err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	if mt.Action != "entree" {
		return agentproto.ModeTechnicien{}, ErrCleRefusee
	}
	return mt, nil
}
