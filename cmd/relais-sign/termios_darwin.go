package main

import "golang.org/x/sys/unix"

const (
	lireTermios   = unix.TIOCGETA
	ecrireTermios = unix.TIOCSETA
)
