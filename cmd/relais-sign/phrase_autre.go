//go:build !linux && !darwin && !windows

package main

import "errors"

func phraseTerminal(string) ([]byte, error) {
	return nil, errors.New("saisie sans écho non prise en charge sur ce système")
}
