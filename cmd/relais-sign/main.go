// Commande relais-sign : signature hors ligne des scripts et des paquets
// de l'agent, sans hub ni agent (binaire autonome de la Release, Linux,
// macOS et Windows).
//
//	relais-sign keygen --out cle.relais
//	relais-sign sign --key cle.relais --charge <fichier ou ->
//	relais-sign verify (--pub <clé publique> | --key cle.relais) --charge <fichier ou -> --sig <signature>
//	relais-sign charge script <zip> <slug> <version>
//	relais-sign charge agent <deb> <version> <arch>
//	relais-sign version
//
// La phrase de passe se lit sur le terminal, sans écho, jamais sur
// l'entrée standard ni dans l'environnement. Seules les charges du
// contrat (relais-script-v1, relais-agent-v1, relais-cle-v1) se signent.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Ops-Lorva/relais/internal/signature"
)

// Version est posée par -ldflags à la construction.
var Version = "dev"

// formatFichier marque un fichier de clé de relais-sign.
const formatFichier = "relais-sign-v1"

// tailleMaxCharge borne une charge lue (une charge du contrat tient en
// quelques centaines d'octets).
const tailleMaxCharge = 64 << 10

// terminal relie la commande au monde : entrée standard (charge « - »),
// sortie (résultat seul, pour les tubes), messages (invites, rappels) et
// saisie de la phrase de passe sans écho.
type terminal struct {
	entree           io.Reader
	sortie, messages io.Writer
	phrase           func(invite string) ([]byte, error)
}

// fichierCle est le contenu de cle.relais : la clé privée n'y est que
// chiffrée (signature.Chiffrer).
type fichierCle struct {
	Format   string `json:"format"`
	ID       string `json:"id"`
	Publique string `json:"publique"`
	Kdf      string `json:"kdf"`
	Privee   []byte `json:"privee"`
}

func main() {
	t := terminal{entree: os.Stdin, sortie: os.Stdout, messages: os.Stderr, phrase: phraseTerminal}
	if err := lancer(os.Args[1:], t); err != nil {
		fmt.Fprintln(os.Stderr, "relais-sign :", err)
		os.Exit(1)
	}
}

func lancer(args []string, t terminal) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "version":
		fmt.Fprintf(t.sortie, "relais-sign %s\n", Version)
		return nil
	case "keygen":
		return keygen(args[1:], t)
	case "sign":
		return signer(args[1:], t)
	case "verify":
		return verifier(args[1:], t)
	case "charge":
		return charge(args[1:], t)
	}
	return errUsage
}

var errUsage = errors.New("usage : relais-sign keygen|sign|verify|charge|version (voir docs/en/signing.md)")

func options(nom string, t terminal) *flag.FlagSet {
	fs := flag.NewFlagSet("relais-sign "+nom, flag.ContinueOnError)
	fs.SetOutput(t.messages)
	return fs
}

func keygen(args []string, t terminal) error {
	fs := options("keygen", t)
	out := fs.String("out", "", "fichier de clé à créer")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" || fs.NArg() != 0 {
		return errors.New("usage : relais-sign keygen --out cle.relais")
	}
	if _, err := os.Lstat(*out); err == nil {
		return fmt.Errorf("%s existe déjà : jamais écrasé", *out)
	}
	p1, err := t.phrase("Phrase de passe (12 caractères au moins) : ")
	if err != nil {
		return err
	}
	defer clear(p1)
	p2, err := t.phrase("Phrase de passe, encore : ")
	if err != nil {
		return err
	}
	defer clear(p2)
	if !bytes.Equal(p1, p2) {
		return errors.New("les deux phrases diffèrent")
	}
	pub, priv, err := signature.Generer()
	if err != nil {
		return err
	}
	blob, kdf, err := signature.Chiffrer(priv, string(p1))
	clear(priv)
	if err != nil {
		return err
	}
	f := fichierCle{Format: formatFichier, ID: signature.ID(pub),
		Publique: base64.StdEncoding.EncodeToString(pub), Kdf: kdf, Privee: blob}
	contenu, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	fd, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := fd.Write(append(contenu, '\n')); err != nil {
		fd.Close()
		return err
	}
	if err := fd.Close(); err != nil {
		return err
	}
	fmt.Fprintf(t.sortie, "id : %s\npublique : %s\n", f.ID, f.Publique)
	fmt.Fprintln(t.messages, "Gardez ce fichier et sa phrase de passe : sans eux, plus rien ne se signe avec cette clé.")
	return nil
}

func lireFichierCle(chemin string) (fichierCle, error) {
	var f fichierCle
	contenu, err := os.ReadFile(chemin)
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(contenu, &f); err != nil || f.Format != formatFichier {
		return f, fmt.Errorf("%s n'est pas un fichier de clé de relais-sign", chemin)
	}
	pub, err := base64.StdEncoding.DecodeString(f.Publique)
	if err != nil || len(pub) != ed25519.PublicKeySize || signature.ID(pub) != f.ID {
		return f, fmt.Errorf("%s : clé publique incohérente", chemin)
	}
	return f, nil
}

