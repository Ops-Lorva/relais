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

	"github.com/Ops-Lorva/relais/internal/agent/ecran"
)

// ecranWeb serves a browser screen (relais-web@.service, started by
// relais-web.socket with Accept=yes): the agent's connection arrives on
// descriptor 3. Refuses to run under an account that can read the agent's
// state: a page would find the box token there. The working folder,
// created here, must be fresh: nothing from a previous session.
func ecranWeb(args []string, sortie io.Writer, dossier string) error {
	fs := flag.NewFlagSet("ecran-web", flag.ContinueOnError)
	fs.SetOutput(sortie)
	travail := fs.String("dossier", "/tmp/relais-web", "dossier de travail, créé vide et jeté à la fin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if unix.Access(dossier, unix.R_OK) == nil || unix.Access(dossier, unix.X_OK) == nil {
		return fmt.Errorf("ce compte peut lire l'état de l'agent (%s) : écran refusé", dossier)
	}
	if os.Getenv("LISTEN_FDS") != "1" || os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) {
		return errors.New("pas de socket reçu de systemd (relais-web.socket)")
	}
	f := os.NewFile(3, "relais-web")
	conn, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return err
	}
	if err := os.Mkdir(*travail, 0o700); err != nil {
		conn.Close()
		return err
	}
	defer os.RemoveAll(*travail)
	return ecran.Servir(conn, *travail)
}
