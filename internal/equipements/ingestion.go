package equipements

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/stockagedistant"
)

// clesConnues : clés rangées par type (docs/scripts.md) ; les autres sont
// écartées. stockage et fichier passent tels quels à stockagedistant.
var clesConnues = map[string][]string{
	lignes.TypeEquipement: {"serie", "nom", "modele", "version", "plateforme", "rommon", "adresse", "mode"},
	lignes.TypeInterface:  {"nom", "etat", "mode", "vlan", "poe", "description"},
	lignes.TypeVLAN:       {"id", "nom"},
	lignes.TypeVoisin:     {"nom", "modele", "adresse", "port_local", "port_distant", "protocole"},
	lignes.TypeStockage:   {"fs", "total", "libre"},
	lignes.TypeFichier:    {"fs", "nom", "taille", "etat"},
	lignes.TypeAlerte:     {"niveau", "message"},
}

// alertesMax : alertes notifiées par partie, au plus.
const alertesMax = 3

// propre revalide une ligne venue du boîtier (l'agent l'a bornée, pas le
// hub) : type connu, au plus lignes.ChampsMax champs, valeurs UTF-8 sans
// caractère de contrôle de lignes.TailleValeurMax au plus, VLAN de 1 à
// 4094, mode et état dans leur liste. Les clés inconnues sont écartées.
func propre(l lignes.Ligne) (lignes.Ligne, bool) {
	cles, connu := clesConnues[l.Type]
	if !connu || len(l.Champs) > lignes.ChampsMax {
		return lignes.Ligne{}, false
	}
	p := lignes.Ligne{Type: l.Type, Champs: map[string]string{}}
	for k, v := range l.Champs {
		if len(v) > lignes.TailleValeurMax || !utf8.ValidString(v) || strings.ContainsFunc(v, controle) {
			return lignes.Ligne{}, false
		}
		if slices.Contains(cles, k) {
			p.Champs[k] = strings.TrimSpace(v)
		}
	}
	switch v := p.Champs; l.Type {
	case lignes.TypeVLAN:
		if n, err := strconv.Atoi(v["id"]); err != nil || n < 1 || n > 4094 {
			return lignes.Ligne{}, false
		}
	case lignes.TypeEquipement:
		if v["mode"] != "" && !slices.Contains(lignes.Modes, v["mode"]) {
			return lignes.Ligne{}, false
		}
	case lignes.TypeFichier:
		if v["etat"] != "" && !slices.Contains(lignes.Etats, v["etat"]) {
			return lignes.Ligne{}, false
		}
	}
	return p, true
}

func controle(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }

// lireOrigine rend l'exécution execID vue du boîtier : sa connexion et son
// site si le hub l'a inscrite ; sinon (exécution locale, inscrite par son
// execution.locale après ses lignes) le site actuel du boîtier, connexion
// inconnue. Faux si l'exécution est celle d'un autre boîtier, ou si le
// boîtier est inconnu ou révoqué.
func lireOrigine(ctx context.Context, d *app.Deps, boitierID int64, execID string) (origine, bool, error) {
	o := origine{execID: execID, boitierID: boitierID, quand: time.Now().Unix()}
	var proprietaire int64
	var connexion sql.NullString
	err := d.DB.QueryRowContext(ctx, `SELECT boitier_id, site_id, connexion FROM executions WHERE id = ?`, execID).Scan(&proprietaire, &o.siteID, &connexion)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		err = d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&o.siteID)
		if errors.Is(err, sql.ErrNoRows) {
			return o, false, nil
		}
		if err != nil {
			return o, false, err
		}
	case err != nil:
		return o, false, err
	case proprietaire != boitierID:
		return o, false, nil
	default:
		o.connexion = connexion.String
	}
	if o.connexion != "" {
		if o.declaree, err = executions.ConnexionDeclaree(ctx, d, boitierID, o.connexion); err != nil {
			return o, false, err
		}
	}
	return o, true, nil
}

