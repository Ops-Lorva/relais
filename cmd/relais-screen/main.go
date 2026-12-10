// Command relais-screen: the neighbour container of the hub that renders
// the web screens of devices (network_mode: none). It runs as root, to
// start each session under its own uid.
//
//	relais-screen [-workdir <dir>] [-first-uid <uid>]
//
// Environment: RELAIS_SCREEN_SOCKET, RELAIS_SCREEN_PROXY,
// RELAIS_SCREEN_MAX (see docs/web-screen-hub.md).
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/Ops-Lorva/relais/internal/screenhost"
	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// Programs looked up in the PATH, in order.
var (
	browsers = []string{"chromium", "chromium-browser"}
	xServers = []string{"Xtigervnc", "Xvnc"}
)

type setup struct {
	socket string
	cfg    screenhost.Config
}

// settings reads the environment and the flags.
func settings(getenv func(string) string, args []string) (setup, error) {
	s := setup{socket: screenproto.DefaultSocket,
		cfg: screenhost.Config{Proxy: screenproto.DefaultProxy, X11Tmp: "/tmp"}}
	if v := getenv(screenproto.EnvSocket); v != "" {
		s.socket = v
	}
	if v := getenv(screenproto.EnvProxy); v != "" {
		s.cfg.Proxy = v
	}
	max, err := screenproto.ParseMax(getenv(screenproto.EnvMax))
	if err != nil {
		return s, err
	}
	s.cfg.Max = max
	fs := flag.NewFlagSet("relais-screen", flag.ContinueOnError)
	fs.StringVar(&s.cfg.WorkDir, "workdir", "/tmp/relais-screen", "parent of the session directories")
	fs.IntVar(&s.cfg.FirstUID, "first-uid", screenhost.DefaultFirstUID, "first session uid")
	if err := fs.Parse(args); err != nil {
		return s, err
	}
	return s, nil
}

func find(names []string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

func main() {
	log.SetFlags(0)
	if err := run(); err != nil {
		log.Fatalf("relais-screen: %v", err)
	}
}

func run() error {
	s, err := settings(os.Getenv, os.Args[1:])
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("must run as root, to start each session under its own uid")
	}
	s.cfg.Browser, s.cfg.XServer = find(browsers), find(xServers)
	if s.cfg.Browser == "" || s.cfg.XServer == "" {
		log.Printf("relais-screen: browser %q, X server %q: sessions will be refused", s.cfg.Browser, s.cfg.XServer)
	}
	// The X servers of the sessions put their display sockets here; sticky,
	// so that a session cannot remove another's.
	x11 := filepath.Join(s.cfg.X11Tmp, ".X11-unix")
	if err := os.MkdirAll(x11, 0o1777); err != nil {
		return err
	}
	if err := os.Chmod(x11, os.ModeSticky|0o777); err != nil {
		return err
	}
	h, err := screenhost.New(s.cfg)
	if err != nil {
		return err
	}
	ln, err := screenhost.Listen(s.socket, screenproto.SocketGID)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		h.Close()
	}()
	log.Printf("relais-screen: %s, %d session(s), uids from %d", s.socket, s.cfg.Max, s.cfg.FirstUID)
	err = h.Serve(ln)
	h.Close()
	return err
}
