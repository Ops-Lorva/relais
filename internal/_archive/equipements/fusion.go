package equipements

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"regexp"
	"strings"
)

// origine est l'exécution dont viennent des lignes, vue de l'ingestion.
type origine struct {
	execID    string
	boitierID int64
	siteID    sql.NullInt64
	connexion string // « console:console1 », « ssh:192.0.2.2 » ; "" : inconnue
	// declaree : connexion déjà déclarée sur le boîtier avant ces lignes
	// (executions.ConnexionDeclaree) ; ne déclare qu'elle-même, jamais
	// une adresse lue dans les lignes.
	declaree bool
	quand    int64
}

// cible rend le type et la cible de la connexion de l'exécution (adresse
// normalisée pour ssh et telnet) ; typ vide si inconnue ou illisible.
func (o origine) cible() (typ, cible string) {
	typ, cible, _ = strings.Cut(o.connexion, ":")
	switch typ {
	case "console":
		if cible != "" {
			return typ, cible
		}
	case "ssh", "telnet":
		if a, ok := adresse(cible); ok {
			return typ, a
		}
	}
	return "", ""
}

// adresse rend s normalisée si c'est une adresse IP d'hôte joignable
// (ni boucle locale, ni non spécifiée, ni multicast).
func adresse(s string) (string, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || a.Zone() != "" || a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() {
		return "", false
	}
	return a.Unmap().String(), true
}

