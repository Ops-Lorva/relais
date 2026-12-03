package agent

import (
	"errors"
	"io"
)

// Salle partage la console d'un port entre le hub et la page web locale :
// un seul détenteur du clavier à la fois. Tâche 9.
type Salle struct {
	port        string
	ouvrir      func() (io.ReadWriteCloser, error)
	enregistrer bool
}

// NouvelleSalle rend la salle du port ; ouvrir ouvre la ligne série ;
// enregistrer garde les sessions locales en asciicast v2 (sessions/).
func NouvelleSalle(port string, ouvrir func() (io.ReadWriteCloser, error), enregistrer bool) *Salle {
	return &Salle{port: port, ouvrir: ouvrir, enregistrer: enregistrer}
}

// Place est la présence d'une personne dans une salle : un terminal qui
// satisfait local.Terminal.
type Place struct{}

func (p *Place) Read(b []byte) (int, error)    { return 0, errors.ErrUnsupported }
func (p *Place) Write(b []byte) (int, error)   { return 0, errors.ErrUnsupported }
func (p *Place) Close() error                  { return nil }
func (p *Place) Taille(cols, lignes int) error { return errors.ErrUnsupported }
func (p *Place) PrendreLaMain() error          { return errors.ErrUnsupported }
func (p *Place) RendreLaMain() error           { return errors.ErrUnsupported }
func (p *Place) Clavier() bool                 { return false }
func (p *Place) Break() error                  { return errors.ErrUnsupported }

// ConsoleLocale fait entrer un technicien du boîtier dans la salle du port,
// pour la page web locale.
func (f *Fournisseur) ConsoleLocale(port string, utilisateurID int64, identifiant string, cols, lignes int) (*Place, error) {
	return nil, errors.ErrUnsupported
}
