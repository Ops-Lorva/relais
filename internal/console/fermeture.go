package console

import (
	"encoding/json"

	"github.com/Ops-Lorva/relais/internal/acces"
)

var _ acces.Fermeur = (*Salles)(nil)

// FermerUtilisateur makes the user leave the consoles and shells of the
// boxes that garder refuses (acces.Fermeur): each of their browsers
// receives {"t":"fin"} with the translated reason. A shared console goes
// on for the others; an emptied room ends. Returns the number of
// terminals closed.
func (s *Salles) FermerUtilisateur(utilisateurID int64, garder func(boitierID int64) bool) int {
	s.mu.Lock()
	toutes := make([]*salle, 0, len(s.salles))
	for _, sl := range s.salles {
		toutes = append(toutes, sl)
	}
	s.mu.Unlock()
	n := 0
	for _, sl := range toutes {
		if !garder(sl.cible.BoitierID) {
			n += sl.exclure(utilisateurID, motif{cle: "console.end.access"})
		}
	}
	return n
}

// exclure makes the user's clients leave, notified with raison, and ends
// the room if it empties. Returns the number of clients that left.
func (sl *salle) exclure(utilisateurID int64, raison motif) int {
	sl.mu.Lock()
	if sl.finie {
		sl.mu.Unlock()
		return 0
	}
	n := 0
	for c := range sl.clients {
		if c.u.ID != utilisateurID {
			continue
		}
		fin, _ := json.Marshal(map[string]string{"t": "fin", "raison": raison.texte(c.langue)})
		c.envoyer(Envoi{Donnees: fin})
		c.fermer()
		delete(sl.clients, c)
		if sl.clavier == c {
			sl.clavier = nil
		}
		n++
	}
	vide := false
	if n > 0 {
		if len(sl.clients) == 0 {
			vide = sl.finir(motif{})
		} else {
			sl.diffuserEtat()
		}
	}
	sl.mu.Unlock()
	if vide {
		sl.fermerFlux()
	}
	return n
}
