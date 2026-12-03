package local

import (
	"context"
	"errors"
)

// Servir sert s sur la socket Unix chemin (JSON ligne à ligne), jusqu'à la
// fin de ctx. L'appelant est identifié par SO_PEERCRED et, pour une
// connexion SSH, par son fichier SSH_USER_AUTH. Tâche 7.
func Servir(ctx context.Context, chemin string, s Service) error {
	return errors.ErrUnsupported
}

// Client rend le service servi sur la socket chemin, pour le menu SSH.
// Tâche 7.
func Client(chemin string) (Service, error) {
	return nil, errors.ErrUnsupported
}
