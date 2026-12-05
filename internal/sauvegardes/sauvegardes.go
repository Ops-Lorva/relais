// Package sauvegardes sauvegarde et restaure le hub, sur le modèle du hub
// LanProbe : une archive ZIP complète et autonome par sauvegarde, dans le
// dossier RELAIS_BACKUP_DIR, planifiée (rythme, heure, jour ou expression
// cron, planif.go), téléchargeable,
// scellable par mot de passe (AES-256) et restaurable par la ligne de
// commande.
//
// Une archive contient :
//
//	manifest.json  marqueur, format, version du hub, migrations, date,
//	               empreinte de la clé maîtresse, chemin, taille et
//	               SHA-256 de chaque entrée
//	relais.db      copie cohérente à chaud (VACUUM INTO), jamais une copie
//	               du fichier
//	data/…         l'arbre de RELAIS_DATA_DIR, fichiers chiffrés tels quels
//
// La clé maîtresse n'y est jamais : sans elle, ni la base ni les fichiers
// ne se déchiffrent. L'empreinte du manifeste identifie la clé sans rien
// en révéler, et la restauration refuse une archive faite avec une autre.
//
// Les extractions des sources (sources/extraits, sources/travail) ne sont
// pas sauvegardées : ce sont des copies de travail des dépôts, une par
// révision et sans limite, qu'une synchronisation refait. Les éléments
// retenus des sources (sources/<id>/, et leurs lignes en base) et les
// copies faites dans la bibliothèque, eux, le sont.
package sauvegardes

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Marqueur distingue une archive Relais d'un ZIP quelconque.
const Marqueur = "relais-hub-backup"

// FormatVersion est la version de la disposition de l'archive, distincte
// de la version du hub et du schéma.
const FormatVersion = 1

// Valeur par défaut de la rétention : sept archives gardées (la
// planification par défaut est PlanifDefaut).
const GarderDefaut = 7 // archives ; 0 = tout garder

// Clés de la table reglages. sauvegarde_intervalle_h (0.6, en heures) est
// gardé : lu seulement si sauvegarde_planif manque (migration 750).
const (
	cleIntervalle = "sauvegarde_intervalle_h"
	clePlanif     = "sauvegarde_planif"
	cleGarder     = "sauvegarde_garder"
	cleFuseau     = "fuseau"
)

const (
	prefixeArchive = "relais_backup_v"
	extension      = ".zip"
	suffixeEchec   = ".incomplet"
	formatDate     = "2006.01.02_15.04.05"
	// fichierVerrou, dans le dossier de sauvegarde, garantit une seule
	// sauvegarde à la fois (planificateur, bouton, ligne de commande).
	fichierVerrou = ".verrou"
	// prefixeAvant nomme, dans le dossier de données, l'état mis de côté
	// par une restauration.
	prefixeAvant = "avant-restauration-"
)

var (
	// ErrEnCours : une sauvegarde est déjà en cours.
	ErrEnCours = errors.New("une sauvegarde est déjà en cours")
)

// Archive est une archive du dossier de sauvegarde.
type Archive struct {
	Nom        string
	Taille     int64
	CreeLe     time.Time
	VersionHub string
}

// Acteur est l'auteur d'une sauvegarde, inscrit au journal.
type Acteur struct {
	ID  *int64
	Nom string
}

var (
	// Systeme signe les sauvegardes planifiées.
	Systeme = Acteur{Nom: "système"}
	// LigneDeCommande signe les sauvegardes et restaurations de la CLI.
	LigneDeCommande = Acteur{Nom: "ligne de commande"}
)

// ActeurDe rend l'acteur d'un utilisateur connecté.
func ActeurDe(u *app.Utilisateur) Acteur {
	if u == nil {
		return Systeme
	}
	return Acteur{ID: &u.ID, Nom: u.Nom}
}

func (a Acteur) ecrire(ctx context.Context, d *app.Deps, action, detail string) {
	if err := journal.Ecrire(ctx, d.DB, a.ID, a.Nom, nil, action, detail); err != nil {
		log.Printf("sauvegardes: journal : %v", err)
	}
}

