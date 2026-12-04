package main

import "golang.org/x/sys/unix"

const (
	lireTermios   = unix.TCGETS
	ecrireTermios = unix.TCSETS
)
