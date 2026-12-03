package agent

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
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
)

// ouvrirShell lance /bin/bash -l (sinon /bin/sh) dans un pseudo-terminal,
// sous le compte de l'agent, dans le dossier shell/ de l'état.
func (f *Fournisseur) ouvrirShell(o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	if f.cfg.DossierEtat == "" {
		return nil, ErrTypeNonServi
	}
	f.mu.Lock()
	if f.shells >= maxShells {
		f.mu.Unlock()
		return nil, ErrTropDeShells
	}
	f.shells++
	f.mu.Unlock()
	fs, err := lancerShell(filepath.Join(f.cfg.DossierEtat, "shell"), o.Cols, o.Lignes)
	if err != nil {
		f.libererShell()
		return nil, err
	}
	fs.liberer = f.libererShell
	return fs, nil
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
