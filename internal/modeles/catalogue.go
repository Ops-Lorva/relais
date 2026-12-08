// Package modeles : catalogue de modèles d'équipements, lu à la demande
// dans une bibliothèque publique de définitions. Le hub n'en garde que les
// noms (marques, modèles des marques suivies) et, pour un modèle choisi
// sur une fiche d'équipement, sa définition et ses images.
package modeles

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Adresses de la bibliothèque : l'API qui liste les noms, et les fichiers
// bruts. Variables pour les tests.
var (
	API  = "https://api.github.com/repos/netbox-community/devicetype-library/git/trees/master:"
	Brut = "https://raw.githubusercontent.com/netbox-community/devicetype-library/master/"
)

// Rythmes de rafraîchissement des noms.
const (
	AgeMarques = 24 * time.Hour
	AgeModeles = time.Hour
)

// PortsMax : au-delà, les ports d'un modèle ne sont pas repris.
const PortsMax = 128

// tailles lues au plus : une liste de noms, une définition, une image.
const (
	tailleListe = 4 << 20
	tailleDef   = 1 << 20
	tailleImage = 8 << 20
)

var client = &http.Client{Timeout: 20 * time.Second}

// ErrIntrouvable : le modèle n'est pas (ou plus) dans la bibliothèque.
var ErrIntrouvable = errors.New("modèle introuvable")

// ErrInjoignable : la bibliothèque ne répond pas.
var ErrInjoignable = errors.New("bibliothèque de modèles injoignable")

func lire(ctx context.Context, adresse string, max int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, adresse, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "relais-hub")
	rep, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("%w : %v", ErrInjoignable, err)
	}
	defer rep.Body.Close()
	if rep.StatusCode == http.StatusNotFound {
		return nil, "", ErrIntrouvable
	}
	if rep.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%w : %s", ErrInjoignable, rep.Status)
	}
	b, err := io.ReadAll(io.LimitReader(rep.Body, max+1))
	if err != nil {
		return nil, "", fmt.Errorf("%w : %v", ErrInjoignable, err)
	}
	if int64(len(b)) > max {
		return nil, "", fmt.Errorf("%w : réponse trop grosse", ErrInjoignable)
	}
	return b, rep.Header.Get("Content-Type"), nil
}

// chemin échappe chaque élément d'un chemin de la bibliothèque.
func chemin(elements ...string) string {
	for k, e := range elements {
		elements[k] = url.PathEscape(e)
	}
	return strings.Join(elements, "/")
}

// noms liste les entrées d'un dossier de la bibliothèque : les
// sous-dossiers (dossiers) ou les fichiers.
func noms(ctx context.Context, dossier string, dossiers bool) ([]string, error) {
	b, _, err := lire(ctx, API+dossier, tailleListe)
	if err != nil {
		return nil, err
	}
	var v struct {
		Tree []struct{ Path, Type string }
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("%w : %v", ErrInjoignable, err)
	}
	var l []string
	for _, e := range v.Tree {
		if (e.Type == "tree") == dossiers {
			l = append(l, e.Path)
		}
	}
	return l, nil
}