// Ingerer range les lignes structurées de l'exécution execID du boîtier,
// partie par partie : la première qui résout l'équipement (série d'un
// @equipement, sinon la connexion de l'exécution) le lie à l'exécution, et
// les suivantes s'y rangent dans le même instantané. @equipement (fusion
// par série ; une autre série dans la même exécution est ignorée),
// @interface, @vlan, @voisin (et ses candidats), @alerte
// (equipement.non_revenu) ; @stockage et @fichier passent à
// stockagedistant.Ingerer. Les lignes sont revalidées ici, et bornées à
// lignes.ParExecutionMax sur toutes les parties. Sans équipement résolu,
// rien n'est rangé.
func Ingerer(ctx context.Context, d *app.Deps, boitierID int64, execID string, l []lignes.Ligne) error {
	if len(l) == 0 || !agentproto.IDExecutionValide(execID) {
		return nil
	}
	o, ok, err := lireOrigine(ctx, d, boitierID, execID)
	if err != nil || !ok {
		return err
	}
	var garde []lignes.Ligne
	for _, x := range l {
		if y, ok := propre(x); ok {
			garde = append(garde, y)
		}
	}
	if len(garde) == 0 {
		return nil
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var id, lie, rangees int64
	var serie string
	err = tx.QueryRowContext(ctx, `SELECT x.equipement_id, x.boitier_id, x.lu_le, x.lignes, e.serie FROM equipement_executions x
		JOIN equipements e ON e.id = x.equipement_id WHERE x.execution_id = ?`, execID).Scan(&id, &lie, &o.quand, &rangees, &serie)
	premiere := errors.Is(err, sql.ErrNoRows)
	switch {
	case premiere:
	case err != nil:
		return err
	case lie != boitierID:
		return nil
	}
	if reste := int64(lignes.ParExecutionMax) - rangees; reste <= 0 {
		return nil
	} else if int64(len(garde)) > reste {
		garde = garde[:reste]
	}

	var nouveau bool
	for _, x := range garde {
		s := x.Champs["serie"]
		if x.Type != lignes.TypeEquipement || s == "" || (serie != "" && s != serie) {
			continue
		}
		eid, n, err := fusionner(ctx, tx, o, x.Champs)
		if err != nil {
			return err
		}
		id, serie, nouveau = eid, s, nouveau || n
	}
	if id == 0 {
		if id, err = resoudre(ctx, tx, o); err != nil || id == 0 {
			return err
		}
	}
	if premiere {
		// Instantané strictement plus récent que les précédents de
		// l'équipement : deux exécutions de la même seconde ne se mêlent pas.
		if err := tx.QueryRowContext(ctx, `SELECT MAX(?, IFNULL(MAX(lu_le) + 1, 0)) FROM equipement_executions WHERE equipement_id = ?`,
			o.quand, id).Scan(&o.quand); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO equipement_executions (execution_id, equipement_id, boitier_id, site_id, lu_le, lignes)
			VALUES (?, ?, ?, ?, ?, ?)`, execID, id, boitierID, o.siteID, o.quand, len(garde)); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, `UPDATE equipement_executions SET lignes = lignes + ? WHERE execution_id = ?`, len(garde), execID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE equipements SET vu_le = MAX(IFNULL(vu_le, 0), ?) WHERE id = ?`, time.Now().Unix(), id); err != nil {
		return err
	}
	alertes, err := instantanes(ctx, tx, o, id, garde)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	ev := func(t evenements.Type, detail map[string]string) {
		var nom string
		d.DB.QueryRowContext(ctx, `SELECT IFNULL(nom, '') FROM equipements WHERE id = ?`, id).Scan(&nom)
		detail["equipement"] = strconv.FormatInt(id, 10)
		detail["serie"] = serie
		detail["nom"] = nom
		d.Evenements.Publier(evenements.Evenement{Type: t, Quand: time.Now(), BoitierID: &boitierID, Acteur: "système", Detail: detail})
	}
	if nouveau {
		ev(evenements.EquipementNouveau, map[string]string{})
	}
	for _, a := range alertes {
		ev(evenements.EquipementNonRevenu, map[string]string{"message": a})
	}
	if err := stockagedistant.Ingerer(ctx, d, id, execID, garde); err != nil {
		log.Printf("equipements: stockage de l'équipement %d (%s) : %v", id, execID, err)
	}
	return nil
}

// instantanes range @interface, @vlan et @voisin dans l'instantané o.quand
// de l'équipement, et rend les messages des @alerte (alertesMax au plus,
// sans doublon).
func instantanes(ctx context.Context, tx *sql.Tx, o origine, id int64, l []lignes.Ligne) ([]string, error) {
	var alertes []string
	for _, x := range l {
		c := x.Champs
		var err error
		switch x.Type {
		case lignes.TypeInterface:
			if c["nom"] == "" {
				continue
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO equipement_interfaces (equipement_id, nom, etat, mode, vlan, poe, description, lu_le)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, c["nom"], c["etat"], c["mode"], c["vlan"], c["poe"], c["description"], o.quand)
		case lignes.TypeVLAN:
			_, err = tx.ExecContext(ctx, `INSERT INTO equipement_vlans (equipement_id, id, nom, lu_le) VALUES (?, ?, ?, ?)`, id, c["id"], c["nom"], o.quand)
		case lignes.TypeVoisin:
			if _, err = tx.ExecContext(ctx, `INSERT INTO equipement_voisins (equipement_id, nom, modele, adresse, port_local, port_distant, protocole, lu_le)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, c["nom"], c["modele"], c["adresse"], c["port_local"], c["port_distant"], c["protocole"], o.quand); err == nil {
				err = candidatVoisin(ctx, tx, o.siteID, o.boitierID, voisin{c["nom"], c["modele"], c["adresse"], c["protocole"]}, o.quand)
			}
		case lignes.TypeAlerte:
			if m := tronquer(c["message"], 200); m != "" && len(alertes) < alertesMax && !slices.Contains(alertes, m) {
				alertes = append(alertes, m)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return alertes, nil
}

// tronquer coupe s à n octets au plus, sur une limite de caractère.
func tronquer(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
