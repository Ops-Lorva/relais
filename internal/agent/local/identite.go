package local

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/user"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// CompteTech est le compte de connexion SSH des techniciens.
const CompteTech = "tech"

// uidsAdmis rend les uid servis sur la socket : root et tech. Remplacé en
// test.
var uidsAdmis = func() []uint32 {
	l := []uint32{0}
	if u, err := user.Lookup(CompteTech); err == nil {
		if n, err := strconv.ParseUint(u.Uid, 10, 32); err == nil {
			l = append(l, uint32(n))
		}
	}
	return l
}

// errCleMalformee : la ligne n'est pas « type base64 [commentaire] » avec
// un blob du même type.
var errCleMalformee = errors.New("clé SSH mal formée")

// EmpreinteCle rend l'empreinte « SHA256:… » (format d'OpenSSH) d'une
// ligne de clé publique « type base64 [commentaire] ». Le type annoncé
// doit être celui du blob : une ligne avec options est refusée.
func EmpreinteCle(ligne string) (string, error) {
	champs := strings.Fields(ligne)
	if len(champs) < 2 {
		return "", errCleMalformee
	}
	blob, err := base64.StdEncoding.DecodeString(champs[1])
	if err != nil || len(blob) < 4 {
		return "", errCleMalformee
	}
	n := binary.BigEndian.Uint32(blob)
	if uint64(n) > uint64(len(blob)-4) || string(blob[4:4+n]) != champs[0] {
		return "", errCleMalformee
	}
	s := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(s[:]), nil
}

// LireCleUserAuth rend la clé publique (« type base64 ») de la dernière
// méthode publickey du fichier SSH_USER_AUTH de sshd (ExposeAuthInfo) ;
// vide pour un mot de passe ou sans fichier.
func LireCleUserAuth(chemin string) string {
	if chemin == "" {
		return ""
	}
	b, err := os.ReadFile(chemin)
	if err != nil {
		return ""
	}
	var cle string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if reste, ok := strings.CutPrefix(sc.Text(), "publickey "); ok {
			if c := strings.Fields(reste); len(c) >= 2 {
				cle = c[0] + " " + c[1]
			}
		}
	}
	return cle
}

// proprietaires sait à qui est une clé : le service réel (cles_ssh.json)
// et le Faux.
type proprietaires interface {
	proprietaireCle(empreinte string) (agentproto.CleSSH, bool)
}

func (s *service) proprietaireCle(empreinte string) (agentproto.CleSSH, bool) {
	c, err := agent.ChargerCles(s.c.Dossier)
	if err != nil {
		return agentproto.CleSSH{}, false
	}
	return c.Proprietaire(empreinte)
}

// identiteSSH rend l'identité d'un appelant de la socket d'après la clé
// qu'il a présentée à sshd, et l'empreinte de cette clé. Sans clé
// reconnue (mot de passe, clé inconnue du hub) : « tech (mot de passe) ».
func identiteSSH(s Service, cle string) (Identite, string) {
	id := Identite{Identifiant: CompteTech, Nom: CompteTech + " (mot de passe)", Origine: "ssh"}
	empreinte, err := EmpreinteCle(cle)
	if err != nil {
		return id, ""
	}
	if p, ok := s.(proprietaires); ok {
		if c, ok := p.proprietaireCle(empreinte); ok && c.UtilisateurID != 0 {
			id.UtilisateurID, id.Identifiant, id.Nom = c.UtilisateurID, c.Identifiant, c.Nom
		}
	}
	return id, empreinte
}
