// Package sauvegardes backs up and restores the hub, on the model of the
// LanProbe hub: one complete, self-contained ZIP archive per backup, in
// the RELAIS_BACKUP_DIR folder, scheduled (rhythm, hour, day or cron
// expression, planif.go), downloadable,
// sealable by password (AES-256) and restorable from the command
// line.
//
// An archive contains:
//
//	manifest.json  marker, format, hub version, migrations, date,
//	               master key fingerprint, path, size and
//	               SHA-256 of each entry
//	relais.db      consistent hot copy (VACUUM INTO), never a copy
//	               of the file
//	data/…         the RELAIS_DATA_DIR tree, encrypted files as they are
//
// The master key is never in it: without it, neither the database nor the
// files can be decrypted. The manifest's fingerprint identifies the key
// without revealing anything of it, and the restore refuses an archive
// made with another.
//
// The extractions of the sources (sources/extraits, sources/travail) are
// not backed up: they are working copies of the repositories, one per
// revision and without limit, that a synchronisation redoes. The retained
// elements of the sources (sources/<id>/, and their rows in the database)
// and the copies made in the library are.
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
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Marqueur distinguishes a Relais archive from any ZIP.
const Marqueur = "relais-hub-backup"

// FormatVersion is the version of the archive's layout, distinct from the
// version of the hub and of the schema.
const FormatVersion = 1

// Default value of the retention: seven archives kept (the default
// schedule is PlanifDefaut).
const GarderDefaut = 7 // archives; 0 = keep everything

// Keys of the reglages table. sauvegarde_intervalle_h (0.6, in hours) is
// kept: read only if sauvegarde_planif is missing (migration 750).
const (
	cleIntervalle = "sauvegarde_intervalle_h"
	clePlanif     = "sauvegarde_planif"
	cleGarder     = "sauvegarde_garder"
)

const (
	prefixeArchive = "relais_backup_v"
	extension      = ".zip"
	suffixeEchec   = ".incomplet"
	formatDate     = "2006.01.02_15.04.05"
	// fichierVerrou, in the backup folder, guarantees a single backup at a
	// time (scheduler, button, command line).
	fichierVerrou = ".verrou"
	// prefixeAvant names, in the data folder, the state set aside by a
	// restore.
	prefixeAvant = "avant-restauration-"
)

var (
	// ErrEnCours: a backup is already in progress.
	ErrEnCours = errors.New("une sauvegarde est déjà en cours")
)

// Archive is an archive of the backup folder.
type Archive struct {
	Nom        string
	Taille     int64
	CreeLe     time.Time
	VersionHub string
}

// Acteur is the author of a backup, recorded in the log.
type Acteur struct {
	ID  *int64
	Nom string
}

var (
	// Systeme signs the scheduled backups.
	Systeme = Acteur{Nom: "système"}
	// LigneDeCommande signs the CLI's backups and restores.
	LigneDeCommande = Acteur{Nom: "ligne de commande"}
)

// ActeurDe returns the actor of a logged-in user.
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

// nomArchive returns relais_backup_v<version>_<AAAA.MM.JJ_HH.MM.SS>.zip,
// in UTC. The version keeps neither "_" nor a path separator.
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

// lireNom returns the version and the date read in an archive name; false
// for any other name.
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

// Lister returns the folder's archives, the most recent first, recognised
// by their name alone; an absent folder contains nothing.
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

// Chemin returns the path of the archive named nom, only if nom is that of
// an archive listed by Lister: never a path received as is.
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

// retenir keeps only the garder most recent archives of the folder and
// returns the removed names. Only files with an archive name are touched,
// never a .zip.incomplet nor a file with an unknown name; garder <= 0
// removes nothing.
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
		// The hub's only deletion, intended: the archive rotation.
		if err := os.Remove(filepath.Join(dossier, a.Nom)); err != nil {
			log.Printf("sauvegardes: archive %s non retirée : %v", a.Nom, err)
			continue
		}
		retires = append(retires, a.Nom)
	}
	return retires, nil
}

// Reglages are the backup settings.
type Reglages struct {
	Planif Planif
	Garder int // 0 = keep everything
}

// LireReglages returns the settings, default values for those missing or
// unreadable; without a schedule, the 0.6 interval translated.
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

// Bounds of the settings.
const maxGarder = 1000

// ErrReglages: settings out of bounds.
var ErrReglages = errors.New("réglages de sauvegarde invalides")

// EcrireReglages records the settings, outside the boxes' settings
// version, and writes it to the log. The 0.6 interval is no longer
// written.
func EcrireReglages(ctx context.Context, d *app.Deps, u *app.Utilisateur, r Reglages) error {
	r.Planif = r.Planif.nettoyer()
	if r.Garder < 0 || r.Garder > maxGarder || r.Planif.Valider() != nil {
		return ErrReglages
	}
	planif, err := json.Marshal(r.Planif)
	if err != nil {
		return err
	}
	avant, err := LireReglages(ctx, d)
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
	a := ActeurDe(u)
	a.ecrire(ctx, d, "journal.backup_settings", fmt.Sprintf("%s · %d", r.Planif.texte(), r.Garder))
	// Fewer archives kept (0 keeps them all): the admins are told.
	if r.Garder > 0 && (avant.Garder == 0 || r.Garder < avant.Garder) {
		d.Evenements.Publier(evenements.Evenement{Type: evenements.HubSauvegardeRetention, Quand: time.Now(), ActeurID: a.ID, Acteur: a.Nom,
			Detail: map[string]string{"motif": "baisse", "avant": strconv.Itoa(avant.Garder), "garder": strconv.Itoa(r.Garder)}})
	}
	return nil
}

// texte describes the schedule for the log: "jour 03:00",
// "semaine 1 22:15", "cron 30 2 * * 1-5".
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

// EmpreinteCle identifies the master key without revealing anything of
// it: HMAC-SHA256(derived key "sauvegarde-id", "relais"), 16 bytes in hex.
func EmpreinteCle(cles *chiffrement.Trousseau) string {
	m := hmac.New(sha256.New, cles.Deriver("sauvegarde-id"))
	m.Write([]byte("relais"))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// verrouiller takes an exclusive lock (flock) on chemin, without waiting;
// ErrEnCours if it is already taken.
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
