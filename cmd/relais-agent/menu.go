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

// menu is the login shell of the tech account (sshd's ForceCommand):
// Console, Scripts, Fichiers, Profils, Scan, Capture, Hub, Shell, through
// the local socket. A command passed to ssh (scp, sftp, rsync) is run as
// is, with its exit code.
func menu(args []string, sortie io.Writer, dossier string) error {
	// Ctrl-C or Ctrl-\ typed in the shell or the command must not kill the
	// menu. Caught rather than ignored: the commands started receive them
	// normally.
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

// lancerSurLeTerminal runs a command on the session's terminal and
// returns its exit code.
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
