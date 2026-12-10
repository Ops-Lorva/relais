//go:build linux || darwin

package main

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// phraseTerminal reads a passphrase from /dev/tty, echo off: neither
// standard input (which may carry the payload) nor the environment.
func phraseTerminal(invite string) ([]byte, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, errors.New("aucun terminal pour la phrase de passe")
	}
	defer tty.Close()
	fd := int(tty.Fd())
	avant, err := unix.IoctlGetTermios(fd, lireTermios)
	if err != nil {
		return nil, errors.New("aucun terminal pour la phrase de passe")
	}
	sans := *avant
	sans.Lflag &^= unix.ECHO
	sans.Lflag |= unix.ICANON | unix.ISIG
	if err := unix.IoctlSetTermios(fd, ecrireTermios, &sans); err != nil {
		return nil, err
	}
	defer unix.IoctlSetTermios(fd, ecrireTermios, avant)
	tty.WriteString(invite)
	defer tty.WriteString("\n")
	return lireLigne(tty)
}