// nomArchive rend relais_backup_v<version>_<AAAA.MM.JJ_HH.MM.SS>.zip, en
// UTC. La version ne garde ni « _ » ni séparateur de chemin.
func nomArchive(version string, quand time.Time) string {
	v := strings.Map(func(r rune) rune {
		if r == '_' || r == '/' || r == '\\' || r < ' ' {
			return '-'
		}
		return r
	}, version)
	if v == "" {
		v = "dev"
	}
	return prefixeArchive + v + "_" + quand.UTC().Format(formatDate) + extension
}

// lireNom rend la version et la date lues dans un nom d'archive ; faux
// pour tout autre nom.
func lireNom(nom string) (version string, quand time.Time, ok bool) {
	reste, ok := strings.CutPrefix(nom, prefixeArchive)
	if !ok {
		return "", time.Time{}, false
	}
	if reste, ok = strings.CutSuffix(reste, extension); !ok {
		return "", time.Time{}, false
	}
	i := strings.LastIndex(reste, "_")
	if i <= 0 {
		return "", time.Time{}, false
	}
	j := strings.LastIndex(reste[:i], "_")
	if j <= 0 {
		return "", time.Time{}, false
	}
	quand, err := time.ParseInLocation(formatDate, reste[j+1:], time.UTC)
	if err != nil {
		return "", time.Time{}, false
	}
	return reste[:j], quand, true
}

// Lister rend les archives du dossier, la plus récente d'abord, reconnues
// par leur nom seul ; un dossier absent ne contient rien.
func Lister(dossier string) ([]Archive, error) {
	entrees, err := os.ReadDir(dossier)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l []Archive
	for _, e := range entrees {
		version, quand, ok := lireNom(e.Name())
		if !ok || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		l = append(l, Archive{Nom: e.Name(), Taille: info.Size(), CreeLe: quand, VersionHub: version})
	}
	slices.SortFunc(l, func(a, b Archive) int {
		if c := b.CreeLe.Compare(a.CreeLe); c != 0 {
			return c
		}
		return strings.Compare(b.Nom, a.Nom)
	})
	return l, nil
}

// Chemin rend le chemin de l'archive nommée nom, seulement si nom est
// celui d'une archive listée par Lister : jamais un chemin reçu tel quel.
func Chemin(dossier, nom string) (Archive, string, bool) {
	l, err := Lister(dossier)
	if err != nil {
		return Archive{}, "", false
	}
	for _, a := range l {
		if a.Nom == nom {
			return a, filepath.Join(dossier, a.Nom), true
		}
	}
	return Archive{}, "", false
}

// retenir ne garde que les garder archives les plus récentes du dossier et
// rend les noms retirés. Seuls des fichiers au nom d'archive sont touchés,
// jamais un .zip.incomplet ni un fichier au nom inconnu ; garder <= 0 ne
// retire rien.
func retenir(dossier string, garder int) ([]string, error) {
	if garder <= 0 {
		return nil, nil
	}
	l, err := Lister(dossier)
	if err != nil {
		return nil, err
	}
	var retires []string
	for _, a := range l[min(garder, len(l)):] {
		// Seule suppression du hub, voulue : la rotation des archives.
		if err := os.Remove(filepath.Join(dossier, a.Nom)); err != nil {
			log.Printf("sauvegardes: archive %s non retirée : %v", a.Nom, err)
			continue
		}
		retires = append(retires, a.Nom)
	}
	return retires, nil
}

// Reglages sont les réglages des sauvegardes.
type Reglages struct {
	Planif Planif
	Garder int // 0 = tout garder
}