// fusionner range une ligne @equipement (décision 2) : la série fait
// l'équipement, quels que soient son nom ou son adresse. Les champs lus
// non vides remplacent les anciens ; l'équipement suit le boîtier et le
// site de l'exécution. Rend l'id (0 sans série) et vrai pour une série
// jamais vue.
func fusionner(ctx context.Context, tx *sql.Tx, o origine, c map[string]string) (int64, bool, error) {
	serie := strings.TrimSpace(c["serie"])
	if serie == "" {
		return 0, false, nil
	}
	typ, port := o.cible()
	if typ != "console" {
		port = ""
	}
	var id int64
	var famille string
	err := tx.QueryRowContext(ctx, `SELECT id, IFNULL(famille, '') FROM equipements WHERE serie = ?`, serie).Scan(&id, &famille)
	nouveau := errors.Is(err, sql.ErrNoRows)
	if err != nil && !nouveau {
		return 0, false, err
	}
	famille = familleDe(c, famille)
	if nouveau {
		source := "script"
		if typ == "console" {
			source = "console"
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO equipements (serie, nom, modele, version, plateforme, rommon, mode, famille, source,
			boitier_id, port_id, site_id, vu_le, premiere_vue, candidat) VALUES (?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, NULLIF(?, ''), ?, ?, ?, 0)`,
			serie, c["nom"], c["modele"], c["version"], c["plateforme"], c["rommon"], c["mode"], famille, source,
			o.boitierID, port, o.siteID, o.quand, o.quand)
		if err != nil {
			return 0, false, err
		}
		if id, err = res.LastInsertId(); err != nil {
			return 0, false, err
		}
	} else if _, err := tx.ExecContext(ctx, `UPDATE equipements SET nom = COALESCE(NULLIF(?, ''), nom), modele = COALESCE(NULLIF(?, ''), modele),
		version = COALESCE(NULLIF(?, ''), version), plateforme = COALESCE(NULLIF(?, ''), plateforme), rommon = COALESCE(NULLIF(?, ''), rommon),
		mode = COALESCE(NULLIF(?, ''), mode), famille = NULLIF(?, ''), boitier_id = ?, site_id = ?, vu_le = ?, candidat = 0,
		port_id = CASE WHEN ? != '' THEN ? ELSE port_id END WHERE id = ?`,
		c["nom"], c["modele"], c["version"], c["plateforme"], c["rommon"], c["mode"], famille, o.boitierID, o.siteID, o.quand,
		port, port, id); err != nil {
		return 0, false, err
	}
	if err := noterExecution(ctx, tx, o, id); err != nil {
		return 0, false, err
	}
	if a, ok := adresse(c["adresse"]); ok {
		if err := noterAdresse(ctx, tx, o, id, a); err != nil {
			return 0, false, err
		}
	}
	return id, nouveau, nil
}

// noterExecution rattache à l'équipement la connexion de l'exécution qui
// l'a lu : un port console est déclaré (règle du coffre) ; une adresse ne
// l'est que si la connexion l'était déjà ou si un humain l'a ajoutée.
// Les candidats à cette adresse sont rattachés.
func noterExecution(ctx context.Context, tx *sql.Tx, o origine, id int64) error {
	typ, cible := o.cible()
	switch typ {
	case "console":
		return noterConnexion(ctx, tx, id, typ, o.boitierID, cible, "", "console", true, o.quand)
	case "ssh", "telnet":
		manuel, err := ajouteeALaMain(ctx, tx, o, cible)
		if err != nil {
			return err
		}
		declaree := o.declaree || manuel
		if err := noterConnexion(ctx, tx, id, typ, o.boitierID, "", cible, sourceLue(manuel), declaree, o.quand); err != nil {
			return err
		}
		if declaree {
			if _, err := tx.ExecContext(ctx, `UPDATE equipements SET adresse_gestion = ? WHERE id = ? AND IFNULL(adresse_gestion, '') = ''`, cible, id); err != nil {
				return err
			}
		}
		return rattacherCandidats(ctx, tx, o, id, cible)
	}
	return nil
}

// noterAdresse range l'adresse lue dans @equipement. L'équipement ne
// déclare jamais lui-même une adresse (red team J6) : elle n'est déclarée
// que si un humain l'a ajoutée, et retire alors la déclaration des
// anciennes adresses lues de l'équipement et de tout autre équipement du
// site qui la portait. Lue depuis une connexion déjà déclarée (une console
// en pratique), elle devient l'adresse de gestion, simple information ;
// sinon elle n'est qu'une connexion proposée.
func noterAdresse(ctx context.Context, tx *sql.Tx, o origine, id int64, a string) error {
	manuel, err := ajouteeALaMain(ctx, tx, o, a)
	if err != nil {
		return err
	}
	if err := noterConnexion(ctx, tx, id, "ssh", o.boitierID, "", a, sourceLue(manuel), manuel, o.quand); err != nil {
		return err
	}
	if o.declaree || manuel {
		if _, err := tx.ExecContext(ctx, `UPDATE equipements SET adresse_gestion = ? WHERE id = ?`, a, id); err != nil {
			return err
		}
	}
	if manuel {
		if _, err := tx.ExecContext(ctx, `UPDATE equipement_connexions SET declaree = 0
			WHERE equipement_id = ? AND type IN ('ssh', 'telnet') AND adresse != ? AND source = 'script'`, id, a); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE equipement_connexions SET declaree = 0 WHERE adresse = ? AND equipement_id != ?
			AND equipement_id IN (SELECT id FROM equipements WHERE boitier_id = ? OR (site_id IS NOT NULL AND site_id = ?))`,
			a, id, o.boitierID, o.siteID); err != nil {
			return err
		}
	}
	return rattacherCandidats(ctx, tx, o, id, a)
}

