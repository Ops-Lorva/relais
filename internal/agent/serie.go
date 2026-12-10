package agent

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Serie is a serial port opened raw, 8N1, without flow control. It
// implements agentproto.Flux.
type Serie struct {
	f *os.File
}

var vitesses = map[int]uint32{
	1200: unix.B1200, 2400: unix.B2400, 4800: unix.B4800, 9600: unix.B9600,
	19200: unix.B19200, 38400: unix.B38400, 57600: unix.B57600, 115200: unix.B115200,
}

// OuvrirSerie opens the port at the given speed.
func OuvrirSerie(chemin string, vitesse int) (*Serie, error) {
	b, ok := vitesses[vitesse]
	if !ok {
		return nil, fmt.Errorf("vitesse %d non prise en charge", vitesse)
	}
	// O_NONBLOCK: the file goes through Go's poller (deadlines, Close that
	// unblocks a Read in progress).
	f, err := os.OpenFile(chemin, os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	s := &Serie{f: f}
	err = s.controle(func(fd int) error {
		t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
		if err != nil {
			return err
		}
		t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF | unix.IXANY
		t.Oflag &^= unix.OPOST
		t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
		t.Cflag &^= unix.CSIZE | unix.PARENB | unix.CSTOPB | unix.CRTSCTS | unix.CBAUD
		t.Cflag |= unix.CS8 | unix.CREAD | unix.CLOCAL | b
		t.Ispeed = b
		t.Ospeed = b
		t.Cc[unix.VMIN] = 1
		t.Cc[unix.VTIME] = 0
		return unix.IoctlSetTermios(fd, unix.TCSETS, t)
	})
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%s : réglage du port : %w", chemin, err)
	}
	return s, nil
}

// controle runs fn on the descriptor without switching it back to
// blocking (which os.File.Fd would do).
func (s *Serie) controle(fn func(fd int) error) error {
	rc, err := s.f.SyscallConn()
	if err != nil {
		return err
	}
	var ferr error
	if err := rc.Control(func(fd uintptr) { ferr = fn(int(fd)) }); err != nil {
		return err
	}
	return ferr
}

// Read returns io.EOF when the adapter has disappeared.
func (s *Serie) Read(p []byte) (int, error) {
	n, err := s.f.Read(p)
	if err != nil && adaptateurParti(err) {
		err = io.EOF
	}
	return n, err
}

func (s *Serie) Write(p []byte) (int, error) {
	n, err := s.f.Write(p)
	if err != nil && adaptateurParti(err) {
		err = io.EOF
	}
	return n, err
}

func adaptateurParti(err error) bool {
	return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.ENODEV)
}

func (s *Serie) Close() error { return s.f.Close() }

// SetReadDeadline bounds the read in progress and the following ones.
func (s *Serie) SetReadDeadline(t time.Time) error { return s.f.SetReadDeadline(t) }

// Taille has no effect on a serial port.
func (s *Serie) Taille(cols, lignes int) error { return nil }

// Break sends a serial break (TCSBRK, 0: about 250 ms).
func (s *Serie) Break() error {
	return s.controle(func(fd int) error { return unix.IoctlSetInt(fd, unix.TCSBRK, 0) })
}
