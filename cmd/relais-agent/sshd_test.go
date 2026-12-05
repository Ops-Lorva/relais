package main

import (
	"os"
	"strings"
	"testing"
)

// TestSSHDTechSansTransfert : le compte tech arrive dans le menu, sans
// transfert TCP, tunnel, X11, agent ni socket Unix (F2 de l'audit v1 : pas
// de SOCKS vers le réseau du client). Le rebond du hub n'en dépend pas :
// il ouvre un flux tcp de l'agent vers 127.0.0.1:22, une connexion SSH
// ordinaire pour ce sshd.
func TestSSHDTechSansTransfert(t *testing.T) {
	b, err := os.ReadFile("../../deploy/systeme/sshd-relais.conf")
	if err != nil {
		t.Fatal(err)
	}
	_, bloc, ok := strings.Cut(string(b), "\nMatch User tech\n")
	if !ok {
		t.Fatal("bloc Match User tech absent")
	}
	options := map[string]string{}
	for _, l := range strings.Split(bloc, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if strings.HasPrefix(l, "Match ") {
			break
		}
		if k, v, ok := strings.Cut(l, " "); ok {
			options[k] = strings.TrimSpace(v)
		}
	}
	for k, v := range map[string]string{
		"ForceCommand":               "/usr/bin/relais-agent menu",
		"AllowTcpForwarding":         "no",
		"PermitTunnel":               "no",
		"X11Forwarding":              "no",
		"AllowAgentForwarding":       "no",
		"AllowStreamLocalForwarding": "no",
	} {
		if options[k] != v {
			t.Errorf("Match User tech : %s = %q, %q attendu", k, options[k], v)
		}
	}
}
