package notifications

import (
	"fmt"
	"html"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// detailsCaches: details that only serve to build the link, or that only
// machines read (engine: which side renders a web screen).
var detailsCaches = map[string]bool{"execution": true, "operation": true, "connexion": true, "request": true, "engine": true}

// detailsCachesPar: details hidden for one event type only (reglages.modifies:
// the internal settings counter).
var detailsCachesPar = map[evenements.Type]map[string]bool{evenements.ReglagesModifies: {"version": true}}

// acteurSysteme: the name some emitters give the system, in French; told
// in the recipient's language.
const acteurSysteme = "système"

// raisons translate the reasons the boxes write in French
// (scripts.isolement_reseau, boitier.profil_retour) whose form carries a
// variable part, {0} in the translation.
var raisons = []struct {
	motif *regexp.Regexp
	cle   string
}{
	{regexp.MustCompile(`^noyau (\S+) antérieur à 5\.7 :`), "notifications.reason.kernel_old"},
	{regexp.MustCompile(`^cgroup v2 absent :`), "notifications.reason.no_cgroup2"},
	{regexp.MustCompile(`^version du noyau illisible \((.*)\) :`), "notifications.reason.kernel_unreadable"},
	{regexp.MustCompile(`^activation impossible : (.*)$`), "notifications.reason.activation"},
}

// valeur returns a detail's value as told to a recipient: its translation
// (notifications.value.<clé>.<valeur>), a box's French reason translated,
// otherwise the value itself.
func valeur(langue, k, v string) string {
	if t := traduit(langue, "notifications.value."+k+"."+v, ""); t != "" {
		return t
	}
	if k == "raison" {
		for _, r := range raisons {
			if m := r.motif.FindStringSubmatch(v); m != nil {
				args := make([]any, 0, len(m)-1)
				for _, a := range m[1:] {
					args = append(args, a)
				}
				return i18n.T(langue, r.cle, args...)
			}
		}
	}
	return v
}

// nomActeur returns the actor's name told to a recipient: the system in
// their language.
func nomActeur(langue, acteur string) string {
	if acteur == "" || acteur == acteurSysteme {
		return i18n.T(langue, "notifications.actor.system")
	}
	return acteur
}

// idDemandeCLI: the identifier of a command request (clirequests).
var idDemandeCLI = regexp.MustCompile(`^c-[0-9a-f]{16}$`)

// Detail is a detail line of a message: label and value, in the
// recipient's language.
type Detail struct{ Libelle, Valeur string }

// traduit returns the translation of cle, or defaut if the key does not
// exist.
func traduit(langue, cle, defaut string) string {
	if t := i18n.T(langue, cle); t != cle {
		return t
	}
	return defaut
}

// rediger returns the subject, the sentence and the details of an event
// in the given language. Keys: notifications.event.<type>.subject and
// .text, with {0} the box ("Relais-04 · Clinique Nord"), {1} the actor,
// {2} the subject user; notifications.detail.<clé> for a label,
// notifications.value.<clé>.<valeur> for a known value. A name already
// said by the sentence is not repeated.
func rediger(langue string, e evenements.Evenement, boitier, site, utilisateur string) (sujet, phrase string, details []Detail) {
	lieu := boitier
	if boitier != "" && site != "" {
		lieu += " · " + site
	}
	acteur := nomActeur(langue, e.Acteur)
	base := "notifications.event." + string(e.Type)
	if e.Type == evenements.BoitierTechnicien && e.Detail["action"] == "sortie" {
		// Leaving the mode is the same event with its own sentence.
		base += ".sortie"
	}
	sujet = i18n.T(langue, base+".subject", lieu, acteur, utilisateur)
	phrase = i18n.T(langue, base+".text", lieu, acteur, utilisateur)
	cles := make([]string, 0, len(e.Detail))
	for k := range e.Detail {
		cles = append(cles, k)
	}
	slices.Sort(cles)
	for _, k := range cles {
		v := e.Detail[k]
		if v == "" || detailsCaches[k] || detailsCachesPar[e.Type][k] || ((k == "nom" || k == "site") && (v == boitier || v == site || v == utilisateur || v == acteur)) {
			continue
		}
		if k == "absent" {
			// Seconds away before a return (passerelle): told as the date the
			// box was last seen, in e.Quand's zone (the hub's, see dansFuseau).
			n, err := strconv.ParseInt(v, 10, 64)
			// Above maxAbsence the value is not an absence (a corrupt "last
			// seen"), and the duration would overflow: no line.
			if err != nil || n <= 0 || n > maxAbsence || e.Quand.IsZero() {
				continue
			}
			v = e.Quand.Add(-time.Duration(n) * time.Second).Format("2006-01-02 15:04 MST")
			details = append(details, Detail{i18n.T(langue, "notifications.detail.absent"), v})
			continue
		}
		details = append(details, Detail{traduit(langue, "notifications.detail."+k, k), valeur(langue, k, v)})
	}
	return sujet, phrase, details
}

// message returns the subject and the plain text of an event: the
// sentence, then one line per detail.
func message(langue string, e evenements.Evenement, boitier, site, utilisateur string) (sujet, texte string) {
	sujet, texte, details := rediger(langue, e, boitier, site, utilisateur)
	for _, x := range details {
		texte += "\n" + x.Libelle + " : " + x.Valeur
	}
	return sujet, texte
}

// Tones of a message.
const (
	tonInfo = iota
	tonBon
	tonAlerte
)

// ton returns an event's tone: alert for what needs a look.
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

// colours of the tones, in RRGGBB.
var couleurs = [...]int{tonInfo: 0x3B6FD9, tonBon: 0x2E9E5B, tonAlerte: 0xD64545}

// lien returns the path of the page the event concerns.
func lien(e evenements.Evenement) string {
	switch e.Type {
	case evenements.CompteSecurite, evenements.ConnexionEchecs:
		return "/account/security"
	case evenements.UtilisateurCree, evenements.UtilisateurDesactive, evenements.UtilisateurDroits:
		if e.SujetID != nil {
			return "/settings/users/" + strconv.FormatInt(*e.SujetID, 10)
		}
		return "/settings/users"
	case evenements.ReglagesModifies:
		return "/settings/devices"
	case evenements.TunnelRenumerote:
		return "/settings/network"
	case evenements.HubSauvegardeEchec, evenements.HubSauvegardeRetention:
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
	case evenements.CLIRequestPending:
		if id := e.Detail["request"]; idDemandeCLI.MatchString(id) {
			return "/activity/requests/" + id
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

// paramTerminal returns the terminal's c parameter of a connection:
// consoleN for "console:consoleN", "ssh:<adresse>" for an address; "" for
// an unreadable value.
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

// pied returns the end of a mail: the link to the page (if the public URL
// is known) and the signature.
func pied(langue, urlPublique, chemin string) string {
	var b strings.Builder
	if urlPublique != "" && chemin != "" {
		b.WriteString("\n\n" + strings.TrimSuffix(urlPublique, "/") + chemin)
	}
	b.WriteString("\n\n-- \n" + i18n.T(langue, "notifications.signature"))
	return b.String()
}

// htmlMail returns the formatted version of a mail: title, sentence,
// details in a table, button to adresse (if it is given).
//
// Readers switch to a dark theme (prefers-color-scheme, Outlook.com's
// data-ogsc/ogsb) or invert the colours themselves (Outlook for Mac): every
// surface and text carries its colour inline, for the readers that ignore
// style sheets; the card has a border that stays distinct from the page in
// both schemes; the button is a solid blue cell with white text, which an
// inversion leaves readable, instead of a dark fill.
func htmlMail(langue, titre, phrase string, details []Detail, t int, adresse, bouton, apres string) string {
	e := html.EscapeString
	var b strings.Builder
	fmt.Fprintf(&b, `<!DOCTYPE html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta name="color-scheme" content="light dark"><meta name="supported-color-schemes" content="light dark">`, e(langue))
	b.WriteString(`<style>:root{color-scheme:light dark;supported-color-schemes:light dark}` +
		`@media (prefers-color-scheme:dark){.fond{background:#0f1216!important;color:#e6e9ed!important}` +
		`.carte{background:#1d232b!important;border-left-color:#5b6675!important;border-right-color:#5b6675!important;border-bottom-color:#5b6675!important}` +
		`.tx{color:#e6e9ed!important}.mu{color:#a3adb9!important}.li{border-color:#39414b!important}.bt{background:#2557c2!important;color:#ffffff!important}}` +
		`[data-ogsb] .fond{background:#0f1216!important}[data-ogsb] .carte{background:#1d232b!important}` +
		`[data-ogsc] .tx{color:#e6e9ed!important}[data-ogsc] .mu{color:#a3adb9!important}[data-ogsc] .bt{color:#ffffff!important}</style></head>`)
	b.WriteString(`<body class="fond" bgcolor="#eef0f3" style="margin:0;padding:24px 12px;background:#eef0f3;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#1f2933">`)
	b.WriteString(`<table role="presentation" class="fond" width="100%" bgcolor="#eef0f3" cellpadding="0" cellspacing="0" style="background:#eef0f3"><tr><td align="center">`)
	fmt.Fprintf(&b, `<table role="presentation" class="carte" bgcolor="#ffffff" width="560" cellpadding="0" cellspacing="0" style="max-width:560px;width:100%%;background:#ffffff;border:1px solid #b8c0ca;border-top:4px solid #%06x;border-radius:10px">`, couleurs[t])
	fmt.Fprintf(&b, `<tr><td class="mu" style="padding:22px 26px 6px;font-size:12px;letter-spacing:.08em;text-transform:uppercase;color:#5f6b7a">%s</td></tr>`, e(i18n.T(langue, "notifications.signature")))
	fmt.Fprintf(&b, `<tr><td class="tx" style="padding:0 26px 10px;font-size:20px;line-height:1.3;font-weight:600;color:#1f2933">%s</td></tr>`, e(titre))
	if phrase != "" {
		fmt.Fprintf(&b, `<tr><td class="tx" style="padding:0 26px 16px;font-size:15px;line-height:1.5;color:#1f2933">%s</td></tr>`, strings.ReplaceAll(e(phrase), "\n", "<br>"))
	}
	if len(details) > 0 {
		b.WriteString(`<tr><td style="padding:0 26px 16px"><table role="presentation" class="li" width="100%" cellpadding="0" cellspacing="0" style="border-top:1px solid #e5e7eb">`)
		for _, x := range details {
			fmt.Fprintf(&b, `<tr><td class="mu li" style="padding:8px 12px 8px 0;border-bottom:1px solid #e5e7eb;font-size:13px;color:#5f6b7a;white-space:nowrap;vertical-align:top;width:1%%">%s</td>`+
				`<td class="tx li" style="padding:8px 0;border-bottom:1px solid #e5e7eb;font-size:14px;word-break:break-word;color:#1f2933">%s</td></tr>`, e(x.Libelle), e(x.Valeur))
		}
		b.WriteString(`</table></td></tr>`)
	}
	if adresse != "" {
		fmt.Fprintf(&b, `<tr><td style="padding:4px 26px 18px"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>`+
			`<td class="bt" align="center" bgcolor="#2557c2" style="border-radius:6px;background:#2557c2;border:1px solid #1b46a3">`+
			`<a class="bt" href="%s" style="display:inline-block;padding:10px 18px;border-radius:6px;border:1px solid #2557c2;background:#2557c2;color:#ffffff;font-size:14px;font-weight:600;text-decoration:none">%s</a>`+
			`</td></tr></table></td></tr>`, e(adresse), e(bouton))
	}
	if apres != "" {
		fmt.Fprintf(&b, `<tr><td class="mu" style="padding:0 26px 18px;font-size:13px;line-height:1.5;color:#5f6b7a">%s</td></tr>`, e(apres))
	}
	b.WriteString(`<tr><td style="padding:0 26px 22px"></td></tr></table></td></tr></table></body></html>`)
	return b.String()
}

// maxAbsence: the longest absence told in a message, in seconds (20 years).
const maxAbsence = 20 * 366 * 24 * 3600