// LireReglages rend les réglages, valeurs par défaut pour ceux qui manquent
// ou sont illisibles ; sans planification, l'intervalle de la 0.6 traduit.
func LireReglages(ctx context.Context, d *app.Deps) (Reglages, error) {
	r := Reglages{Planif: PlanifDefaut, Garder: GarderDefaut}
	rows, err := d.DB.QueryContext(ctx, `SELECT cle, valeur FROM reglages WHERE cle IN (?, ?, ?)`, cleIntervalle, clePlanif, cleGarder)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	valeurs := map[string][]byte{}
	for rows.Next() {
		var cle string
		var valeur []byte
		if err := rows.Scan(&cle, &valeur); err != nil {
			return r, err
		}
		valeurs[cle] = valeur
	}
	if err := rows.Err(); err != nil {
		return r, err
	}
	if n, err := strconv.Atoi(string(valeurs[cleGarder])); err == nil && n >= 0 {
		r.Garder = n
	}
	var p Planif
	if v, ok := valeurs[clePlanif]; ok {
		if json.Unmarshal(v, &p) == nil && p.Valider() == nil {
			r.Planif = p.nettoyer()
		}
	} else if n, err := strconv.Atoi(string(valeurs[cleIntervalle])); err == nil && n >= 0 {
		r.Planif = planifDepuisIntervalle(n)
	}
	return r, nil
}

// Bornes des réglages.
const maxGarder = 1000

// ErrReglages : réglages hors bornes.
var ErrReglages = errors.New("réglages de sauvegarde invalides")

// EcrireReglages enregistre les réglages, hors de la version des réglages
// des boîtiers, et l'inscrit au journal. L'intervalle de la 0.6 n'est plus
// écrit.
func EcrireReglages(ctx context.Context, d *app.Deps, u *app.Utilisateur, r Reglages) error {
	r.Planif = r.Planif.nettoyer()
	if r.Garder < 0 || r.Garder > maxGarder || r.Planif.Valider() != nil {
		return ErrReglages
	}
	planif, err := json.Marshal(r.Planif)
	if err != nil {
		return err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for cle, v := range map[string]string{clePlanif: string(planif), cleGarder: strconv.Itoa(r.Garder)} {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 0)
			 ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur, chiffre = 0`,
			cle, v); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	ActeurDe(u).ecrire(ctx, d, "journal.backup_settings", fmt.Sprintf("%s · %d", r.Planif.texte(), r.Garder))
	return nil
}

// texte décrit la planification pour le journal : « jour 03:00 »,
// « semaine 1 22:15 », « cron 30 2 * * 1-5 ».
func (p Planif) texte() string {
	l := []string{p.Rythme}
	if p.Rythme == RythmeSemaine {
		l = append(l, strconv.Itoa(p.Jour))
	}
	for _, x := range []string{p.Heure, p.Cron} {
		if x != "" {
			l = append(l, x)
		}
	}
	return strings.Join(l, " ")
}

// Fuseau rend le fuseau réglé (reglages.fuseau), celui des planifications ;
// UTC à défaut ou s'il est illisible.
func Fuseau(ctx context.Context, d *app.Deps) *time.Location {
	v, chiffre, err := store.LireReglage(ctx, d.DB, cleFuseau)
	if err != nil || chiffre || len(v) == 0 {
		return time.UTC
	}
	loc, err := time.LoadLocation(string(v))
	if err != nil {
		return time.UTC
	}
	return loc
}

// EmpreinteCle identifie la clé maîtresse sans rien en révéler :
// HMAC-SHA256(clé dérivée « sauvegarde-id », "relais"), 16 octets en hex.
func EmpreinteCle(cles *chiffrement.Trousseau) string {
	m := hmac.New(sha256.New, cles.Deriver("sauvegarde-id"))
	m.Write([]byte("relais"))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// verrouiller prend un verrou exclusif (flock) sur chemin, sans attendre ;
// ErrEnCours s'il est déjà pris.
func verrouiller(chemin string) (liberer func(), err error) {
	f, err := os.OpenFile(chemin, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrEnCours
		}
		return nil, err
	}
	return func() {
		unix.Flock(int(f.Fd()), unix.LOCK_UN)
		f.Close()
	}, nil
}
