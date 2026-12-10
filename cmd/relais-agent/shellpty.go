package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent"
)

// shellPTY serves a browser shell (relais-shell@.service, started by
// relais-shell.socket with Accept=yes): the agent's connection arrives on
// descriptor 3. Refuses to run under an account that can read the agent's
// state: the shell would find the box token there.
func shellPTY(args []string, sortie io.Writer, dossier string) error {
	fs := flag.NewFlagSet("shell-pty", flag.ContinueOnError)
	fs.SetOutput(sortie)
	depart := fs.String("dossier", "/var/lib/relais-shell", "dossier de départ du shell (HOME)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if unix.Access(dossier, unix.R_OK) == nil || unix.Access(dossier, unix.X_OK) == nil {
		return fmt.Errorf("ce compte peut lire l'état de l'agent (%s) : shell refusé", dossier)
	}
	if os.Getenv("LISTEN_FDS") != "1" || os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) {
		return errors.New("pas de socket reçu de systemd (relais-shell.socket)")
	}
	f := os.NewFile(3, "relais-shell")
	conn, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return err
	}
	return agent.ServirShell(conn, *depart)
}