// RafraichirMarques relit la liste des marques de la bibliothèque.
func RafraichirMarques(ctx context.Context, d *app.Deps) error {
	l, err := noms(ctx, "device-types", true)
	if err != nil {
		return err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, n := range l {
		if _, err := tx.ExecContext(ctx, `INSERT INTO modeles_marques (nom) VALUES (?) ON CONFLICT (nom) DO NOTHING`, n); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO modeles_etat (cle, valeur) VALUES ('marques_maj_le', ?)
		ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur`, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// RafraichirModeles relit les noms des modèles d'une marque suivie.
func RafraichirModeles(ctx context.Context, d *app.Deps, marque string) error {
	l, err := noms(ctx, chemin("device-types", marque), false)
	if err != nil {
		return err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM modeles_catalogue WHERE marque = ?`, marque); err != nil {
		return err
	}
	for _, n := range l {
		base, ok := strings.CutSuffix(n, ".yaml")
		if !ok {
			if base, ok = strings.CutSuffix(n, ".yml"); !ok {
				continue
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO modeles_catalogue (marque, fichier) VALUES (?, ?) ON CONFLICT DO NOTHING`, marque, base); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE modeles_marques SET modeles_maj_le = ? WHERE nom = ?`, time.Now().Unix(), marque); err != nil {
		return err
	}
	return tx.Commit()
}

// MarquesLe rend la date du dernier relevé des marques, 0 : jamais.
func MarquesLe(ctx context.Context, d *app.Deps) int64 {
	var le int64
	d.DB.QueryRowContext(ctx, `SELECT valeur FROM modeles_etat WHERE cle = 'marques_maj_le'`).Scan(&le)
	return le
}

// Echus rafraîchit ce qui a passé son âge : les marques, puis les modèles
// de chaque marque suivie.
func Echus(ctx context.Context, d *app.Deps) {
	maintenant := time.Now()
	if maintenant.Sub(time.Unix(MarquesLe(ctx, d), 0)) >= AgeMarques {
		if err := RafraichirMarques(ctx, d); err != nil {
			log.Printf("modeles: marques : %v", err)
		}
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT nom FROM modeles_marques WHERE suivie = 1 AND modeles_maj_le <= ?`, maintenant.Add(-AgeModeles).Unix())
	if err != nil {
		log.Printf("modeles: %v", err)
		return
	}
	var l []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			l = append(l, n)
		}
	}
	rows.Close()
	for _, n := range l {
		if err := RafraichirModeles(ctx, d, n); err != nil {
			log.Printf("modeles: %s : %v", n, err)
		}
	}
}

// Demarrer tient les noms à jour jusqu'à la fin de ctx.
func Demarrer(ctx context.Context, d *app.Deps) {
	go func() {
		tic := time.NewTicker(5 * time.Minute)
		defer tic.Stop()
		for {
			Echus(ctx, d)
			select {
			case <-ctx.Done():
				return
			case <-tic.C:
			}
		}
	}()
}

// Marque est une marque de la bibliothèque.
type Marque struct {
	Nom     string
	Suivie  bool
	Modeles int
	MajLe   int64
}

// Suivies rend les marques suivies.
func Suivies(ctx context.Context, d *app.Deps) ([]Marque, error) {
	return marques(ctx, d, `WHERE m.suivie = 1`, 0)
}

// Chercher rend les marques non suivies dont le nom contient q, au plus
// max.
func Chercher(ctx context.Context, d *app.Deps, q string, max int) ([]Marque, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	motif := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
	return marques(ctx, d, `WHERE m.suivie = 0 AND m.nom LIKE ? ESCAPE '\'`, max, motif)
}

func marques(ctx context.Context, d *app.Deps, ou string, max int, args ...any) ([]Marque, error) {
	q := `SELECT m.nom, m.suivie, m.modeles_maj_le, (SELECT COUNT(*) FROM modeles_catalogue c WHERE c.marque = m.nom)
		FROM modeles_marques m ` + ou + ` ORDER BY m.nom COLLATE NOCASE`
	if max > 0 {
		q += fmt.Sprintf(" LIMIT %d", max)
	}
	rows, err := d.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Marque
	for rows.Next() {
		var m Marque
		if err := rows.Scan(&m.Nom, &m.Suivie, &m.MajLe, &m.Modeles); err != nil {
			return nil, err
		}
		l = append(l, m)
	}
	return l, rows.Err()
}

// Suivre ajoute une marque connue aux marques suivies et relit ses
// modèles ; ErrIntrouvable si la bibliothèque n'a pas cette marque.
func Suivre(ctx context.Context, d *app.Deps, nom string) error {
	r, err := d.DB.ExecContext(ctx, `UPDATE modeles_marques SET suivie = 1 WHERE nom = ?`, nom)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrIntrouvable
	}
	return RafraichirModeles(ctx, d, nom)
}

// NePlusSuivre retire une marque des marques suivies ; les modèles déjà
// choisis sur des fiches restent.
func NePlusSuivre(ctx context.Context, d *app.Deps, nom string) error {
	if _, err := d.DB.ExecContext(ctx, `UPDATE modeles_marques SET suivie = 0, modeles_maj_le = 0 WHERE nom = ?`, nom); err != nil {
		return err
	}
	_, err := d.DB.ExecContext(ctx, `DELETE FROM modeles_catalogue WHERE marque = ?`, nom)
	return err
}

// Nom est un modèle du catalogue : sa marque et son nom.
type Nom struct{ Marque, Modele string }

// Ref rend la référence du modèle, « Marque/modèle ».
func (n Nom) Ref() string { return n.Marque + "/" + n.Modele }

// Choix rend les modèles des marques suivies.
func Choix(ctx context.Context, d *app.Deps) ([]Nom, error) {
	return choix(ctx, d, "")
}

func choix(ctx context.Context, d *app.Deps, modele string) ([]Nom, error) {
	q, args := `SELECT c.marque, c.fichier FROM modeles_catalogue c JOIN modeles_marques m ON m.nom = c.marque AND m.suivie = 1`, []any{}
	if modele != "" {
		q, args = q+` WHERE c.fichier = ? COLLATE NOCASE`, append(args, modele)
	}
	rows, err := d.DB.QueryContext(ctx, q+` ORDER BY c.marque COLLATE NOCASE, c.fichier COLLATE NOCASE`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Nom
	for rows.Next() {
		var n Nom
		if err := rows.Scan(&n.Marque, &n.Modele); err != nil {
			return nil, err
		}
		l = append(l, n)
	}
	return l, rows.Err()
}

// Trouver rend la référence du modèle de ce nom chez les marques suivies,
// vide s'il n'y est pas. Le même nom chez plusieurs marques : celui de
// marque, sinon aucun.
func Trouver(ctx context.Context, d *app.Deps, marque, modele string) (string, error) {
	modele = strings.TrimSpace(modele)
	if modele == "" {
		return "", nil
	}
	l, err := choix(ctx, d, modele)
	if err != nil {
		return "", err
	}
	for _, n := range l {
		if len(l) == 1 || strings.EqualFold(n.Marque, strings.TrimSpace(marque)) {
			return n.Ref(), nil
		}
	}
	return "", nil
}

// Definition est ce que le hub retient d'un modèle choisi.
type Definition struct {
	Ref, Marque, Modele, Reference string
	HauteurU                       int
	// Ports : le connecteur de chaque port, dans l'ordre : "rj45", "sfp"
	// ou "" (autre).
	Ports []string
	// Avant, Arriere : une image de cette face est gardée.
	Avant, Arriere bool
}

// connecteur rend le connecteur d'une interface de la bibliothèque ; ok
// faux pour ce qui n'est pas un port (radio, interface logique).
func connecteur(typ string) (string, bool) {
	t := strings.ToLower(typ)
	switch {
	case t == "virtual" || t == "lag" || t == "bridge" || strings.HasPrefix(t, "ieee802.11") || strings.HasPrefix(t, "ieee802.15") ||
		t == "gsm" || t == "cdma" || t == "lte" || t == "4g" || t == "5g" || strings.Contains(t, "wireless"):
		return "", false
	case strings.Contains(t, "sfp") || strings.Contains(t, "xfp") || strings.Contains(t, "base-x-") || strings.Contains(t, "cfp") || strings.Contains(t, "x2"):
		return "sfp", true
	case strings.Contains(t, "base-t") || strings.Contains(t, "base-tx"):
		return "rj45", true
	}
	return "", true
}

// analyser lit la définition d'un modèle.
func analyser(ref string, b []byte) (Definition, error) {
	var v struct {
		Manufacturer string  `yaml:"manufacturer"`
		Model        string  `yaml:"model"`
		PartNumber   string  `yaml:"part_number"`
		UHeight      float64 `yaml:"u_height"`
		Interfaces   []struct {
			Type string `yaml:"type"`
			Mgmt bool   `yaml:"mgmt_only"`
		} `yaml:"interfaces"`
	}
	if err := yaml.Unmarshal(b, &v); err != nil || v.Model == "" {
		return Definition{}, ErrIntrouvable
	}
	x := Definition{Ref: ref, Marque: v.Manufacturer, Modele: v.Model, Reference: v.PartNumber, HauteurU: int(v.UHeight + 0.5), Ports: []string{}}
	for _, i := range v.Interfaces {
		// Le port de gestion hors bande n'est pas un port du plan de
		// brassage.
		if c, ok := connecteur(i.Type); ok && !i.Mgmt && len(x.Ports) < PortsMax {
			x.Ports = append(x.Ports, c)
		}
	}
	return x, nil
}

// refValide : « Marque/fichier », sans remontée de dossier.
func refValide(ref string) (marque, fichier string, ok bool) {
	marque, fichier, ok = strings.Cut(ref, "/")
	if !ok || marque == "" || fichier == "" || strings.ContainsAny(fichier, `/\`) || marque == "." || marque == ".." || fichier == "." || fichier == ".." {
		return "", "", false
	}
	return marque, fichier, true
}

// Lire rend la définition gardée d'un modèle déjà choisi.
func Lire(ctx context.Context, d *app.Deps, ref string) (Definition, error) {
	x := Definition{Ref: ref}
	var ports string
	err := d.DB.QueryRowContext(ctx, `SELECT marque, modele, reference, hauteur_u, ports,
		(SELECT COUNT(*) FROM modeles_images WHERE ref = d.ref AND face = 'avant'),
		(SELECT COUNT(*) FROM modeles_images WHERE ref = d.ref AND face = 'arriere')
		FROM modeles_definitions d WHERE ref = ?`, ref).Scan(&x.Marque, &x.Modele, &x.Reference, &x.HauteurU, &ports, &x.Avant, &x.Arriere)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrIntrouvable
	}
	if err != nil {
		return x, err
	}
	return x, json.Unmarshal([]byte(ports), &x.Ports)
}

// Choisir rend la définition du modèle ref, lue dans la bibliothèque et
// gardée avec ses images si elle ne l'était pas encore.
func Choisir(ctx context.Context, d *app.Deps, ref string) (Definition, error) {
	if x, err := Lire(ctx, d, ref); err == nil {
		return x, nil
	}
	marque, fichier, ok := refValide(ref)
	if !ok {
		return Definition{}, ErrIntrouvable
	}
	b, _, err := lire(ctx, Brut+chemin("device-types", marque, fichier+".yaml"), tailleDef)
	if errors.Is(err, ErrIntrouvable) {
		b, _, err = lire(ctx, Brut+chemin("device-types", marque, fichier+".yml"), tailleDef)
	}
	if err != nil {
		return Definition{}, err
	}
	x, err := analyser(ref, b)
	if err != nil {
		return x, err
	}
	var v struct {
		Slug  string `yaml:"slug"`
		Front bool   `yaml:"front_image"`
		Rear  bool   `yaml:"rear_image"`
	}
	yaml.Unmarshal(b, &v)
	ports, err := json.Marshal(x.Ports)
	if err != nil {
		return x, err
	}
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO modeles_definitions (ref, marque, modele, reference, hauteur_u, ports, recu_le) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (ref) DO NOTHING`, ref, x.Marque, x.Modele, x.Reference, x.HauteurU, string(ports), time.Now().Unix()); err != nil {
		return x, err
	}
	// Les images : au mieux, une fiche se crée sans elles.
	for _, f := range []struct {
		face, nom string
		voulue    bool
	}{{"avant", "front", v.Front}, {"arriere", "rear", v.Rear}} {
		if !f.voulue || v.Slug == "" {
			continue
		}
		for _, ext := range []string{"png", "jpg", "jpeg"} {
			img, _, err := lire(ctx, Brut+chemin("elevation-images", marque, v.Slug+"."+f.nom+"."+ext), tailleImage)
			if err != nil {
				continue
			}
			mime := http.DetectContentType(img)
			if mime != "image/png" && mime != "image/jpeg" {
				break
			}
			if _, err := d.DB.ExecContext(ctx, `INSERT INTO modeles_images (ref, face, mime, contenu) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, ref, f.face, mime, img); err != nil {
				return x, err
			}
			break
		}
	}
	return Lire(ctx, d, ref)
}

// Image rend l'image gardée d'une face d'un modèle choisi.
func Image(ctx context.Context, d *app.Deps, ref, face string) (mime string, contenu []byte, err error) {
	err = d.DB.QueryRowContext(ctx, `SELECT mime, contenu FROM modeles_images WHERE ref = ? AND face = ?`, ref, face).Scan(&mime, &contenu)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrIntrouvable
	}
	return mime, contenu, err
}
