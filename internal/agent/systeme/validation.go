package systeme

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"golang.org/x/sys/unix"
)

// tailleMaxDemande : au-delà, la demande est refusée sans être lue.
const tailleMaxDemande = 64 << 10

// Fuseaux acceptés : ceux que le hub propose (reglages.Fuseaux, que l'agent
// ne peut pas importer) et ceux du menu d'install.sh.
var Fuseaux = []string{"Europe/Paris", "Europe/Brussels", "Europe/Zurich", "Europe/London",
	"Europe/Luxembourg", "America/Montreal", "America/Toronto", "America/New_York",
	"America/Chicago", "America/Los_Angeles", "UTC", "Etc/UTC"}

const (
	maxNTP           = 8
	maxReseauxPrives = 64
)

// Nom d'hôte DNS (labels de 63 caractères au plus) : rien qui puisse
// sortir de la ligne NTP= de timesyncd.
var reNomHote = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\.?$`)

// Plages jamais routées sur Internet : seules acceptées dans ReseauxPrives.
var plagesNonPubliques = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

// Réseaux privés toujours ouverts sur le réseau client : RFC 1918, RFC 4193.
var (
	privesBase4 = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16")}
	privesBase6 = []netip.Prefix{netip.MustParsePrefix("fc00::/7")}
)

// validee est une demande relue et vérifiée en entier.
type validee struct {
	Demande
	prives4, prives6 []netip.Prefix // sans recouvrement, triés
}

// ouvrirDossier ouvre dossier/systeme sans suivre de lien : tout ce qui
// suit (demande, résultat) se fait relativement à ce descripteur, que
// l'agent ne peut plus détourner.
func ouvrirDossier(dossier string) (int, error) {
	dfd, err := unix.Open(filepath.Join(dossier, filepath.Dir(FichierDemande)),
		unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("dossier de la demande : %w", err)
	}
	return dfd, nil
}

// lireDemande relit demande.json : fichier ordinaire (pas de lien), du
// même propriétaire que son dossier, modifiable par lui seul, 64 Kio au
// plus, JSON strict.
func lireDemande(dfd int) (Demande, error) {
	var d Demande
	fd, err := unix.Openat(dfd, filepath.Base(FichierDemande), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return d, fmt.Errorf("demande illisible : %w", err)
	}
	f := os.NewFile(uintptr(fd), FichierDemande)
	defer f.Close()
	var st, sd unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return d, err
	}
	if err := unix.Fstat(dfd, &sd); err != nil {
		return d, err
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return d, errors.New("demande : pas un fichier ordinaire")
	case st.Uid != sd.Uid:
		return d, errors.New("demande : propriétaire inattendu")
	case st.Mode&0o022 != 0:
		return d, errors.New("demande : modifiable par d'autres que son propriétaire")
	case st.Size > tailleMaxDemande:
		return d, errors.New("demande trop grosse")
	}
	b, err := io.ReadAll(io.LimitReader(f, tailleMaxDemande+1))
	if err != nil {
		return d, err
	}
	if len(b) > tailleMaxDemande {
		return d, errors.New("demande trop grosse")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return Demande{}, fmt.Errorf("demande illisible : %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Demande{}, errors.New("demande illisible : données après l'objet")
	}
	return d, nil
}

// valider vérifie chaque champ contre une liste fermée ou une syntaxe
// stricte ; racine sert à vérifier que le fuseau existe sur le système.
func valider(d Demande, racine string) (validee, error) {
	v := validee{Demande: d}
	if d.Version < 0 {
		return v, errors.New("version négative")
	}
	if d.WebReseauClient != "non" && d.WebReseauClient != "technicien" {
		return v, fmt.Errorf("web_reseau_client inconnu : %q", d.WebReseauClient)
	}
	if !slices.Contains(Fuseaux, d.Fuseau) {
		return v, fmt.Errorf("fuseau inconnu : %q", d.Fuseau)
	}
	if info, err := os.Stat(filepath.Join(racine, "usr/share/zoneinfo", d.Fuseau)); err != nil || !info.Mode().IsRegular() {
		return v, fmt.Errorf("fuseau %s absent du système (paquet tzdata)", d.Fuseau)
	}
	if len(d.NTP) > maxNTP {
		return v, fmt.Errorf("%d serveurs NTP, %d au plus", len(d.NTP), maxNTP)
	}
	for _, s := range d.NTP {
		if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
			continue
		}
		if len(s) > 253 || !reNomHote.MatchString(s) {
			return v, fmt.Errorf("serveur NTP invalide : %q", s)
		}
	}
	if len(d.ReseauxPrives) > maxReseauxPrives {
		return v, fmt.Errorf("%d réseaux privés, %d au plus", len(d.ReseauxPrives), maxReseauxPrives)
	}
	v.prives4 = slices.Clone(privesBase4)
	v.prives6 = slices.Clone(privesBase6)
	for _, s := range d.ReseauxPrives {
		p, err := netip.ParsePrefix(s)
		if err != nil || p.Addr().Is4In6() {
			return v, fmt.Errorf("réseau invalide : %q", s)
		}
		p = p.Masked()
		if !nonPublic(p) {
			return v, fmt.Errorf("réseau public refusé : %s", p)
		}
		if p.Addr().Is4() {
			v.prives4 = append(v.prives4, p)
		} else {
			v.prives6 = append(v.prives6, p)
		}
	}
	v.prives4 = absorber(v.prives4)
	v.prives6 = absorber(v.prives6)
	return v, nil
}

// nonPublic : p est entièrement dans une plage jamais routée sur Internet.
func nonPublic(p netip.Prefix) bool {
	for _, r := range plagesNonPubliques {
		if r.Bits() <= p.Bits() && r.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

// absorber trie les préfixes et retire ceux qu'un autre couvre déjà
// (deux préfixes sont disjoints ou l'un contient l'autre).
func absorber(pp []netip.Prefix) []netip.Prefix {
	slices.SortFunc(pp, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	var garde []netip.Prefix
	for _, p := range pp {
		if n := len(garde); n > 0 && garde[n-1].Bits() <= p.Bits() && garde[n-1].Contains(p.Addr()) {
			continue
		}
		garde = append(garde, p)
	}
	return garde
}
