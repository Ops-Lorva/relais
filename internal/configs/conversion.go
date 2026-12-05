package configs

import (
	"bytes"
	"context"
	"crypto/sha512"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/invite"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

// avantCorrespondance est appelée entre l'écriture du fichier converti et
// la pose de sa correspondance ; les tests y simulent une coupure.
var avantCorrespondance = func(configID int64) error { return nil }

// progression : une ligne de journal toutes les progression conversions.
const progression = 100

// ancienne est une configuration de la 0.6 à convertir.
type ancienne struct {
	id     int64
	site   sql.NullInt64
	hote   string
	typ    string
	chemin string
	recue  int64
}

// Convertir copie chaque configuration de la 0.6 (archive_configs) qui n'a
// pas encore de correspondance (configs_fichiers) en fichier de la
// bibliothèque : déchiffrée, réécrite par bibliotheque.AjouterFichier dans
// le dossier Configurations, sensible, du site de l'époque (sans site, ou
// site disparu : le dossier des configurations sans site), sous
// <nom d'hôte>_<date>_<heure>.cfg dans le fuseau réglé (startup suffixé
// « -startup », autre « -autre », nom déjà pris par un autre contenu : « -<id> »). Le
// fichier d'origine configs/<id>.rlv reste en place, la ligne d'archive
// aussi.
//
// Appelée au démarrage, avant le service ; reprise sans doublon après une
// coupure : une configuration est convertie quand sa correspondance est
// posée (une seule écriture), et un fichier déjà écrit sous le nom voulu
// avec le même contenu est repris au lieu d'être recopié. Une
// configuration illisible est laissée pour le prochain démarrage.
func Convertir(ctx context.Context, d *app.Deps) error {
	l, err := aConvertir(ctx, d)
	if err != nil || len(l) == 0 {
		return err
	}
	log.Printf("configs: %d configuration(s) à convertir en fichiers", len(l))
	loc := reglages.Fuseau(ctx, d)
	faites, illisibles := 0, 0
	for _, c := range l {
		if err := ctx.Err(); err != nil {
			return err
		}
		clair, err := lireAncienne(d, c.chemin)
		if err != nil {
			log.Printf("configs: configuration %d illisible, laissée : %v", c.id, err)
			illisibles++
			continue
		}
		fichierID, err := convertirUne(ctx, d, c, clair, loc)
		if err != nil {
			return fmt.Errorf("configs: conversion de la configuration %d : %w", c.id, err)
		}
		if err := avantCorrespondance(c.id); err != nil {
			return err
		}
		if _, err := d.DB.ExecContext(ctx, `INSERT INTO configs_fichiers (config_id, fichier_id, converti_le) VALUES (?, ?, ?)`,
			c.id, fichierID, time.Now().Unix()); err != nil {
			return fmt.Errorf("configs: correspondance de la configuration %d : %w", c.id, err)
		}
		if faites++; faites%progression == 0 {
			log.Printf("configs: %d/%d configuration(s) converties", faites, len(l))
		}
	}
	log.Printf("configs: %d configuration(s) converties, %d illisible(s)", faites, illisibles)
	return nil
}

// aConvertir rend les configurations archivées sans correspondance, par
// identifiant.
func aConvertir(ctx context.Context, d *app.Deps) ([]ancienne, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT a.id, a.site_id, IFNULL(a.nom_hote, ''), a.type, a.chemin, a.recue_le
		FROM archive_configs a WHERE NOT EXISTS (SELECT 1 FROM configs_fichiers f WHERE f.config_id = a.id) ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []ancienne
	for rows.Next() {
		var c ancienne
		if err := rows.Scan(&c.id, &c.site, &c.hote, &c.typ, &c.chemin, &c.recue); err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	return l, rows.Err()
}

// lireAncienne rend le clair d'une configuration de la 0.6.
func lireAncienne(d *app.Deps, chemin string) ([]byte, error) {
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r, err := d.Cles.Lecteur(f)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// convertirUne écrit (ou reprend) le fichier d'une configuration et rend
// son identifiant.
func convertirUne(ctx context.Context, d *app.Deps, c ancienne, clair []byte, loc *time.Location) (int64, error) {
	dossierID, err := dossierDe(ctx, d, c.site)
	if err != nil {
		return 0, err
	}
	hote, ok := invite.Propre(c.hote)
	if !ok {
		if hote, ok = invite.Propre(nomHote(clair)); !ok {
			hote = nomParDefaut
		}
	}
	s := sha512.Sum512(clair)
	empreinte := hex.EncodeToString(s[:])
	quand := time.Unix(c.recue, 0).In(loc)
	for _, doublon := range []string{"", "-" + fmt.Sprint(c.id)} {
		nom := nomFichier(hote, quand, c.typ, doublon)
		id, sha, err := bibliotheque.FichierNomme(ctx, d, dossierID, nom)
		switch {
		case err == nil && sha == empreinte:
			return id, nil // écrit avant une coupure : repris
		case err == nil:
			continue // nom pris par un autre contenu
		case !bibliotheque.Introuvable(err):
			return 0, err
		}
		return bibliotheque.AjouterFichier(ctx, d, dossierID, nom, bytes.NewReader(clair), 0)
	}
	return 0, fmt.Errorf("noms %s déjà pris", nomFichier(hote, quand, c.typ, "[-id]"))
}

// dossierDe rend le dossier Configurations du site, celui des
// configurations sans site si le site est nul ou n'existe plus.
func dossierDe(ctx context.Context, d *app.Deps, site sql.NullInt64) (int64, error) {
	if site.Valid {
		id, err := bibliotheque.DossierSensibleDuSite(ctx, d, site.Int64, bibliotheque.DossierConfigurations)
		if !bibliotheque.Introuvable(err) {
			return id, err
		}
	}
	return bibliotheque.DossierResultatsSensible(ctx, d)
}
