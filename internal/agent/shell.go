package agent

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/user"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

const (
	maxShells = 3
	// graceShell laisse le temps de lire la fin de la sortie d'un shell
	// terminé dont un descendant garde le terminal ouvert.
	graceShell = time.Second
	// cheminShell : PATH du shell, celui d'un compte sans sudo.
	cheminShell = "/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin"
	// delaiSocketShell borne la connexion au socket de relais-shell.
	delaiSocketShell = 5 * time.Second
	// SocketShell est le socket de relais-shell.socket (groupe relais).
	SocketShell = "/run/relais-shell/shell.sock"
)

// ErrShellIndisponible : le service relais-shell ne répond pas.
var ErrShellIndisponible = errors.New("shell indisponible")

// ouvrirShell ouvre un shell par le socket de relais-shell.socket
// (cfg.SocketShell) : le pseudo-terminal et le shell tournent sous le
// compte relais-shell, qui ne lit pas l'état de l'agent (jeton du boîtier).
// L'agent ne lance jamais de shell lui-même.
func (f *Fournisseur) ouvrirShell(o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	if f.cfg.SocketShell == "" {
		return nil, ErrTypeNonServi
	}
	f.mu.Lock()
	if f.shells >= maxShells {
		f.mu.Unlock()
		return nil, ErrTropDeShells
	}
	f.shells++
	f.mu.Unlock()
	conn, err := net.DialTimeout("unix", f.cfg.SocketShell, delaiSocketShell)
	if err == nil {
		conn.SetWriteDeadline(time.Now().Add(delaiSocketShell))
		err = ecrireTailleShell(conn, o.Cols, o.Lignes)
		conn.SetWriteDeadline(time.Time{})
		if err != nil {
			conn.Close()
		}
	}
	if err != nil {
		f.libererShell()
		log.Printf("shell : %s : %v", f.cfg.SocketShell, err)
		return nil, ErrShellIndisponible
	}
	return &fluxShellDistant{conn: conn, liberer: f.libererShell}, nil
}

func (f *Fournisseur) libererShell() {
	f.mu.Lock()
	f.shells--
	f.mu.Unlock()
}

// environnementShell reconstruit l'environnement du shell : rien du service
// (jetons, RELAIS_*, variables systemd) n'y passe.
func environnementShell(dossier string) []string {
	nom := "relais"
	if u, err := user.Current(); err == nil {
		nom = u.Username
	}
	langue := os.Getenv("LANG")
	if langue == "" {
		langue = "C.UTF-8"
	}
	return []string{"HOME=" + dossier, "USER=" + nom, "PATH=" + cheminShell, "TERM=xterm-256color", "LANG=" + langue}
}

// lancerShell lance /bin/bash -l (sinon /bin/sh) dans un pseudo-terminal,
// dans dossier, sous le compte courant (relais-shell).
func lancerShell(dossier string, cols, lignes int) (*fluxShell, error) {
	if err := os.MkdirAll(dossier, 0o700); err != nil {
		return nil, err
	}
	maitre, esclave, err := ouvrirTerminal()
	if err != nil {
		return nil, err
	}
	fs := &fluxShell{maitre: maitre, fini: make(chan struct{})}
	if err := fs.Taille(cols, lignes); err != nil {
		maitre.Close()
		esclave.Close()
		return nil, err
	}
	args := []string{"/bin/bash", "-l"}
	if _, err := os.Stat(args[0]); err != nil {
		args = []string{"/bin/sh", "-l"}
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dossier
	cmd.Env = environnementShell(dossier)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = esclave, esclave, esclave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	err = cmd.Start()
	esclave.Close()
	if err != nil {
		maitre.Close()
		return nil, err
	}
	fs.cmd = cmd
	go func() {
		cmd.Wait()
		close(fs.fini)
		// Un descendant peut garder le terminal : la lecture finit au plus
		// tard graceShell après le shell.
		maitre.SetReadDeadline(time.Now().Add(graceShell))
	}()
	return fs, nil
}

// ouvrirTerminal ouvre un pseudo-terminal : maître non bloquant (sa
// fermeture débloque une lecture en cours) et esclave.
func ouvrirTerminal() (maitre, esclave *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		unix.Close(fd)
		return nil, nil, err
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		unix.Close(fd)
		return nil, nil, err
	}
	maitre = os.NewFile(uintptr(fd), "/dev/ptmx")
	esclave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		maitre.Close()
		return nil, nil, err
	}
	return maitre, esclave, nil
}

// fluxShell est un shell dans un pseudo-terminal ; sa fermeture tue le
// groupe de processus du shell.
type fluxShell struct {
	maitre  *os.File
	cmd     *exec.Cmd
	fini    chan struct{} // fermé à la fin du shell
	liberer func()

	une sync.Once
}

// Read rend io.EOF à la fin du shell (« fin du flux »).
func (fs *fluxShell) Read(b []byte) (int, error) {
	n, err := fs.maitre.Read(b)
	if err != nil && (errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrDeadlineExceeded)) {
		err = io.EOF
	}
	return n, err
}

func (fs *fluxShell) Write(b []byte) (int, error) { return fs.maitre.Write(b) }

