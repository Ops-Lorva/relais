// Package maj updates the box's agent from the hub: download and check of
// the package (maj.agent), drop of a request that relais-maj.path has
// applied as root by "relais-agent maj appliquer" (new check with root's
// copy of the trusted keys, RacineConfiance, current package kept,
// dpkg -i, wait for /run/relais/sain, rollback to the previous version).
//
// The result of each step is written to maj/etat.json, which the agent
// rereads and sends to the hub (maj.etat) at each connection and on each
// change (docs/protocole-agent.md, § 16).
package maj

import (
	"regexp"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/depotapt"
)

// Paths (docs/protocole-agent.md, "Mise à jour").
const (
	// Dossier, in the agent's state: downloaded packages, kept packages
	// (paquets/), etat.json.
	Dossier = "maj"
	// FichierDemande, in Dossier: its change triggers relais-maj.path.
	FichierDemande = "demande"
	// RacineConfiance: root's copy of the trusted keys (0755 root, created
	// by the postinst).
	RacineConfiance = "/var/lib/relais-maj"
	// CheminSain is written by the agent (version, time) once ready.
	CheminSain = "/run/relais/sain"
)

// Files and folders of Dossier.
const (
	// fichierEtat is the last state of the update, read back by the agent.
	fichierEtat = "etat.json"
	// dossierPaquets keeps, as root, the installed packages: never emptied.
	dossierPaquets = "paquets"
)

// Settings, replaced in tests.
var (
	// cheminDpkg installs a package ("dpkg -i <paquet>"); a fake in tests.
	cheminDpkg = "dpkg"
	// cheminSain: see CheminSain.
	cheminSain = CheminSain
	// delaiSain: the new version has this delay to write cheminSain.
	delaiSain = 120 * time.Second
	// periodeSain: interval between two reads of cheminSain.
	periodeSain = time.Second
	// cacheAPT: packages downloaded by apt, where to find the current
	// package.
	cacheAPT = "/var/cache/apt/archives"
	// urlDepot, clesDepot: otherwise, the current package is taken from the
	// APT repository and authenticated by its signed index
	// (internal/depotapt); RELAIS_AGENT_APT_URL and RELAIS_AGENT_APT_KEY_FILE
	// (environment of relais-maj.service) replace them for a self-hosted
	// repository.
	urlDepot  = depotapt.URLOfficielle
	clesDepot = depotapt.CleOfficielle
	// versionCourante is the running version (and, for the root helper, that
	// of the installed package).
	versionCourante = agent.Version
	// racineConfiance: root-owned folder of the copy of the trusted keys with
	// which the root helper checks a package (scripts.SynchroniserRacine),
	// never confiance.json, which belongs to the relais account.
	racineConfiance = RacineConfiance
	// Agent readiness, for cheminSain: local socket and web page (port 80 of
	// internal/agent/web).
	cheminSocket = local.CheminSocket
	adresseWeb   = "127.0.0.1:80"
	// delaiPret bounds the wait for the socket and the web page.
	delaiPret = 2 * time.Minute
	// periodeEtat: interval between two reads of etat.json by the connected
	// agent.
	periodeEtat = 5 * time.Second
	// maintenant gives the time.
	maintenant = time.Now
)

// Bounds of a package.
const tailleMaxPaquet = 200 << 20

// motifVersion: package versions (scripts/paquet.sh).
var motifVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([~+][0-9A-Za-z.]+)?$`)

// Package architectures (scripts/paquet.sh).
var architectures = map[string]bool{"amd64": true, "arm64": true, "armhf": true}

// demande is maj/demande: the package verified by the agent, which the
// root helper checks again itself.
type demande struct {
	agentproto.MajAgent
	// Lien: the agent was connected to the hub at the drop; the new version
	// is only healthy once reconnected.
	Lien bool `json:"lien"`
}

// etatMaj is maj/etat.json.
type etatMaj struct {
	agentproto.MajEtat
	// Lien: copied from the request during the application.
	Lien bool `json:"lien,omitempty"`
	// Time (Unix) of the write.
	Heure int64 `json:"heure"`
}

// sain is the content of CheminSain.
type sain struct {
	Version string `json:"version"`
	Heure   int64  `json:"heure"`
}

// nomPaquet returns the file name of a package, as scripts/paquet.sh and
// apt name it.
func nomPaquet(version, arch string) string {
	return "relais-agent_" + version + "_" + arch + ".deb"
}

// comparerVersions compares two package versions like dpkg (upstream
// part: "~" before everything, even the end; digits by value; letters
// before other signs): -1, 0 or 1.
func comparerVersions(a, b string) int {
	ordre := func(c byte) int {
		switch {
		case c == '~':
			return -1
		case c >= '0' && c <= '9':
			return 0
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
			return int(c)
		}
		return int(c) + 256
	}
	for a != "" || b != "" {
		// Non-numeric part.
		for a != "" && (a[0] < '0' || a[0] > '9') || b != "" && (b[0] < '0' || b[0] > '9') {
			ca, cb := 0, 0
			if a != "" {
				ca = ordre(a[0])
			}
			if b != "" {
				cb = ordre(b[0])
			}
			if ca != cb {
				return cmpInt(ca, cb)
			}
			a, b = a[1:], b[1:]
		}
		// Numeric part, by value.
		for a != "" && a[0] == '0' {
			a = a[1:]
		}
		for b != "" && b[0] == '0' {
			b = b[1:]
		}
		na, nb := 0, 0
		for na < len(a) && a[na] >= '0' && a[na] <= '9' {
			na++
		}
		for nb < len(b) && b[nb] >= '0' && b[nb] <= '9' {
			nb++
		}
		if na != nb {
			return cmpInt(na, nb)
		}
		if r := strings.Compare(a[:na], b[:nb]); r != 0 {
			return r
		}
		a, b = a[na:], b[nb:]
	}
	return 0
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
