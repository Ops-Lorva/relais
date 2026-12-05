package notifications

import (
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// message rend le sujet et le texte d'un événement dans la langue donnée.
// Clés : notifications.event.<type>.subject et .text, avec {0} le boîtier
// (« Relais-04 · Clinique Nord »), {1} l'acteur, {2} l'utilisateur sujet.
func message(langue string, e evenements.Evenement, boitier, site, utilisateur string) (sujet, texte string) {
	lieu := boitier
	if boitier != "" && site != "" {
		lieu += " · " + site
	}
	acteur := e.Acteur
	if acteur == "" {
		acteur = i18n.T(langue, "notifications.actor.system")
	}
	base := "notifications.event." + string(e.Type)
	sujet = i18n.T(langue, base+".subject", lieu, acteur, utilisateur)
	texte = i18n.T(langue, base+".text", lieu, acteur, utilisateur)
	if len(e.Detail) > 0 {
		cles := make([]string, 0, len(e.Detail))
		for k := range e.Detail {
			cles = append(cles, k)
		}
		slices.Sort(cles)
		for _, k := range cles {
			texte += "\n" + k + " : " + e.Detail[k]
		}
	}
	return sujet, texte
}

// lien rend le chemin de la page concernée par l'événement.
func lien(e evenements.Evenement) string {
	switch e.Type {
	case evenements.CompteSecurite, evenements.ConnexionEchecs:
		return "/account/security"
	case evenements.UtilisateurCree, evenements.UtilisateurDesactive:
		if e.SujetID != nil {
			return "/settings/users/" + strconv.FormatInt(*e.SujetID, 10)
		}
		return "/settings/users"
	case evenements.ReglagesModifies:
		return "/settings/devices"
	case evenements.TunnelRenumerote:
		return "/settings/network"
	case evenements.HubSauvegardeEchec:
		return "/settings/data"
	case evenements.MajAgentEchec:
		return "/settings/devices"
	case evenements.ExecutionEchec:
		if id := e.Detail["execution"]; id != "" {
			return "/executions/" + id
		}
	case evenements.OperationTerminee, evenements.OperationEchec:
		if id, err := strconv.ParseInt(e.Detail["operation"], 10, 64); err == nil && id > 0 {
			return "/operations/" + strconv.FormatInt(id, 10)
		}
	case evenements.EquipementNonRevenu:
		if c := paramTerminal(e.Detail["connexion"]); c != "" && e.BoitierID != nil {
			return "/devices/" + strconv.FormatInt(*e.BoitierID, 10) + "/terminal?c=" + url.QueryEscape(c)
		}
	}
	if e.BoitierID != nil {
		return "/devices/" + strconv.FormatInt(*e.BoitierID, 10)
	}
	return "/"
}

// paramTerminal rend le paramètre c du terminal d'une connexion :
// consoleN pour « console:consoleN », « ssh:<adresse> » pour une adresse ;
// "" pour une valeur illisible.
func paramTerminal(connexion string) string {
	typ, reste, _ := strings.Cut(connexion, ":")
	switch typ {
	case "console":
		if n, err := strconv.Atoi(strings.TrimPrefix(reste, "console")); err == nil && n > 0 && reste == "console"+strconv.Itoa(n) {
			return reste
		}
	case "ssh", "telnet":
		if a, err := netip.ParseAddr(reste); err == nil && a.Zone() == "" {
			return typ + ":" + a.String()
		}
	}
	return ""
}

// pied rend la fin d'un mail : le lien vers la page (si l'URL publique est
// connue) et la signature.
func pied(langue, urlPublique, chemin string) string {
	var b strings.Builder
	if urlPublique != "" && chemin != "" {
		b.WriteString("\n\n" + strings.TrimSuffix(urlPublique, "/") + chemin)
	}
	b.WriteString("\n\n-- \n" + i18n.T(langue, "notifications.signature"))
	return b.String()
}

// messageInvitation rend le sujet et le texte d'une invitation.
func messageInvitation(langue, nom, lienInvitation string) (sujet, texte string) {
	return i18n.T(langue, "notifications.invitation.subject"),
		i18n.T(langue, "notifications.invitation.text", nom) + "\n\n" + lienInvitation + "\n\n" + i18n.T(langue, "notifications.invitation.expiry")
}
