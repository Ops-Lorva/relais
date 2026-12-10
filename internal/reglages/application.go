package reglages

import (
	"context"
	"crypto/rand"
	"log"
	"net/http"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// alphabetSansAmbiguite rules out the characters that get confused when
// reading a label: 0 O o, 1 l I.
const alphabetSansAmbiguite = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"

// longueurMdpWifi is the length of a drawn Wi‑Fi password.
const longueurMdpWifi = 16

// tirerMotDePasse returns a password from the unambiguous alphabet, drawn
// without bias.
func tirerMotDePasse() (string, error) {
	n := len(alphabetSansAmbiguite)
	limite := 256 - 256%n
	var b strings.Builder
	octet := make([]byte, 1)
	for b.Len() < longueurMdpWifi {
		if _, err := rand.Read(octet); err != nil {
			return "", err
		}
		if int(octet[0]) < limite {
			b.WriteByte(alphabetSansAmbiguite[int(octet[0])%n])
		}
	}
	return b.String(), nil
}

// tournerWifi serves POST /settings/wifi/rotate (admin, elevation): a new
// password for the whole fleet, broadcast to the boxes and displayed only
// once. It is never written to the log.
func tournerWifi(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	if r.PostFormValue("confirm") != "1" {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "settings.error.confirm"))
		return
	}
	mdp, err := tirerMotDePasse()
	if err == nil {
		_, err = enregistrer(ctx, d, app.UtilisateurDe(ctx), map[string]string{cleWifiMdp: mdp}, "settings.audit.wifi_password_changed")
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	e, err := lire(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	afficherAvec(w, r, d, e, http.StatusOK, "", mdp)
}

// ligneApplication is the state of the settings on a box.
type ligneApplication struct {
	ID        int64
	Nom       string
	Recue     int64 // acknowledged version (reglages.ok)
	Appliquee bool  // current version applied without error
	Erreur    string
	// Avertissement: non-blocking code (agentproto.AvertissementNTPAbsent).
	Avertissement string
	Wifi          string // active SSID ("": unknown)
	Source        string // local | hub
	Coupe         bool   // management Wi‑Fi switched off on the box
}

// lignesApplication returns, box by box (non-revoked, non-lite, by name),
// the received version, its application and the active Wi‑Fi.
func lignesApplication(ctx context.Context, d *app.Deps, version int64) ([]ligneApplication, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, IFNULL(nom, ''), reglages_version, reglages_appliques, IFNULL(reglages_erreur, ''),
		IFNULL(reglages_avertissement, ''), IFNULL(wifi_ssid, ''), IFNULL(wifi_source, ''), wifi_desactive FROM boitiers WHERE revoque_le IS NULL AND mode != ? ORDER BY nom COLLATE NOCASE`, agentproto.ModeLite)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []ligneApplication
	for rows.Next() {
		var a ligneApplication
		var appliques int64
		if err := rows.Scan(&a.ID, &a.Nom, &a.Recue, &appliques, &a.Erreur, &a.Avertissement, &a.Wifi, &a.Source, &a.Coupe); err != nil {
			return nil, err
		}
		a.Appliquee = appliques >= version && a.Erreur == ""
		l = append(l, a)
	}
	return l, rows.Err()
}

// EtatReglages is the state of the settings on a box: received version,
// current version applied, reported error.
type EtatReglages struct {
	Recue         int64
	Appliquee     bool
	Erreur        string
	Avertissement string // non-blocking code, agentproto.Avertissement*
}

// EtatsReglages returns the state of the settings of each non-revoked
// box.
func EtatsReglages(ctx context.Context, d *app.Deps) (map[int64]EtatReglages, error) {
	e, err := lire(ctx, d)
	if err != nil {
		return nil, err
	}
	l, err := lignesApplication(ctx, d, e.Version)
	if err != nil {
		return nil, err
	}
	m := make(map[int64]EtatReglages, len(l))
	for _, a := range l {
		m[a.ID] = EtatReglages{Recue: a.Recue, Appliquee: a.Appliquee, Erreur: a.Erreur, Avertissement: a.Avertissement}
	}
	return m, nil
}

// NoterEtat holds boitiers.reglages_appliques, reglages_erreur, wifi_ssid,
// wifi_source and wifi_desactive from the state reported by the box; an absent
// block changes nothing.
func NoterEtat(ctx context.Context, d *app.Deps, boitierID int64, e agentproto.Etat) error {
	if r := e.Reglages; r != nil {
		// An agent from before 1.0.0 reports missing NTP as an error.
		if r.Applique && r.Erreur == agentproto.ErreurNTPAbsenteAncienne {
			r.Erreur, r.Avertissement = "", agentproto.AvertissementNTPAbsent
		}
		var erreur, avertissement any
		if r.Erreur != "" {
			erreur = r.Erreur
		}
		if r.Avertissement != "" {
			avertissement = r.Avertissement
		}
		appliques := `reglages_appliques`
		args := []any{erreur, avertissement}
		if r.Applique && r.Erreur == "" {
			appliques = `?`
			args = append(args, r.Version)
		}
		args = append(args, boitierID)
		if _, err := d.DB.ExecContext(ctx, `UPDATE boitiers SET reglages_erreur = ?, reglages_avertissement = ?, reglages_appliques = `+appliques+` WHERE id = ?`, args...); err != nil {
			return err
		}
	}
	if wf := e.Wifi; wf != nil {
		var ssid any
		if wf.Actif {
			ssid = wf.SSID
		}
		if _, err := d.DB.ExecContext(ctx, `UPDATE boitiers SET wifi_ssid = ?, wifi_source = ?, wifi_desactive = ? WHERE id = ?`,
			ssid, wf.Source, wf.Desactive, boitierID); err != nil {
			return err
		}
	}
	return nil
}

// abonnerEtat holds the application state at each reported state.
func abonnerEtat(d *app.Deps) {
	d.Agents.SurEtat(func(boitierID int64, e agentproto.Etat) {
		if err := NoterEtat(context.Background(), d, boitierID, e); err != nil {
			log.Printf("reglages: état du boîtier %d : %v", boitierID, err)
		}
	})
}
