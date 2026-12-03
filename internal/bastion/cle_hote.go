package bastion

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

// cleReglage est la ligne de reglages qui garde la graine ed25519 de la
// clé d'hôte, scellée.
const cleReglage = "ssh_cle_hote"

// chargerCleHote rend la clé d'hôte du serveur, tirée au premier appel.
// Deux tirages concurrents se départagent en base : le premier écrit gagne.
func chargerCleHote(ctx context.Context, d *app.Deps) (ssh.Signer, error) {
	valeur, chiffre, err := store.LireReglage(ctx, d.DB, cleReglage)
	if err != nil {
		return nil, err
	}
	if valeur == nil {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		scelle, err := d.Cles.Sceller(priv.Seed())
		if err != nil {
			return nil, err
		}
		if _, err := d.DB.ExecContext(ctx, `INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 1) ON CONFLICT (cle) DO NOTHING`,
			cleReglage, scelle); err != nil {
			return nil, err
		}
		if valeur, chiffre, err = store.LireReglage(ctx, d.DB, cleReglage); err != nil {
			return nil, err
		}
	}
	if !chiffre {
		return nil, fmt.Errorf("bastion: %s n'est pas scellée", cleReglage)
	}
	graine, err := d.Cles.Ouvrir(valeur)
	if err != nil {
		return nil, fmt.Errorf("bastion: %s : %w", cleReglage, err)
	}
	if len(graine) != ed25519.SeedSize {
		return nil, fmt.Errorf("bastion: %s : graine de %d octets", cleReglage, len(graine))
	}
	return ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(graine))
}

// CleHote rend la clé publique d'hôte du rebond SSH, tirée au premier
// appel si le serveur n'a pas encore démarré.
func CleHote(ctx context.Context, d *app.Deps) (ssh.PublicKey, error) {
	s, err := chargerCleHote(ctx, d)
	if err != nil {
		return nil, err
	}
	return s.PublicKey(), nil
}
