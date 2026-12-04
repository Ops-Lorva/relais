package aide

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func nouvelleCleHote(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fauxSSH sert f en SSH sur adresse ("127.0.0.1:0" : port libre) avec
// la clé d'hôte cle ; mot de passe f.mdp ou clé cliente autorisee.
func fauxSSH(t *testing.T, adresse string, cle ssh.Signer, f *fauxEquipement, autorisee ssh.PublicKey) (string, func()) {
	t.Helper()
	conf := &ssh.ServerConfig{
		PasswordCallback: func(m ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			if m.User() == f.utilisateur && string(p) == f.mdp {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
		PublicKeyCallback: func(m ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if autorisee != nil && m.User() == f.utilisateur && string(k.Marshal()) == string(autorisee.Marshal()) {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
	}
	conf.AddHostKey(cle)
	ln, err := net.Listen("tcp", adresse)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, canaux, requetes, err := ssh.NewServerConn(c, conf)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(requetes)
				for nc := range canaux {
					if nc.ChannelType() != "session" {
						nc.Reject(ssh.UnknownChannelType, "")
						continue
					}
					ch, reqs, err := nc.Accept()
					if err != nil {
						return
					}
					go func() {
						for r := range reqs {
							r.Reply(r.Type == "pty-req" || r.Type == "shell", nil)
							if r.Type == "shell" {
								go func() {
									f.servir(ch)
									ch.Close()
								}()
							}
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().String(), func() { ln.Close() }
}

// TestSSHCleHoteChangee : clé d'hôte notée au premier contact, acceptée
// ensuite, refusée si elle change pour la même adresse.
func TestSSHCleHoteChangee(t *testing.T) {
	known := filepath.Join(t.TempDir(), "known_hosts")
	f := &fauxEquipement{utilisateur: "admin", mdp: "mdp", enable: "en"}
	id := map[string]string{"USER": "admin", "PASS": "mdp", "ENABLE": "en"}
	k1 := nouvelleCleHote(t)
	adresse, arreter := fauxSSH(t, "127.0.0.1:0", k1, f, nil)
	s, err := ouvrirSSH(adresse, id, known, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.login(id, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	s.fermer()
	b, err := os.ReadFile(known)
	if err != nil || !strings.Contains(string(b), "ssh-ed25519") {
		t.Fatalf("known_hosts : %q %v", b, err)
	}
	// Même clé : admise.
	s, err = ouvrirSSH(adresse, id, known, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s.fermer()
	arreter()

	// Autre clé à la même adresse : refusée, known_hosts inchangé.
	_, arreter = fauxSSH(t, adresse, nouvelleCleHote(t), f, nil)
	defer arreter()
	if _, err := ouvrirSSH(adresse, id, known, 5*time.Second); err == nil || !strings.Contains(err.Error(), "clé d'hôte") {
		t.Fatalf("clé changée : %v", err)
	}
	if b2, _ := os.ReadFile(known); string(b2) != string(b) {
		t.Fatalf("known_hosts modifié : %q", b2)
	}
}

// TestSSHCleCliente : authentification par la clé de l'identifiant
// (CLE_SSH, PEM OpenSSH) ; mauvais mot de passe refusé.
func TestSSHCleCliente(t *testing.T) {
	known := filepath.Join(t.TempDir(), "known_hosts")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	bloc, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	sp, _ := ssh.NewPublicKey(pub)
	f := &fauxEquipement{utilisateur: "admin", mdp: "mdp", enable: "en"}
	adresse, arreter := fauxSSH(t, "127.0.0.1:0", nouvelleCleHote(t), f, sp)
	defer arreter()
	s, err := ouvrirSSH(adresse, map[string]string{"USER": "admin", "CLE_SSH": string(pem.EncodeToMemory(bloc))}, known, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s.fermer()
	if _, err := ouvrirSSH(adresse, map[string]string{"USER": "admin", "PASS": "faux"}, known, 5*time.Second); err == nil {
		t.Fatal("mauvais mot de passe admis")
	}
}
