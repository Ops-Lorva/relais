package formulaire

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Validation errors (i18n keys, per field).
const (
	ErreurRequis    = "form.error.required"
	ErreurUneValeur = "form.error.single"
	ErreurNombre    = "form.error.number"
	ErreurMin       = "form.error.min"
	ErreurMax       = "form.error.max"
	ErreurMotif     = "form.error.pattern"
	ErreurChoix     = "form.error.choice"
	ErreurListeVide = "form.error.empty_list"
	ErreurCase      = "form.error.checkbox"
	ErreurIP        = "form.error.ip"
	ErreurReseau    = "form.error.network"
	ErreurVLAN      = "form.error.vlan"
	ErreurInterface = "form.error.interface"
	ErreurConnexion = "form.error.connection"
	ErreurType      = "form.error.type"
	ErreurCoffre    = "form.error.vault"
)

var motifInterface = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9/.:-]{0,63}$`)

// Valider checks valeurs (posted form) and returns the values to pass on
// (hidden fields excluded, mot_de_passe included: to be put in Secrets by
// the caller) and the errors per field (i18n keys). At the slightest
// error, the returned values are nil: nothing to launch. A checkbox is
// "true" or "false"; a multiple field, its values separated by a space;
// an empty field takes its Defaut.
func Valider(champs []Champ, valeurs map[string][]string) (map[string]string, map[string]string) {
	vis := Visibles(champs, valeurs)
	ok := map[string]string{}
	errs := map[string]string{}
	for _, c := range champs {
		if !vis[c.ID] {
			continue
		}
		v, e := validerChamp(c, valeurs[c.ID])
		if e != "" {
			errs[c.ID] = e
			continue
		}
		if v != "" || c.Type == "case" || c.Requis {
			ok[c.ID] = v
		}
	}
	coffre(champs, ok, errs)
	if len(errs) > 0 {
		return nil, errs
	}
	return ok, errs
}

// coffre: outside CoffrePartout (admin), a vault credential only goes to
// a connection declared on the box; to an entered or merely offered
// address, or without a connection (the script chooses its target alone),
// it is entered by hand (red team J5).
func coffre(champs []Champ, ok, errs map[string]string) {
	if !slices.ContainsFunc(champs, func(c Champ) bool { return c.Type == TypeConnexion }) {
		for _, i := range champs {
			if i.Type == "identifiant" && ok[i.ID] != "" && !i.CoffrePartout {
				errs[i.ID] = ErreurCoffre
			}
		}
		return
	}
	for _, c := range champs {
		cx, choisie := ok[c.ID]
		if c.Type != TypeConnexion || !choisie || c.CoffrePartout || slices.Contains(c.Declarees, cx) {
			continue
		}
		for _, i := range champs {
			if i.Type == "identifiant" && ok[i.ID] != "" {
				errs[i.ID] = ErreurCoffre
			}
		}
	}
}

// AReafficher returns the posted values to put back in the form after an
// error: everything but the passwords, never sent back.
func AReafficher(champs []Champ, valeurs map[string][]string) map[string][]string {
	re := make(map[string][]string, len(valeurs))
	for _, c := range champs {
		if c.Type != "mot_de_passe" && valeurs[c.ID] != nil {
			re[c.ID] = slices.Clone(valeurs[c.ID])
		}
	}
	return re
}

// validerChamp checks the raw values of a visible field.
func validerChamp(c Champ, brut []string) (string, string) {
	var vs []string
	for _, v := range brut {
		if c.Type != "mot_de_passe" {
			v = strings.TrimSpace(v)
		}
		if v != "" {
			vs = append(vs, v)
		}
	}
	if c.Type == "case" {
		switch len(vs) {
		case 0:
			return "false", ""
		case 1:
			if b, ok := lireCase(vs[0]); ok {
				return strconv.FormatBool(b), ""
			}
		}
		return "", ErreurCase
	}
	if estListe(c) && len(c.Options) == 0 && !c.Libre && (c.Requis || c.Source != "" || len(vs) > 0) {
		return "", ErreurListeVide
	}
	if len(vs) == 0 && c.Defaut != nil {
		if d := fmt.Sprint(c.Defaut); d != "" {
			vs = []string{d}
		}
	}
	if len(vs) == 0 {
		if c.Requis {
			return "", ErreurRequis
		}
		return "", ""
	}
	if len(vs) > 1 && !c.Multiple {
		return "", ErreurUneValeur
	}
	for i, v := range vs {
		n, e := validerValeur(c, v)
		if e != "" {
			return "", e
		}
		vs[i] = n
	}
	return strings.Join(vs, " "), ""
}

// estListe says whether the field is chosen from a list.
func estListe(c Champ) bool {
	switch c.Type {
	case "choix", "identifiant", "fichier", "port_console", TypeConnexion, TypeDestination:
		return true
	}
	return c.Source != ""
}

// validerValeur checks a non-empty value and returns it normalised.
func validerValeur(c Champ, v string) (string, string) {
	if estListe(c) && c.Type != TypeConnexion {
		if dansOptions(c.Options, v) {
			return v, ""
		}
		if !c.Libre {
			return "", ErreurChoix
		}
		if e := valeurLibre(c, v); e != "" {
			return "", e
		}
		return v, ""
	}
	switch c.Type {
	case TypeConnexion:
		return validerConnexion(c, v)
	case "texte":
		return v, bornesTexte(c, v)
	case "mot_de_passe":
		return v, ""
	case "nombre":
		x, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return "", ErreurNombre
		}
		return v, bornes(c, x)
	case "ip":
		if a, err := netip.ParseAddr(v); err != nil || a.Zone() != "" {
			return "", ErreurIP
		}
		return v, ""
	case "reseau":
		if p, err := netip.ParsePrefix(v); err != nil || p != p.Masked() {
			return "", ErreurReseau
		}
		return v, ""
	case "vlan":
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 4094 {
			return "", ErreurVLAN
		}
		return v, ""
	case "interface":
		if !motifInterface.MatchString(v) {
			return "", ErreurInterface
		}
		return v, ""
	}
	return "", ErreurType
}

// valeurLibre checks a free entry according to the field's type (a list
// read on the device keeps its type: vlan, interface…; a choice read on
// the device takes its source's format).
func valeurLibre(c Champ, v string) string {
	switch c.Source {
	case SourceInterfaces:
		if !motifInterface.MatchString(v) {
			return ErreurInterface
		}
	case SourceVLANs:
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 4094 {
			return ErreurVLAN
		}
	}
	switch c.Type {
	case "choix", "identifiant", "fichier", "port_console":
		return bornesTexte(Champ{Motif: c.Motif}, v)
	}
	l := c
	l.Source, l.Libre = "", false
	_, e := validerValeur(l, v)
	return e
}

// validerConnexion: an offered connection, or (free field) a new address
// "ssh:<ip>", "telnet:<ip>" or "<ip>" (SSH).
func validerConnexion(c Champ, v string) (string, string) {
	if dansOptions(c.Options, v) {
		return v, ""
	}
	if !c.Libre {
		return "", ErreurChoix
	}
	proto, adresse, ok := strings.Cut(v, ":")
	if !ok || (proto != "ssh" && proto != "telnet") {
		proto, adresse = "ssh", v
	}
	if a, err := netip.ParseAddr(adresse); err != nil || a.Zone() != "" {
		return "", ErreurConnexion
	}
	return proto + ":" + adresse, ""
}

// bornesTexte checks pattern (whole match) and length.
func bornesTexte(c Champ, v string) string {
	if c.Motif != "" {
		re, err := regexp.Compile(`^(?:` + c.Motif + `)$`)
		if err != nil || !re.MatchString(v) {
			return ErreurMotif
		}
	}
	return bornes(c, float64(utf8.RuneCountInString(v)))
}

// bornes checks x between Min and Max.
func bornes(c Champ, x float64) string {
	if c.Min != nil && x < *c.Min {
		return ErreurMin
	}
	if c.Max != nil && x > *c.Max {
		return ErreurMax
	}
	return ""
}

func dansOptions(opts []Option, v string) bool {
	return slices.ContainsFunc(opts, func(o Option) bool { return o.Valeur == v })
}

// lireCase reads a checkbox: on, true, 1, oui → true; off, false, 0, non → false.
func lireCase(v string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "on", "true", "1", "oui", "yes", "si", "sí":
		return true, true
	case "", "off", "false", "0", "non", "no":
		return false, true
	}
	return false, false
}
