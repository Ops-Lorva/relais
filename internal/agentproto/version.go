package agentproto

import (
	"strconv"
	"strings"
)

// VersionAgentMin est la première version d'agent qui sert les outils,
// le shell et le flux tcp du rebond SSH ; un agent plus ancien ignore
// leurs demandes sans répondre.
var VersionAgentMin = [3]int{0, 4, 0}

// VersionAgentScripts est la première version d'agent qui sert les
// scripts, la confiance et la mise à jour par le hub (jalon 5) ; un agent
// plus ancien ignore scripts, execution.*, cle_publication, maj.agent et
// lister sans répondre.
var VersionAgentScripts = [3]int{0, 5, 0}

// VersionAgentOperations est la première version d'agent qui sert les
// opérations préparées et les lignes structurées (execution.donnees) du
// jalon 6 ; un agent plus ancien ignore operation sans répondre, et rend
// les lignes @equipement… dans la sortie brute sans les remonter.
var VersionAgentOperations = [3]int{0, 6, 0}

// VersionAgentConnexions est la première version d'agent qui lit le nom
// d'hôte sur l'invite d'une console libre (Port.Hostname) et ouvre un flux
// tcp vers l'adresse d'un équipement (CibleAdresse) ; un agent plus ancien
// n'envoie pas de nom et refuse cette cible (« cible refusée »).
var VersionAgentConnexions = [3]int{0, 7, 0}

// VersionAgentPINBoitier est la première version d'agent qui vérifie un
// PIN par des empreintes enveloppées par sa clé propre
// (Techniciens.Enveloppe) : la 1.0.0, première publiée après la 0.7.0 ;
// un agent plus ancien, préversions 1.0.0~rc comprises, reçoit
// l'empreinte commune.
var VersionAgentPINBoitier = [3]int{1, 0, 0}

// AgentTropAncien dit si la version annoncée par l'agent (« 0.3.1 »,
// « 0.4.0-2-gabc1234 ») précède VersionAgentMin. Une version illisible
// (« dev » d'un agent compilé sans -ldflags, vide) est tenue pour récente.
func AgentTropAncien(version string) bool { return avant(version, VersionAgentMin) }

// AgentSansScripts dit si la version annoncée par l'agent précède
// VersionAgentScripts, avec les mêmes règles que AgentTropAncien.
func AgentSansScripts(version string) bool { return avant(version, VersionAgentScripts) }

// AgentSansOperations dit si la version annoncée par l'agent précède
// VersionAgentOperations, avec les mêmes règles que AgentTropAncien.
func AgentSansOperations(version string) bool { return avant(version, VersionAgentOperations) }

// AgentSansConnexions dit si la version annoncée par l'agent précède
// VersionAgentConnexions, avec les mêmes règles que AgentTropAncien.
func AgentSansConnexions(version string) bool { return avant(version, VersionAgentConnexions) }

// avant dit si version précède min ; une version illisible est tenue pour
// récente. Le premier « - » ou « + » coupe un suffixe sans effet (git
// describe, métadonnées) ; un premier « ~ » marque une préversion au sens
// Debian (paquet « 0.6.0~rc.1 »), qui précède la version : 0.6.0~rc.1
// précède 0.6.0.
func avant(version string, min [3]int) bool {
	v := strings.TrimPrefix(version, "v")
	pre := false
	if i := strings.IndexAny(v, "-+~"); i >= 0 {
		v, pre = v[:i], v[i] == '~'
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return false
	}
	var n [3]int
	for i, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil || x < 0 {
			return false
		}
		n[i] = x
	}
	for i := range n {
		if n[i] != min[i] {
			return n[i] < min[i]
		}
	}
	return pre
}

// AgentSansPINBoitier dit si la version annoncée par l'agent précède
// VersionAgentPINBoitier, avec les mêmes règles que AgentTropAncien.
func AgentSansPINBoitier(version string) bool { return avant(version, VersionAgentPINBoitier) }

// VersionAgentWeb est la première version d'agent qui sert le flux web
// (écran d'un navigateur du boîtier) ; un agent plus ancien le refuse
// (« type de flux non servi »).
var VersionAgentWeb = [3]int{1, 1, 0}

// AgentSansWeb dit si la version annoncée par l'agent précède
// VersionAgentWeb, avec les mêmes règles que AgentTropAncien.
func AgentSansWeb(version string) bool { return avant(version, VersionAgentWeb) }
