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

// Purge of the executions' work folders (DossierExecutions), as root:
// "relais-agent executions purger <id>" at the end of each execution
// (ExecStopPost of relais-script@.service), "relais-agent executions
// purger" at startup and every hour (relais-executions-purge.timer) for
// the orphans. Nothing from this folder is reported to the hub:
// relais_deposer copies the file into the agent's state before
// returning, output and steps go through the socket; the local history is
// in the agent's state. The folder therefore goes as soon as it ends,
// with whatever the script read or wrote there (configurations, password
// hashes, SNMP communities).

// AgeMaxExecution: beyond it, the folder of an execution without an
// active unit (agent or box cut midway, execution from before the purge)
// is purged. An execution lasts 4 h at most (RuntimeMaxSec).
const AgeMaxExecution = 24 * time.Hour

// proprietaireExecutions: expected owner of DossierExecutions (root,
// postinst); variable for the tests.
var proprietaireExecutions = 0

// PurgerExecution removes the work folder of execution id in dossier;
// already absent, nothing. Neither a folder through a link, nor a link
// followed.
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
	// Run by ExecStopPost, the purge runs in the unit's mount namespace,
	// where the folder is a mount point (ReadWritePaths): it is emptied,
	// then, once empty, removed by the timer.
	if err := vider(dfd, id, st.Dev); err != nil {
		return err
	}
	err = unix.Unlinkat(dfd, id, unix.AT_REMOVEDIR)
	if errors.Is(err, unix.EBUSY) {
		return nil
	}
	return ignorerAbsent(err, id)
}

// PurgerOrphelins removes the execution folders of dossier unchanged
// since AgeMaxExecution whose unit is not active.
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
		// Clock adjusted afterwards (box without RTC): an execution in progress
		// would look old; its active unit protects it.
		if active(id) {
			continue
		}
		if maintenant.Sub(time.Unix(st.Mtim.Unix())) < AgeMaxExecution {
			// Emptied at the end of its execution (PurgerExecution): removed right
			// away; full, it waits for AgeMaxExecution.
			unix.Unlinkat(dfd, id, unix.AT_REMOVEDIR)
			continue
		}
		if err := retirer(dfd, id, st.Dev); err != nil {
			erreurs = append(erreurs, err)
		}
	}
	return errors.Join(erreurs...)
}

// uniteActive says whether the unit of execution id is not stopped
// (starting, running or stopping); when in doubt, yes.
func uniteActive(id string) bool {
	for _, gabarit := range []string{uniteScript, uniteScriptReseau} {
		b, err := exec.Command("systemctl", "show", "-P", "ActiveState", fmt.Sprintf(gabarit, id)).Output()
		if e := strings.TrimSpace(string(b)); err != nil || (e != "inactive" && e != "failed") {
			return true
		}
	}
	return false
}

// ouvrirExecutions opens dossier without traversing any link and checks
// that it is a folder of proprietaireExecutions.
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

// retirer removes nom from dfd and everything it contains, through
// descriptors, without following a link or changing file system.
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

// vider removes everything folder nom of dfd contains (retirer).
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

// lireNoms returns the entries of folder fd, without closing it.
func lireNoms(fd int) ([]string, error) {
	d, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(d), "")
	defer f.Close()
	return f.Readdirnames(-1)
}
