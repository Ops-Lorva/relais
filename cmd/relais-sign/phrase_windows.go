package main

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// phraseTerminal lit une phrase de passe sur la console (CONIN$), écho
// coupé : ni l'entrée standard (qui peut porter la charge) ni
// l'environnement.
func phraseTerminal(invite string) ([]byte, error) {
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil, errors.New("aucune console pour la phrase de passe")
	}
	defer in.Close()
	h := windows.Handle(in.Fd())
	var avant uint32
	if err := windows.GetConsoleMode(h, &avant); err != nil {
		return nil, errors.New("aucune console pour la phrase de passe")
	}
	sans := avant&^windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT
	if err := windows.SetConsoleMode(h, sans); err != nil {
		return nil, err
	}
	defer windows.SetConsoleMode(h, avant)
	if out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		out.WriteString(invite)
		defer func() { out.WriteString("\r\n"); out.Close() }()
	}
	return lireLigne(in)
}