// noterConnexion ajoute ou rafraîchit une connexion de l'équipement ; une
// connexion déclarée le reste (seule noterAdresse retire une déclaration).
func noterConnexion(ctx context.Context, tx *sql.Tx, id int64, typ string, boitierID int64, port, a, source string, declaree bool, quand int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO equipement_connexions (equipement_id, type, boitier_id, port_id, adresse, source, declaree, vu_le)
		VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?)
		ON CONFLICT (equipement_id, type, IFNULL(port_id, ''), IFNULL(adresse, '')) DO UPDATE SET
			boitier_id = excluded.boitier_id, vu_le = excluded.vu_le,
			source = CASE WHEN excluded.declaree > declaree THEN excluded.source ELSE source END,
			declaree = MAX(declaree, excluded.declaree)`,
		id, typ, boitierID, port, a, source, declaree, quand)
	return err
}

// sourceLue : source d'une connexion lue par un script ; « manuel » si un
// humain a ajouté l'adresse (sa déclaration ne se retire pas d'elle-même).
func sourceLue(manuel bool) string {
	if manuel {
		return "manuel"
	}
	return "script"
}

// ajouteeALaMain dit si un humain a ajouté l'adresse comme équipement du
// site ou du boîtier (candidat manuel non retiré) : elle est déclarée.
func ajouteeALaMain(ctx context.Context, tx *sql.Tx, o origine, a string) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM candidats WHERE source = 'manuel' AND retire_le IS NULL AND adresse = ?
		AND (boitier_id = ? OR (site_id IS NOT NULL AND site_id = ?))`, a, o.boitierID, o.siteID).Scan(&n)
	return n > 0, err
}

// rattacherCandidats rattache à l'équipement les candidats du site (ou du
// boîtier) à cette adresse, quelle que soit leur source.
func rattacherCandidats(ctx context.Context, tx *sql.Tx, o origine, id int64, a string) error {
	_, err := tx.ExecContext(ctx, `UPDATE candidats SET equipement_id = ? WHERE equipement_id IS NULL AND retire_le IS NULL AND adresse = ?
		AND (boitier_id = ? OR (site_id IS NOT NULL AND site_id = ?))`, id, a, o.boitierID, o.siteID)
	return err
}

// resoudre rend l'équipement joint par la connexion de l'exécution quand
// ses lignes ne portent pas de série : le dernier lu sur ce port console,
// ou à cette adresse sur le boîtier ou son site ; jamais un candidat. 0 :
// aucun.
func resoudre(ctx context.Context, tx *sql.Tx, o origine) (int64, error) {
	typ, cible := o.cible()
	var id int64
	var err error
	switch typ {
	case "console":
		err = tx.QueryRowContext(ctx, `SELECT c.equipement_id FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
			WHERE c.type = 'console' AND c.boitier_id = ? AND c.port_id = ? AND e.candidat = 0
			ORDER BY c.vu_le DESC LIMIT 1`, o.boitierID, cible).Scan(&id)
	case "ssh", "telnet":
		err = tx.QueryRowContext(ctx, `SELECT c.equipement_id FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
			WHERE c.adresse = ? AND e.candidat = 0 AND (c.boitier_id = ? OR (e.site_id IS NOT NULL AND e.site_id = ?))
			ORDER BY c.declaree DESC, c.vu_le DESC LIMIT 1`, cible, o.boitierID, o.siteID).Scan(&id)
	default:
		return 0, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// versionMajeure lit le premier nombre d'une version IOS (« 15.2(7)E9 »,
// « 17.9.4 »).
var versionMajeure = regexp.MustCompile(`(?:^|[^0-9.])([0-9]{2})\.[0-9]`)

// familleDe déduit la famille (manifeste.FamillesConnues) des champs de
// @equipement : « IOS XE », le mode install ou une version 16 ou 17 →
// cisco-iosxe ; « IOS » ou une version 12 ou 15 → cisco-ios ; sinon la
// famille connue.
func familleDe(c map[string]string, actuelle string) string {
	texte := strings.ToLower(c["plateforme"] + " " + c["version"])
	compact := strings.NewReplacer("-", "", " ", "", "_", "").Replace(texte)
	majeure := ""
	if m := versionMajeure.FindStringSubmatch(" " + c["version"]); m != nil {
		majeure = m[1]
	}
	switch {
	case strings.Contains(compact, "iosxe") || c["mode"] == "install" || majeure == "16" || majeure == "17":
		return "cisco-iosxe"
	case strings.Contains(compact, "ios") || majeure == "12" || majeure == "15":
		return "cisco-ios"
	}
	return actuelle
}
