package scripts

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Purge des dossiers de travail des exécutions (DossierExecutions), en
// root : « relais-agent executions purger <id> » à la fin de chaque
// exécution (ExecStopPost de relais-script@.service), « relais-agent
// executions purger » au démarrage et toutes les heures
// (relais-executions-purge.timer) pour les orphelins. Rien de ce dossier
// ne remonte au hub : relais_deposer copie le fichier dans l'état de
// l'agent avant de rendre la main, sortie et étapes passent par la
// socket ; l'historique local est dans l'état de l'agent. Le dossier part
// donc dès la fin, avec ce que le script y a lu ou écrit (configurations,
// empreintes de mots de passe, communautés SNMP).

// AgeMaxExecution : au-delà, le dossier d'une exécution sans unité active
// (agent ou boîtier coupé en cours de route, exécution d'avant la purge)
// est purgé. Une exécution dure 4 h au plus (RuntimeMaxSec).
const AgeMaxExecution = 24 * time.Hour

// proprietaireExecutions : propriétaire attendu de DossierExecutions
// (root, postinst) ; variable pour les tests.
var proprietaireExecutions = 0

// PurgerExecution retire le dossier de travail de l'exécution id dans
// dossier ; déjà absent, rien. Ni dossier par un lien, ni lien suivi.
func PurgerExecution(dossier, id string) error {
	if !agentproto.IDExecutionValide(id) {
		return fmt.Errorf("purge : exécution %q invalide", id)
	}
	dfd, err := ouvrirExecutions(dossier)
	if err != nil {
		return err
	}
	defer unix.Close(dfd)
	var st unix.Stat_t
	if err := unix.Fstatat(dfd, id, &st, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return fmt.Errorf("purge de %s : %w", id, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("purge de %s : pas un dossier", id)
	}
	// Lancée par ExecStopPost, la purge tourne dans l'espace de montage
	// de l'unité, où le dossier est un point de montage (ReadWritePaths) :
	// il est vidé, puis, vide, retiré par la minuterie.
	if err := vider(dfd, id, st.Dev); err != nil {
		return err
	}
	err = unix.Unlinkat(dfd, id, unix.AT_REMOVEDIR)
	if errors.Is(err, unix.EBUSY) {
		return nil
	}
	return ignorerAbsent(err, id)
}

// PurgerOrphelins retire les dossiers d'exécution de dossier inchangés
// depuis AgeMaxExecution dont l'unité n'est pas active.
func PurgerOrphelins(dossier string) error {
	return purgerOrphelins(dossier, time.Now(), uniteActive)
}

func purgerOrphelins(dossier string, maintenant time.Time, active func(id string) bool) error {
	dfd, err := ouvrirExecutions(dossier)
	if err != nil {
		return err
	}
	defer unix.Close(dfd)
	noms, err := lireNoms(dfd)
	if err != nil {
		return err
	}
	var erreurs []error
	for _, id := range noms {
		var st unix.Stat_t
		if !agentproto.IDExecutionValide(id) || unix.Fstatat(dfd, id, &st, unix.AT_SYMLINK_NOFOLLOW) != nil ||
			st.Mode&unix.S_IFMT != unix.S_IFDIR {
			continue
		}
		// Horloge recalée après coup (boîtier sans RTC) : une exécution
		// en cours paraîtrait vieille ; son unité active la protège.
		if active(id) {
			continue
		}
		if maintenant.Sub(time.Unix(st.Mtim.Unix())) < AgeMaxExecution {
			// Vidé à la fin de son exécution (PurgerExecution) : retiré
			// tout de suite ; plein, il attend AgeMaxExecution.
			unix.Unlinkat(dfd, id, unix.AT_REMOVEDIR)
			continue
		}
		if err := retirer(dfd, id, st.Dev); err != nil {
			erreurs = append(erreurs, err)
		}
	}
	return errors.Join(erreurs...)
}

// uniteActive dit si l'unité de l'exécution id n'est pas arrêtée (en
// démarrage, en cours ou en arrêt) ; dans le doute, oui.
func uniteActive(id string) bool {
	for _, gabarit := range []string{uniteScript, uniteScriptReseau} {
		b, err := exec.Command("systemctl", "show", "-P", "ActiveState", fmt.Sprintf(gabarit, id)).Output()
		if e := strings.TrimSpace(string(b)); err != nil || (e != "inactive" && e != "failed") {
			return true
		}
	}
	return false
}

// ouvrirExecutions ouvre dossier sans traverser aucun lien et vérifie
// qu'il est un dossier de proprietaireExecutions.
func ouvrirExecutions(dossier string) (int, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, dossier, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return -1, fmt.Errorf("purge : %s : %w", dossier, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if int(st.Uid) != proprietaireExecutions {
		unix.Close(fd)
		return -1, fmt.Errorf("purge : %s n'est pas à l'uid %d", dossier, proprietaireExecutions)
	}
	return fd, nil
}

// retirer retire nom de dfd et tout ce qu'il contient, par descripteurs,
// sans suivre de lien ni changer de système de fichiers.
func retirer(dfd int, nom string, dev uint64) error {
	var st unix.Stat_t
	if err := unix.Fstatat(dfd, nom, &st, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return fmt.Errorf("purge de %s : %w", nom, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return ignorerAbsent(unix.Unlinkat(dfd, nom, 0), nom)
	}
	if st.Dev != dev {
		return fmt.Errorf("purge de %s : autre système de fichiers", nom)
	}
	if err := vider(dfd, nom, dev); err != nil {
		return err
	}
	return ignorerAbsent(unix.Unlinkat(dfd, nom, unix.AT_REMOVEDIR), nom)
}

// vider retire tout ce que contient le dossier nom de dfd (retirer).
func vider(dfd int, nom string, dev uint64) error {
	fd, err := unix.Openat(dfd, nom, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return ignorerAbsent(err, nom)
	}
	defer unix.Close(fd)
	noms, err := lireNoms(fd)
	if err != nil {
		return fmt.Errorf("purge de %s : %w", nom, err)
	}
	for _, n := range noms {
		if err := retirer(fd, n, dev); err != nil {
			return err
		}
	}
	return nil
}

func ignorerAbsent(err error, nom string) error {
	if err == nil || errors.Is(err, unix.ENOENT) {
		return nil
	}
	return fmt.Errorf("purge de %s : %w", nom, err)
}

// lireNoms rend les entrées du dossier fd, sans le fermer.
func lireNoms(fd int) ([]string, error) {
	d, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(d), "")
	defer f.Close()
	return f.Readdirnames(-1)
}