func (fs *fluxShell) Taille(cols, lignes int) error {
	if cols <= 0 || lignes <= 0 {
		return nil
	}
	rc, err := fs.maitre.SyscallConn()
	if err != nil {
		return err
	}
	var ierr error
	if err := rc.Control(func(fd uintptr) {
		ierr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: uint16(lignes), Col: uint16(cols)})
	}); err != nil {
		return err
	}
	return ierr
}

// Break est sans effet sur un shell.
func (fs *fluxShell) Break() error { return nil }

func (fs *fluxShell) Close() error {
	fs.une.Do(func() {
		pid := fs.cmd.Process.Pid
		syscall.Kill(-pid, syscall.SIGHUP)
		fs.maitre.Close()
		select {
		case <-fs.fini:
		case <-time.After(graceShell):
			syscall.Kill(-pid, syscall.SIGKILL)
			<-fs.fini
		}
		fs.liberer()
	})
	return nil
}

// Tramage du socket de relais-shell, de l'agent vers le service : un
// octet de type, la longueur sur deux octets (gros-boutiste), la charge.
// La première trame est la taille initiale ; dans l'autre sens, la sortie
// du terminal passe telle quelle, et la fermeture du socket dit la fin du
// shell.
const (
	trameDonnees  = 'd' // octets tapés
	trameTaille   = 't' // colonnes puis lignes, deux octets chacune
	maxTrameShell = 1<<16 - 1
)

func ecrireTrameShell(w io.Writer, typ byte, p []byte) error {
	b := make([]byte, 3+len(p))
	b[0] = typ
	binary.BigEndian.PutUint16(b[1:3], uint16(len(p)))
	copy(b[3:], p)
	_, err := w.Write(b)
	return err
}

func lireTrameShell(r io.Reader) (byte, []byte, error) {
	var t [3]byte
	if _, err := io.ReadFull(r, t[:]); err != nil {
		return 0, nil, err
	}
	p := make([]byte, binary.BigEndian.Uint16(t[1:3]))
	if _, err := io.ReadFull(r, p); err != nil {
		return 0, nil, err
	}
	return t[0], p, nil
}

// ecrireTailleShell envoie une trame de taille ; 0 laisse la taille par
// défaut du terminal.
func ecrireTailleShell(w io.Writer, cols, lignes int) error {
	var p [4]byte
	binary.BigEndian.PutUint16(p[0:2], uint16(min(max(cols, 0), 0xffff)))
	binary.BigEndian.PutUint16(p[2:4], uint16(min(max(lignes, 0), 0xffff)))
	return ecrireTrameShell(w, trameTaille, p[:])
}

func tailleShell(p []byte) (cols, lignes int) {
	if len(p) != 4 {
		return 0, 0
	}
	return int(binary.BigEndian.Uint16(p[0:2])), int(binary.BigEndian.Uint16(p[2:4]))
}

// fluxShellDistant est un shell servi par relais-shell : sa fermeture
// ferme le socket, et le service tue alors le shell.
type fluxShellDistant struct {
	conn    net.Conn
	liberer func()

	mu  sync.Mutex // une trame à la fois
	une sync.Once
}

// Read rend io.EOF à la fin du shell (« fin du flux »).
func (fs *fluxShellDistant) Read(b []byte) (int, error) {
	n, err := fs.conn.Read(b)
	if err != nil && errors.Is(err, net.ErrClosed) {
		err = io.EOF
	}
	return n, err
}

func (fs *fluxShellDistant) Write(b []byte) (int, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	n := 0
	for n < len(b) {
		m := min(len(b)-n, maxTrameShell)
		if err := ecrireTrameShell(fs.conn, trameDonnees, b[n:n+m]); err != nil {
			return n, err
		}
		n += m
	}
	return n, nil
}

func (fs *fluxShellDistant) Taille(cols, lignes int) error {
	if cols <= 0 || lignes <= 0 {
		return nil
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return ecrireTailleShell(fs.conn, cols, lignes)
}

// Break est sans effet sur un shell.
func (fs *fluxShellDistant) Break() error { return nil }

func (fs *fluxShellDistant) Close() error {
	fs.une.Do(func() {
		fs.conn.Close()
		fs.liberer()
	})
	return nil
}

// ServirShell sert une connexion au socket de relais-shell (relais-agent
// shell-pty) : lit la taille initiale, lance le shell dans un
// pseudo-terminal, dans dossier, puis relaie jusqu'à la fin du shell ou
// la fermeture du socket, qui tue le shell.
func ServirShell(conn net.Conn, dossier string) error {
	defer conn.Close()
	typ, p, err := lireTrameShell(conn)
	if err != nil {
		return err
	}
	if typ != trameTaille {
		return errors.New("shell : la connexion ne commence pas par la taille")
	}
	cols, lignes := tailleShell(p)
	fs, err := lancerShell(dossier, cols, lignes)
	if err != nil {
		return err
	}
	fs.liberer = func() {}
	sortie := make(chan struct{})
	go func() {
		defer close(sortie)
		io.Copy(conn, fs)
		// Fin du shell : la lecture des trames s'arrête aussi.
		conn.Close()
	}()
	for {
		typ, p, err := lireTrameShell(conn)
		if err != nil {
			break
		}
		switch typ {
		case trameDonnees:
			if _, err := fs.Write(p); err != nil {
				log.Printf("shell : écriture : %v", err)
			}
		case trameTaille:
			fs.Taille(tailleShell(p))
		}
	}
	fs.Close()
	<-sortie
	return nil
}
