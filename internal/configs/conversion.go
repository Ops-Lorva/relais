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

// avantCorrespondance is called between writing the converted file and
// setting its mapping; the tests simulate a cut there.
var avantCorrespondance = func(configID int64) error { return nil }

// progression: one log line every progression conversions.
const progression = 100

// ancienne is a 0.6 configuration to convert.
type ancienne struct {
	id     int64
	site   sql.NullInt64
	hote   string
	typ    string
	chemin string
	recue  int64
}

// Convertir copies each 0.6 configuration (archive_configs) that does not
// yet have a mapping (configs_fichiers) into a library file: decrypted,
// rewritten by bibliotheque.AjouterFichier into the sensitive
// Configurations folder of the site of the time (without a site, or site
// gone: the folder of the configurations without a site), as
// <hostname>_<date>_<time>.cfg in the configured time zone (startup
// suffixed "-startup", other "-autre", name already taken by another
// content: "-<id>"). The original file configs/<id>.rlv stays in place,
// as does the archive row.
//
// Called at startup, before the service; resumed without duplicates after
// a cut: a configuration is converted when its mapping is set (a single
// write), and a file already written under the wanted name with the same
// content is taken over instead of being copied again. An unreadable
// configuration is left for the next startup.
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

// aConvertir returns the archived configurations without a mapping, by
// identifier.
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

// lireAncienne returns the plaintext of a 0.6 configuration.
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

// convertirUne writes (or takes over) a configuration's file and returns
// its identifier.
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
			return id, nil // written before a cut: taken over
		case err == nil:
			continue // name taken by another content
		case !bibliotheque.Introuvable(err):
			return 0, err
		}
		return bibliotheque.AjouterFichier(ctx, d, dossierID, nom, bytes.NewReader(clair), 0)
	}
	return 0, fmt.Errorf("noms %s déjà pris", nomFichier(hote, quand, c.typ, "[-id]"))
}

// dossierDe returns the site's Configurations folder, that of the
// configurations without a site if the site is null or no longer exists.
func dossierDe(ctx context.Context, d *app.Deps, site sql.NullInt64) (int64, error) {
	if site.Valid {
		id, err := bibliotheque.DossierSensibleDuSite(ctx, d, site.Int64, bibliotheque.DossierConfigurations)
		if !bibliotheque.Introuvable(err) {
			return id, err
		}
	}
	return bibliotheque.DossierResultatsSensible(ctx, d)
}
