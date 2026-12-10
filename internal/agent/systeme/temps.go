package systeme

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	fichierLocaltime = "etc/localtime"
	fichierTimezone  = "etc/timezone"
	fichierTimesyncd = "etc/systemd/timesyncd.conf.d/relais.conf"
)

// ErreurNTPAbsent is reported to the hub when systemd-timesyncd is not
// installed: the other settings are applied, the result stays OK.
const ErreurNTPAbsent = "NTP : service absent"

// errNTPAbsent: NTP step skipped, non-blocking (see appliquer).
var errNTPAbsent = errors.New(ErreurNTPAbsent)

// Locations of the systemd-timesyncd unit, relative to the root.
var unitesTimesyncd = []string{
	"etc/systemd/system/systemd-timesyncd.service",
	"usr/lib/systemd/system/systemd-timesyncd.service",
	"lib/systemd/system/systemd-timesyncd.service",
}

// contenuTimesyncd: without a server, Debian's (no NTP= line).
func contenuTimesyncd(ntp []string) string {
	s := enTete + "[Time]\n"
	if len(ntp) > 0 {
		s += "NTP=" + strings.Join(ntp, " ") + "\n"
	}
	return s
}

// appliquerTemps sets the time zone (link /etc/localtime, /etc/timezone)
// and the NTP servers; timesyncd is only restarted if its servers change.
// Without timesyncd installed, the file is set (it will serve when it is
// installed) and errNTPAbsent is returned at each pass.
func appliquerTemps(ctx context.Context, x Executeur, racine string, v validee) error {
	if err := poserFuseau(ctx, x, racine, v.Fuseau); err != nil {
		return err
	}
	if _, _, err := poser(racine, fichierTimezone, []byte(v.Fuseau+"\n"), 0o644); err != nil {
		return err
	}
	_, change, err := poser(racine, fichierTimesyncd, []byte(contenuTimesyncd(v.NTP)), 0o644)
	if err != nil {
		return err
	}
	if !timesyncdInstalle(racine) {
		return errNTPAbsent
	}
	if !change {
		return nil
	}
	if _, err := x.Lancer(ctx, "systemctl", "restart", "systemd-timesyncd"); err != nil {
		return fmt.Errorf("redémarrage de timesyncd : %w", err)
	}
	return nil
}

// timesyncdInstalle says whether the systemd-timesyncd unit exists under
// racine.
func timesyncdInstalle(racine string) bool {
	for _, rel := range unitesTimesyncd {
		if _, err := os.Stat(filepath.Join(racine, rel)); err == nil {
			return true
		}
	}
	return false
}

// poserFuseau goes through timedatectl set-timezone, which notifies
// timedated (otherwise it shows the old time zone until it stops);
// timedatectl missing or failing, the /etc/localtime link is set
// directly. The old link is kept beforehand.
func poserFuseau(ctx context.Context, x Executeur, racine, fuseau string) error {
	cible := "/usr/share/zoneinfo/" + fuseau
	chemin := filepath.Join(racine, fichierLocaltime)
	if pointeVers(chemin, cible) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(chemin), 0o755); err != nil {
		return err
	}
	if err := garderAvant(chemin); err != nil {
		return err
	}
	if _, err := x.Lancer(ctx, "timedatectl", "set-timezone", fuseau); err == nil && pointeVers(chemin, cible) {
		return nil
	}
	return lier(racine, fichierLocaltime, cible)
}

// pointeVers says whether link chemin points to cible, absolute; a
// relative link (set by timedated) is read from /etc.
func pointeVers(chemin, cible string) bool {
	actuelle, err := os.Readlink(chemin)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(actuelle) {
		actuelle = filepath.Join("/", filepath.Dir(fichierLocaltime), actuelle)
	}
	return filepath.Clean(actuelle) == cible
}

// lier makes rel a link to cible, through a temporary link renamed.
func lier(racine, rel, cible string) error {
	chemin := filepath.Join(racine, rel)
	if actuelle, err := os.Readlink(chemin); err == nil && actuelle == cible {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(chemin), 0o755); err != nil {
		return err
	}
	if err := garderAvant(chemin); err != nil {
		return err
	}
	tmp := chemin + ".relais-tmp"
	os.Rename(tmp, tmp+".ancien") // leftover from an interrupted pass, set aside
	if err := os.Symlink(cible, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, chemin)
}
