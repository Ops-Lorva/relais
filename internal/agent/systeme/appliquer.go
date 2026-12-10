package systeme

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// enTete opens each file written by the helper (except /etc/timezone): a
// file that carries it is never kept as .avant-relais.
const enTete = "# Relais : écrit par l'aide système de l'agent, selon les réglages du hub.\n"

// delaiApplication bounds all the commands of a request.
const delaiApplication = 2 * time.Minute

// Appliquer rereads dossier/systeme/demande.json, validates it entirely,
// generates the files under racine ("/" in production, a test folder
// otherwise), applies them through x and writes the result (same owner as
// the systeme/ folder, readable by the agent). A refused request writes
// nothing under racine and starts nothing. The returned error only
// concerns the writing of the result.
func Appliquer(dossier string, x Executeur, racine string) (Resultat, error) {
	dfd, err := ouvrirDossier(dossier)
	if err != nil {
		return Resultat{Erreur: err.Error(), Quand: time.Now().Unix()}, err
	}
	defer unix.Close(dfd)
	var r Resultat
	d, err := lireDemande(dfd)
	if err == nil {
		r.Version = d.Version
		var v validee
		if v, err = valider(d, racine); err == nil {
			ctx, annuler := context.WithTimeout(context.Background(), delaiApplication)
			err = appliquer(ctx, x, racine, v)
			annuler()
		}
	}
	switch {
	case errors.Is(err, errNTPAbsent):
		r.OK, r.Erreur = true, ErreurNTPAbsent
	case err != nil:
		r.Erreur = err.Error()
	default:
		r.OK = true
	}
	r.Quand = time.Now().Unix()
	return r, ecrireResultat(dfd, r)
}

// appliquer chains the steps; an error stops the rest, except
// errNTPAbsent, non-blocking, returned at the end.
func appliquer(ctx context.Context, x Executeur, racine string, v validee) error {
	var avertissement error
	for _, etape := range []func(context.Context, Executeur, string, validee) error{
		appliquerParefeu, appliquerSSH, appliquerTemps,
	} {
		if err := etape(ctx, x, racine, v); errors.Is(err, errNTPAbsent) {
			avertissement = err
		} else if err != nil {
			return err
		}
	}
	return avertissement
}

// ecrireResultat writes resultat.json in the open folder: temporary file
// created without following a link, given to the folder's owner before
// being renamed.
func ecrireResultat(dfd int, r Resultat) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	var sd unix.Stat_t
	if err := unix.Fstat(dfd, &sd); err != nil {
		return err
	}
	nom := filepath.Base(FichierResultat)
	tmp := "." + nom + "." + strconv.FormatInt(time.Now().UnixNano(), 36)
	fd, err := unix.Openat(dfd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("résultat : %w", err)
	}
	f := os.NewFile(uintptr(fd), tmp)
	if err := f.Chown(int(sd.Uid), int(sd.Gid)); err != nil && !errors.Is(err, os.ErrPermission) {
		f.Close()
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		unix.Unlinkat(dfd, tmp, 0)
		return fmt.Errorf("résultat : %w", err)
	}
	return unix.Renameat(dfd, tmp, dfd, nom)
}

// lire returns the current content of rel, and whether it exists.
func lire(racine, rel string) ([]byte, bool, error) {
	b, err := os.ReadFile(filepath.Join(racine, rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return b, err == nil, err
}

// poser writes contenu into rel if it differs (content or permissions):
// temporary file alongside, then renamed. The old file, if it does not
// come from Relais, is kept as .avant-relais on the first pass.
func poser(racine, rel string, contenu []byte, mode os.FileMode) (chemin string, change bool, err error) {
	chemin = filepath.Join(racine, rel)
	if identique(chemin, contenu, mode) {
		return chemin, false, nil
	}
	if err := os.MkdirAll(filepath.Dir(chemin), 0o755); err != nil {
		return chemin, false, err
	}
	if err := garderAvant(chemin); err != nil {
		return chemin, false, err
	}
	tmp, err := temporaire(chemin, contenu, mode)
	if err != nil {
		return chemin, false, err
	}
	if err := os.Rename(tmp, chemin); err != nil {
		os.Remove(tmp) // our own temporary file, never anything else
		return chemin, false, err
	}
	return chemin, true, nil
}

// identique says whether chemin is a regular file with this mode and
// this content.
func identique(chemin string, contenu []byte, mode os.FileMode) bool {
	info, err := os.Lstat(chemin)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != mode {
		return false
	}
	actuel, err := os.ReadFile(chemin)
	return err == nil && bytes.Equal(actuel, contenu)
}

// temporaire writes contenu into a new file next to chemin (same file
// system, for an atomic rename) and returns its name.
func temporaire(chemin string, contenu []byte, mode os.FileMode) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(chemin), "."+filepath.Base(chemin)+".*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	err = f.Chmod(mode)
	if err == nil {
		_, err = f.Write(contenu)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(tmp) // our own temporary file, never anything else
		return "", err
	}
	return tmp, nil
}

// garderAvant copies chemin to chemin.avant-relais if it exists, is not
// already kept and was not written by Relais. A link stays a link.
func garderAvant(chemin string) error {
	info, err := os.Lstat(chemin)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	avant := chemin + ".avant-relais"
	if _, err := os.Lstat(avant); err == nil {
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		cible, err := os.Readlink(chemin)
		if err != nil {
			return err
		}
		return os.Symlink(cible, avant)
	}
	b, err := os.ReadFile(chemin)
	if err != nil {
		return err
	}
	if bytes.HasPrefix(b, []byte(enTete)) {
		return nil
	}
	return os.WriteFile(avant, b, info.Mode().Perm())
}
