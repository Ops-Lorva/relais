package systeme

import (
	"context"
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

// contenuTimesyncd : sans serveur, ceux de Debian (pas de ligne NTP=).
func contenuTimesyncd(ntp []string) string {
	s := enTete + "[Time]\n"
	if len(ntp) > 0 {
		s += "NTP=" + strings.Join(ntp, " ") + "\n"
	}
	return s
}

// appliquerTemps pose le fuseau (lien /etc/localtime, /etc/timezone) et les
// serveurs NTP ; timesyncd n'est redémarré que si ses serveurs changent.
func appliquerTemps(ctx context.Context, x Executeur, racine string, v validee) error {
	if err := poserFuseau(ctx, x, racine, v.Fuseau); err != nil {
		return err
	}
	if _, _, err := poser(racine, fichierTimezone, []byte(v.Fuseau+"\n"), 0o644); err != nil {
		return err
	}
	_, change, err := poser(racine, fichierTimesyncd, []byte(contenuTimesyncd(v.NTP)), 0o644)
	if err != nil || !change {
		return err
	}
	if _, err := x.Lancer(ctx, "systemctl", "restart", "systemd-timesyncd"); err != nil {
		return fmt.Errorf("redémarrage de timesyncd : %w", err)
	}
	return nil
}

// poserFuseau passe par timedatectl set-timezone, qui prévient timedated
// (sinon il affiche l'ancien fuseau jusqu'à son arrêt) ; timedatectl absent
// ou en échec, le lien /etc/localtime est posé directement. L'ancien lien
// est gardé avant.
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

// pointeVers dit si le lien chemin vise cible, absolue ; un lien relatif
// (posé par timedated) se lit depuis /etc.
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

// lier fait de rel un lien vers cible, par un lien temporaire renommé.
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
	os.Rename(tmp, tmp+".ancien") // reste d'un passage interrompu, mis de côté
	if err := os.Symlink(cible, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, chemin)
}
