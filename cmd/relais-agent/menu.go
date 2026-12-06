package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	agentmenu "github.com/Ops-Lorva/relais/internal/agent/menu"
)

// menu est le shell de connexion du compte tech (ForceCommand de sshd) :
// Console, Scripts, Fichiers, Profils, Scan, Capture, Hub, Shell, par la socket
// locale. Une commande passée à ssh (scp, sftp, rsync) est exécutée telle
// quelle, avec son code de sortie.
func menu(args []string, sortie io.Writer, dossier string) error {
	// Ctrl-C ou Ctrl-\ tapés dans le shell ou la commande ne doivent pas
	// tuer le menu. Captés plutôt qu'ignorés : les commandes lancées les
	// reçoivent normalement.
	signaux := make(chan os.Signal, 1)
	signal.Notify(signaux, syscall.SIGINT, syscall.SIGQUIT)
	defer signal.Stop(signaux)

	code, err := agentmenu.Principal(agentmenu.Environnement{
		Entree:  os.Stdin,
		Sortie:  sortie,
		Env:     os.Getenv,
		Service: func() (local.Service, error) { return local.Client(cheminSocket) },
		Lancer:  lancerSurLeTerminal,
		Dossier: dossier,
	})
	if err != nil {
		return err
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// lancerSurLeTerminal exécute une commande sur le terminal de la session
// et rend son code de sortie.
func lancerSurLeTerminal(nom string, args ...string) (int, error) {
	cmd := exec.Command(nom, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var sortie *exec.ExitError
	if errors.As(err, &sortie) {
		if c := sortie.ExitCode(); c >= 0 {
			return c, nil
		}
		return 128 + int(sortie.Sys().(syscall.WaitStatus).Signal()), nil
	}
	if err != nil {
		return 127, err
	}
	return 0, nil
}
