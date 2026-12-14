package docsite

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Tabs of a router's or firewall's sheet: its ports, or its NAT rules.
const (
	tabPorts = "ports"
	tabRules = "rules"
)

// natWindow is a rule's window on the sheet: Rule, its input (Rule.ID
// zero for creation); Name, the saved name.
type natWindow struct {
	Rule NATRule
	Name string
	Open bool
}

// Key returns the window's id: "nat-0" for creation.
func (f natWindow) Key() string { return "nat-" + strconv.FormatInt(f.Rule.ID, 10) }

// CheminRegles returns the address of the device's rules tab.
func (e Equipement) CheminRegles() string {
	return "/sites/" + strconv.FormatInt(e.SiteID, 10) + "/equipment/" + strconv.FormatInt(e.ID, 10) + "?vue=" + tabRules + "#" + tabRules
}

// MessageInWindow says whether the page's message is shown in an open
// rule window, and so not above the sheet.
func (x equipementDonnees) MessageInWindow() bool {
	return x.Tab == tabRules && slices.ContainsFunc(x.NATWindows, func(f natWindow) bool { return f.Open })
}

// natWindows returns the creation window then that of each rule; the one
// of input (nil: of the URL's rule, ?rule=new or ?rule={id}) is open, with
// it.
func natWindows(r *http.Request, rules []NATRule, input *NATRule) []natWindow {
	l := []natWindow{{Rule: NATRule{Kind: NATPortForward, Protocol: "tcp", Enabled: true}}}
	for _, x := range rules {
		l = append(l, natWindow{Rule: x, Name: x.Name})
	}
	open := int64(-1)
	switch q := r.URL.Query().Get("rule"); {
	case input != nil:
		open = input.ID
	case q == "new":
		open = 0
	case q != "":
		open, _ = strconv.ParseInt(q, 10, 64)
	}
	for k := range l {
		if l[k].Rule.ID == open {
			l[k].Open = true
			if input != nil {
				l[k].Rule = *input
			}
		}
	}
	return l
}

// natSave receives a rule's window: created (…/nat/new) or modified
// (…/nat/{rid}). A refused input returns the sheet on its rules, the
// window open with the input.
func natSave(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	e, err := lireEquipement(ctx, d, s.ID, objet(r))
	if err == nil && !e.CarriesNAT() {
		err = ErrIntrouvable
	}
	if err != nil {
		echec(w, r, err)
		return
	}
	var id int64
	if v := r.PathValue("rid"); v != "" {
		if id, err = strconv.ParseInt(v, 10, 64); err != nil || id <= 0 {
			introuvable(w, r)
			return
		}
	}
	x := NATRule{ID: id, EquipmentID: e.ID, Name: r.PostFormValue("name"), Kind: r.PostFormValue("kind"), Protocol: r.PostFormValue("protocol"),
		Outside: r.PostFormValue("outside"), ExternalPort: r.PostFormValue("external_port"), InternalAddress: r.PostFormValue("internal_address"),
		InternalPort: r.PostFormValue("internal_port"), AllowedSource: r.PostFormValue("allowed_source"), SourceNetwork: r.PostFormValue("source_network"),
		TranslatedAddress: r.PostFormValue("translated_address"), Enabled: r.PostFormValue("enabled") != "", Note: r.PostFormValue("note")}
	saisie := x
	_, err = saveNATRule(ctx, d, app.UtilisateurDe(ctx), s, e, &x)
	var refus ErrSaisie
	switch {
	case errors.As(err, &refus):
		showEquipment(w, r, d, s, e, &saisie, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, e.CheminRegles(), http.StatusSeeOther)
	}
}

// natRetire removes rule {rid} of the device.
func natRetire(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	e, err := lireEquipement(ctx, d, s.ID, objet(r))
	if err == nil {
		id, _ := strconv.ParseInt(r.PathValue("rid"), 10, 64)
		err = retireNATRule(ctx, d, app.UtilisateurDe(ctx), s, e, id)
	}
	if err != nil {
		echec(w, r, err)
		return
	}
	http.Redirect(w, r, e.CheminRegles(), http.StatusSeeOther)
}
