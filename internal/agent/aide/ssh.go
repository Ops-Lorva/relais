package aide

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// verrouKnown: one write of known_hosts at a time.
var verrouKnown sync.Mutex

// errCleHote: the host key presented is not the one recorded.
var errCleHote = errors.New("clé d'hôte changée")

// algorithmes: network devices often speak old algorithms
// (diffie-hellman-group14-sha1, aes-cbc); everything x/crypto/ssh can do
// is offered, the safest first.
func algorithmes() ssh.Config {
	sur, vieux := ssh.SupportedAlgorithms(), ssh.InsecureAlgorithms()
	return ssh.Config{
		KeyExchanges: append(sur.KeyExchanges, vieux.KeyExchanges...),
		Ciphers:      append(sur.Ciphers, vieux.Ciphers...),
		MACs:         append(sur.MACs, vieux.MACs...),
	}
}

// clesNotees returns the keys recorded for hote in known.
func clesNotees(known, hote string) ([]ssh.PublicKey, error) {
	b, err := os.ReadFile(known)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cles []ssh.PublicKey
	for len(b) > 0 {
		_, hotes, cle, _, reste, err := ssh.ParseKnownHosts(b)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s : %w", known, err)
		}
		if slices.Contains(hotes, hote) {
			cles = append(cles, cle)
		}
		b = reste
	}
	return cles, nil
}

// algorithmesHote: signature algorithms of the recorded keys, so that the
// device presents a key we know how to compare.
func algorithmesHote(cles []ssh.PublicKey) []string {
	var l []string
	for _, k := range cles {
		if k.Type() == ssh.KeyAlgoRSA {
			l = append(l, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA)
		} else {
			l = append(l, k.Type())
		}
	}
	return l
}

// verifierCleHote: key recorded at first contact (the box's
// known_hosts), then compared; a changed key is refused
// (docs/en/scripts.md).
func verifierCleHote(known, hote string) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, cle ssh.PublicKey) error {
		verrouKnown.Lock()
		defer verrouKnown.Unlock()
		cles, err := clesNotees(known, hote)
		if err != nil {
			return err
		}
		if len(cles) == 0 {
			f, err := os.OpenFile(known, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(f, knownhosts.Line([]string{hote}, cle))
			if errF := f.Close(); err == nil {
				err = errF
			}
			return err
		}
		for _, k := range cles {
			if bytes.Equal(k.Marshal(), cle.Marshal()) {
				return nil
			}
		}
		return fmt.Errorf("%w pour %s (%s), refusée : known_hosts du boîtier à corriger si le changement est voulu", errCleHote, hote, ssh.FingerprintSHA256(cle))
	}
}

// transportSSH is the shell of an SSH session.
type transportSSH struct {
	c      *ssh.Client
	s      *ssh.Session
	entree io.WriteCloser
	sortie io.Reader
}

func (t *transportSSH) Read(b []byte) (int, error)  { return t.sortie.Read(b) }
func (t *transportSSH) Write(b []byte) (int, error) { return t.entree.Write(b) }
func (t *transportSSH) Close() error {
	t.s.Close()
	return t.c.Close()
}

// ouvrirSSH opens an SSH shell to adresse (port 22 by default) with the
// credential (USER, PASS or CLE_SSH); known is the box's known_hosts.
func ouvrirSSH(adresse string, ident map[string]string, known string, delai time.Duration) (*session, error) {
	hp := avecPort(adresse, "22")
	if ident["USER"] == "" {
		return nil, ErrIdentifiantRefuse
	}
	var auth []ssh.AuthMethod
	if k := ident["CLE_SSH"]; k != "" {
		signataire, err := ssh.ParsePrivateKey([]byte(k))
		if err != nil {
			return nil, errors.New("SSH : clé de l'identifiant illisible")
		}
		auth = append(auth, ssh.PublicKeys(signataire))
	}
	if p := ident["PASS"]; p != "" {
		auth = append(auth, ssh.Password(p), ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			r := make([]string, len(questions))
			for i := range r {
				r[i] = p
			}
			return r, nil
		}))
	}
	hote := knownhosts.Normalize(hp)
	cles, err := clesNotees(known, hote)
	if err != nil {
		return nil, err
	}
	conf := &ssh.ClientConfig{
		Config: algorithmes(), User: ident["USER"], Auth: auth, Timeout: delai,
		HostKeyCallback: verifierCleHote(known, hote), HostKeyAlgorithms: algorithmesHote(cles),
	}
	c, err := ssh.Dial("tcp", hp, conf)
	switch {
	case errors.Is(err, errCleHote):
		return nil, fmt.Errorf("SSH %s : %w", adresse, err)
	case err != nil && strings.Contains(err.Error(), "unable to authenticate"):
		return nil, ErrIdentifiantRefuse
	case err != nil:
		return nil, fmt.Errorf("SSH %s : %w", adresse, err)
	}
	s, err := c.NewSession()
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("SSH %s : %w", adresse, err)
	}
	t := &transportSSH{c: c, s: s}
	if t.entree, err = s.StdinPipe(); err == nil {
		t.sortie, err = s.StdoutPipe()
	}
	if err == nil {
		err = s.RequestPty("vt100", 24, 200, ssh.TerminalModes{ssh.ECHO: 1})
	}
	if err == nil {
		err = s.Shell()
	}
	if err != nil {
		t.Close()
		return nil, fmt.Errorf("SSH %s : shell : %w", adresse, err)
	}
	return nouvelleSession("ssh", t), nil
}
