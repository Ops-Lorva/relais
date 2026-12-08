package notifications

import (
	"fmt"
	"html"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// detailsCaches : détails qui ne servent qu'à bâtir le lien.
var detailsCaches = map[string]bool{"execution": true, "operation": true, "connexion": true}

// Detail est une ligne de détail d'un message : libellé et valeur, dans
// la langue du destinataire.
type Detail struct{ Libelle, Valeur string }

// traduit rend la traduction de cle, ou defaut si la clé n'existe pas.
func traduit(langue, cle, defaut string) string {
	if t := i18n.T(langue, cle); t != cle {
		return t
	}
	return defaut
}

// rediger rend le sujet, la phrase et les détails d'un événement dans la
// langue donnée. Clés : notifications.event.<type>.subject et .text, avec
// {0} le boîtier (« Relais-04 · Clinique Nord »), {1} l'acteur, {2}
// l'utilisateur sujet ; notifications.detail.<clé> pour un libellé,
// notifications.value.<clé>.<valeur> pour une valeur connue. Un nom déjà
// dit par la phrase n'est pas répété.
func rediger(langue string, e evenements.Evenement, boitier, site, utilisateur string) (sujet, phrase string, details []Detail) {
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
	phrase = i18n.T(langue, base+".text", lieu, acteur, utilisateur)
	cles := make([]string, 0, len(e.Detail))
	for k := range e.Detail {
		cles = append(cles, k)
	}
	slices.Sort(cles)
	for _, k := range cles {
		v := e.Detail[k]
		if v == "" || detailsCaches[k] || ((k == "nom" || k == "site") && (v == boitier || v == site || v == utilisateur || v == acteur)) {
			continue
		}
		details = append(details, Detail{traduit(langue, "notifications.detail."+k, k), traduit(langue, "notifications.value."+k+"."+v, v)})
	}
	return sujet, phrase, details
}

// message rend le sujet et le texte brut d'un événement : la phrase, puis
// une ligne par détail.
func message(langue string, e evenements.Evenement, boitier, site, utilisateur string) (sujet, texte string) {
	sujet, texte, details := rediger(langue, e, boitier, site, utilisateur)
	for _, x := range details {
		texte += "\n" + x.Libelle + " : " + x.Valeur
	}
	return sujet, texte
}

// Tons d'un message.
const (
	tonInfo = iota
	tonBon
	tonAlerte
)

// ton rend le ton d'un événement : alerte pour ce qui demande un regard.
func ton(t evenements.Type) int {
	switch t {
	case evenements.BoitierHorsLigne, evenements.BoitierPINRefuse, evenements.BoitierProfilRetour, evenements.ConnexionEchecs,
		evenements.HubSauvegardeEchec, evenements.ExecutionEchec, evenements.MajAgentEchec, evenements.CleNonReconnue,
		evenements.IsolementReseau, evenements.OperationEchec, evenements.EquipementNonRevenu:
		return tonAlerte
	case evenements.BoitierEnLigne, evenements.OperationTerminee:
		return tonBon
	}
	return tonInfo
}

// couleurs des tons, en RRGGBB.
var couleurs = [...]int{tonInfo: 0x3B6FD9, tonBon: 0x2E9E5B, tonAlerte: 0xD64545}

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

// htmlMail rend la version mise en forme d'un mail : titre, phrase,
// détails en tableau, bouton vers adresse (si elle est donnée).
func htmlMail(langue, titre, phrase string, details []Detail, t int, adresse, bouton, apres string) string {
	e := html.EscapeString
	var b strings.Builder
	// Couleurs posées sur chaque cellule pour les lecteurs qui ignorent les
	// feuilles de style ; le thème sombre des autres passe par les classes.
	fmt.Fprintf(&b, `<!DOCTYPE html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta name="color-scheme" content="light dark"><meta name="supported-color-schemes" content="light dark">`, e(langue))
	b.WriteString(`<style>@media (prefers-color-scheme:dark){.fond{background:#15181c!important}.carte{background:#22272e!important}.tx{color:#e6e9ed!important}.mu{color:#9aa5b1!important}.li{border-color:#39414b!important}.bt{background:#e6e9ed!important;color:#15181c!important}}</style></head>`)
	b.WriteString(`<body class="fond" style="margin:0;padding:24px 12px;background:#f3f4f6;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#1f2933">`)
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center">`)
	fmt.Fprintf(&b, `<table role="presentation" class="carte" width="560" cellpadding="0" cellspacing="0" style="max-width:560px;width:100%%;background:#ffffff;border-radius:10px;border-top:4px solid #%06x">`, couleurs[t])
	fmt.Fprintf(&b, `<tr><td class="mu" style="padding:22px 26px 6px;font-size:12px;letter-spacing:.08em;text-transform:uppercase;color:#6b7280">%s</td></tr>`, e(i18n.T(langue, "notifications.signature")))
	fmt.Fprintf(&b, `<tr><td class="tx" style="padding:0 26px 10px;font-size:20px;line-height:1.3;font-weight:600;color:#1f2933">%s</td></tr>`, e(titre))
	if phrase != "" {
		fmt.Fprintf(&b, `<tr><td class="tx" style="padding:0 26px 16px;font-size:15px;line-height:1.5;color:#1f2933">%s</td></tr>`, strings.ReplaceAll(e(phrase), "\n", "<br>"))
	}
	if len(details) > 0 {
		b.WriteString(`<tr><td style="padding:0 26px 16px"><table role="presentation" class="li" width="100%" cellpadding="0" cellspacing="0" style="border-top:1px solid #e5e7eb">`)
		for _, x := range details {
			fmt.Fprintf(&b, `<tr><td class="mu li" style="padding:8px 12px 8px 0;border-bottom:1px solid #e5e7eb;font-size:13px;color:#6b7280;white-space:nowrap;vertical-align:top;width:1%%">%s</td>`+
				`<td class="tx li" style="padding:8px 0;border-bottom:1px solid #e5e7eb;font-size:14px;word-break:break-word;color:#1f2933">%s</td></tr>`, e(x.Libelle), e(x.Valeur))
		}
		b.WriteString(`</table></td></tr>`)
	}
	if adresse != "" {
		fmt.Fprintf(&b, `<tr><td style="padding:4px 26px 18px"><a class="bt" href="%s" style="display:inline-block;padding:10px 18px;border-radius:6px;background:#1f2933;color:#ffffff;font-size:14px;font-weight:600;text-decoration:none">%s</a></td></tr>`, e(adresse), e(bouton))
	}
	if apres != "" {
		fmt.Fprintf(&b, `<tr><td class="mu" style="padding:0 26px 18px;font-size:13px;line-height:1.5;color:#6b7280">%s</td></tr>`, e(apres))
	}
	b.WriteString(`<tr><td style="padding:0 26px 22px"></td></tr></table></td></tr></table></body></html>`)
	return b.String()
}

// messageInvitation rend le sujet et le texte d'une invitation.
func messageInvitation(langue, nom, lienInvitation string) (sujet, texte string) {
	return i18n.T(langue, "notifications.invitation.subject"),
		i18n.T(langue, "notifications.invitation.text", nom) + "\n\n" + lienInvitation + "\n\n" + i18n.T(langue, "notifications.invitation.expiry")
}
