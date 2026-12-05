// Package maj met à jour l'agent du boîtier depuis le hub : téléchargement
// et vérification du paquet (maj.agent), dépôt d'une demande que
// relais-maj.path fait appliquer en root par « relais-agent maj
// appliquer » (revérification avec la copie root des clés de confiance,
// RacineConfiance, paquet courant gardé,
// dpkg -i, attente de /run/relais/sain, retour à la version précédente).
//
// Le résultat de chaque étape est écrit dans maj/etat.json, que l'agent
// relit et envoie au hub (maj.etat) à chaque connexion et à chaque
// changement (docs/protocole-agent.md, § 16).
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

// Chemins (docs/protocole-agent.md, « Mise à jour »).
const (
	// Dossier, dans l'état de l'agent : paquets téléchargés, paquets
	// gardés (paquets/), etat.json.
	Dossier = "maj"
	// FichierDemande, dans Dossier : son changement déclenche
	// relais-maj.path.
	FichierDemande = "demande"
	// RacineConfiance : copie root des clés de confiance (0755 root, créé
	// par le postinst).
	RacineConfiance = "/var/lib/relais-maj"
	// CheminSain est écrit par l'agent (version, heure) une fois prêt.
	CheminSain = "/run/relais/sain"
)

// Fichiers et dossiers de Dossier.
const (
	// fichierEtat est le dernier état de la mise à jour, relu par l'agent.
	fichierEtat = "etat.json"
	// dossierPaquets garde, à root, les paquets installés : jamais vidé.
	dossierPaquets = "paquets"
)

// Réglages, remplacés en test.
var (
	// cheminDpkg installe un paquet (« dpkg -i <paquet> ») ; un faux en
	// test.
	cheminDpkg = "dpkg"
	// cheminSain : voir CheminSain.
	cheminSain = CheminSain
	// delaiSain : la nouvelle version a ce délai pour écrire cheminSain.
	delaiSain = 120 * time.Second
	// periodeSain : intervalle entre deux lectures de cheminSain.
	periodeSain = time.Second
	// cacheAPT : paquets téléchargés par apt, où trouver le paquet courant.
	cacheAPT = "/var/cache/apt/archives"
	// urlDepot, clesDepot : sinon, le paquet courant est pris dans le
	// dépôt APT et authentifié par son index signé (internal/depotapt) ;
	// RELAIS_AGENT_APT_URL et RELAIS_AGENT_APT_KEY_FILE (environnement de
	// relais-maj.service) les remplacent pour un dépôt auto-hébergé.
	urlDepot  = depotapt.URLOfficielle
	clesDepot = depotapt.CleOfficielle
	// versionCourante est la version qui tourne (et, pour l'aide root,
	// celle du paquet installé).
	versionCourante = agent.Version
	// racineConfiance : dossier à root de la copie des clés de confiance
	// avec laquelle l'aide root vérifie un paquet (scripts.SynchroniserRacine),
	// jamais confiance.json, qui appartient au compte relais.
	racineConfiance = RacineConfiance
	// Prêt de l'agent, pour cheminSain : socket locale et page web (port
	// 80 de internal/agent/web).
	cheminSocket = local.CheminSocket
	adresseWeb   = "127.0.0.1:80"
	// delaiPret borne l'attente de la socket et de la page web.
	delaiPret = 2 * time.Minute
	// periodeEtat : intervalle entre deux lectures de etat.json par
	// l'agent connecté.
	periodeEtat = 5 * time.Second
	// maintenant donne l'heure.
	maintenant = time.Now
)

// Bornes d'un paquet.
const tailleMaxPaquet = 200 << 20

// motifVersion : versions des paquets (scripts/paquet.sh).
var motifVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([~+][0-9A-Za-z.]+)?$`)

// Architectures des paquets (scripts/paquet.sh).
var architectures = map[string]bool{"amd64": true, "arm64": true, "armhf": true}

// demande est maj/demande : le paquet vérifié par l'agent, que l'aide root
// revérifie elle-même.
type demande struct {
	agentproto.MajAgent
	// Lien : l'agent était connecté au hub au dépôt ; la nouvelle version
	// n'est saine qu'une fois reconnectée.
	Lien bool `json:"lien"`
}

// etatMaj est maj/etat.json.
type etatMaj struct {
	agentproto.MajEtat
	// Lien : recopié de la demande pendant l'application.
	Lien bool `json:"lien,omitempty"`
	// Heure (Unix) de l'écriture.
	Heure int64 `json:"heure"`
}

// sain est le contenu de CheminSain.
type sain struct {
	Version string `json:"version"`
	Heure   int64  `json:"heure"`
}

// nomPaquet rend le nom de fichier d'un paquet, comme scripts/paquet.sh et
// apt le nomment.
func nomPaquet(version, arch string) string {
	return "relais-agent_" + version + "_" + arch + ".deb"
}

// comparerVersions compare deux versions de paquet comme dpkg (partie
// amont : « ~ » avant tout, même la fin ; chiffres par valeur ; lettres
// avant les autres signes) : -1, 0 ou 1.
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
		// Partie non numérique.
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
		// Partie numérique, par valeur.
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
