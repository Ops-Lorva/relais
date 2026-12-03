package systeme

import (
	"context"
	"fmt"
	"os"
)

// fichierSSHMotDePasse est lu par sshd avant 50-relais.conf du paquet
// (PasswordAuthentication no) : la première valeur lue gagne.
const fichierSSHMotDePasse = "etc/ssh/sshd_config.d/40-relais-mot-de-passe.conf"

func contenuSSH(motDePasse bool) string {
	valeur := "no"
	if motDePasse {
		valeur = "yes"
	}
	return enTete + "PasswordAuthentication " + valeur + "\n"
}

// appliquerSSH active ou coupe le SSH par mot de passe. Si sshd -t refuse
// la configuration, l'ancien fichier est remis et ssh n'est pas rechargé.
func appliquerSSH(ctx context.Context, x Executeur, racine string, v validee) error {
	ancien, existait, err := lire(racine, fichierSSHMotDePasse)
	if err != nil {
		return err
	}
	chemin, change, err := poser(racine, fichierSSHMotDePasse, []byte(contenuSSH(v.SSHMotDePasse)), 0o644)
	if err != nil || !change {
		return err
	}
	if _, err := x.Lancer(ctx, "sshd", "-t"); err != nil {
		if existait {
			poser(racine, fichierSSHMotDePasse, ancien, 0o644)
		} else {
			os.Rename(chemin, chemin+".refuse")
		}
		return fmt.Errorf("configuration SSH refusée : %w", err)
	}
	if _, err := x.Lancer(ctx, "systemctl", "reload", "ssh"); err != nil {
		return fmt.Errorf("rechargement de ssh : %w", err)
	}
	return nil
}