func signer(args []string, t terminal) error {
	fs := options("sign", t)
	cle := fs.String("key", "", "fichier de clé (keygen)")
	source := fs.String("charge", "", "fichier de la charge, ou - pour l'entrée standard")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *cle == "" || *source == "" || fs.NArg() != 0 {
		return errors.New("usage : relais-sign sign --key cle.relais --charge <fichier ou ->")
	}
	f, err := lireFichierCle(*cle)
	if err != nil {
		return err
	}
	c, err := lireCharge(*source, t)
	if err != nil {
		return err
	}
	fmt.Fprintf(t.messages, "Charge signée par la clé %s :\n%s", f.ID, c)
	p, err := t.phrase("Phrase de passe : ")
	if err != nil {
		return err
	}
	priv, err := signature.Dechiffrer(f.Privee, f.Kdf, string(p))
	clear(p)
	if err != nil {
		return err
	}
	defer clear(priv)
	if base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)) != f.Publique {
		return fmt.Errorf("%s : clé privée et publique ne correspondent pas", *cle)
	}
	fmt.Fprintln(t.sortie, signature.Signer(priv, c))
	return nil
}

func verifier(args []string, t terminal) error {
	fs := options("verify", t)
	pub := fs.String("pub", "", "clé publique (base64)")
	cle := fs.String("key", "", "ou fichier de clé (keygen)")
	source := fs.String("charge", "", "fichier de la charge, ou - pour l'entrée standard")
	sig := fs.String("sig", "", "signature (base64)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if (*pub == "") == (*cle == "") || *source == "" || *sig == "" || fs.NArg() != 0 {
		return errors.New("usage : relais-sign verify (--pub <clé> | --key cle.relais) --charge <fichier ou -> --sig <signature>")
	}
	if *cle != "" {
		f, err := lireFichierCle(*cle)
		if err != nil {
			return err
		}
		*pub = f.Publique
	}
	c, err := lireCharge(*source, t)
	if err != nil {
		return err
	}
	if !signature.Verifier(*pub, c, strings.TrimSpace(*sig)) {
		return errors.New("signature invalide")
	}
	brute, _ := base64.StdEncoding.DecodeString(*pub)
	fmt.Fprintf(t.sortie, "signature valide (clé %s)\n", signature.ID(brute))
	return nil
}

func charge(args []string, t terminal) error {
	if len(args) != 4 || (args[0] != "script" && args[0] != "agent") {
		return errors.New("usage : relais-sign charge script <zip> <slug> <version> | charge agent <deb> <version> <arch>")
	}
	for _, champ := range args[2:] {
		if champ == "" || strings.ContainsAny(champ, "\r\n") {
			return fmt.Errorf("champ %q invalide", champ)
		}
	}
	h, err := empreinte(args[1])
	if err != nil {
		return err
	}
	if args[0] == "script" {
		_, err = t.sortie.Write(signature.ChargeScript(args[2], args[3], h))
	} else {
		_, err = t.sortie.Write(signature.ChargeAgent(args[2], args[3], h))
	}
	return err
}

func empreinte(chemin string) ([]byte, error) {
	f, err := os.Open(chemin)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// lireCharge lit une charge et la ramène à sa forme canonique (fins de
// ligne CRLF d'un copier-coller, dernière fin de ligne absente) ; elle
// refuse tout ce qui n'est pas une charge du contrat.
func lireCharge(source string, t terminal) ([]byte, error) {
	var r io.Reader = t.entree
	if source != "-" {
		f, err := os.Open(source)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	brut, err := io.ReadAll(io.LimitReader(r, tailleMaxCharge+1))
	if err != nil {
		return nil, err
	}
	if len(brut) > tailleMaxCharge {
		return nil, errors.New("charge trop longue")
	}
	texte := strings.TrimRight(strings.ReplaceAll(string(brut), "\r\n", "\n"), "\r\n")
	lignes := strings.Split(texte, "\n")
	attendu := map[string]int{"relais-script-v1": 4, "relais-agent-v1": 4, "relais-cle-v1": 3}[lignes[0]]
	if attendu == 0 || len(lignes) != attendu {
		return nil, errors.New("ce n'est pas une charge relais-script-v1, relais-agent-v1 ni relais-cle-v1")
	}
	for _, l := range lignes[1:] {
		if l == "" || strings.ContainsRune(l, '\r') {
			return nil, errors.New("charge mal formée")
		}
	}
	if lignes[0] != "relais-cle-v1" {
		if h, err := hex.DecodeString(lignes[3]); err != nil || len(h) != sha256.Size || hex.EncodeToString(h) != lignes[3] {
			return nil, errors.New("charge mal formée : empreinte SHA-256 attendue en hexadécimal minuscule")
		}
	}
	return []byte(texte + "\n"), nil
}

// lireLigne lit une ligne octet par octet (rien de lu au-delà) et rend
// la phrase sans sa fin de ligne ; le tampon de travail est effacé.
func lireLigne(r io.Reader) ([]byte, error) {
	tampon := make([]byte, 0, 256)
	defer func() { clear(tampon[:cap(tampon)]) }()
	var b [1]byte
	for {
		n, err := r.Read(b[:])
		if n == 1 {
			if b[0] == '\n' {
				break
			}
			if len(tampon) == cap(tampon) {
				plus := make([]byte, len(tampon), 2*cap(tampon))
				copy(plus, tampon)
				clear(tampon)
				tampon = plus
			}
			tampon = append(tampon, b[0])
			continue
		}
		if err == io.EOF && len(tampon) > 0 {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	b[0] = 0
	return bytes.Clone(bytes.TrimRight(tampon, "\r")), nil
}
