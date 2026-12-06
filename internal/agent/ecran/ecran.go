// Package ecran sert l'écran d'un navigateur du boîtier ouvert sur la page
// d'un équipement du site (flux web) : un serveur X virtuel qui parle RFB
// sur un socket Unix, Chromium en plein écran, et un filtre par lequel
// passent toutes ses requêtes. Il tourne sous le compte relais-web
// (relais-web@.service), qui ne lit pas l'état de l'agent.
package ecran

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Socket est le socket de relais-web.socket (groupe relais).
const Socket = "/run/relais-web/web.sock"

// Demande est la première ligne (JSON) envoyée par l'agent au service.
type Demande struct {
	// URL : page à ouvrir, forme canonique d'agentproto.CibleWeb.
	URL string `json:"url"`
	// Largeur, Hauteur : taille de l'écran en pixels.
	Largeur int `json:"largeur"`
	Hauteur int `json:"hauteur"`
	// Interdits : réseaux que le navigateur ne joint pas (adresses du
	// boîtier, réseaux de ses tunnels), en notation CIDR.
	Interdits []string `json:"interdits,omitempty"`
}

// Reponse est la ligne (JSON) rendue par le service avant le flux RFB.
type Reponse struct {
	// Erreur : vide si l'écran est prêt, sinon une des raisons Raison*.
	Erreur string `json:"erreur,omitempty"`
}

// Raisons de refus, envoyées telles quelles au hub.
const (
	RaisonNavigateurAbsent = "navigateur absent"
	RaisonEcranAbsent      = "écran virtuel absent"
	RaisonCibleRefusee     = "cible refusée"
	RaisonDemarrage        = "écran : démarrage impossible"
)

const (
	delaiDemande = 5 * time.Second
	delaiEcran   = 8 * time.Second
)

// Programmes cherchés dans le PATH, dans l'ordre.
var (
	navigateurs = []string{"chromium", "chromium-browser"}
	serveursX   = []string{"Xtigervnc", "Xvnc"}
)

// trouver rend le chemin du premier programme présent.
func trouver(noms []string) string {
	for _, n := range noms {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

// Disponible dit si le boîtier a de quoi servir un flux web.
func Disponible() bool { return trouver(navigateurs) != "" && trouver(serveursX) != "" }

// LireDemande lit et valide la demande ; l'adresse est revérifiée ici,
// sous le compte du service.
func LireDemande(r *bufio.Reader) (Demande, []netip.Prefix, error) {
	var d Demande
	ligne, err := r.ReadBytes('\n')
	if err != nil {
		return d, nil, err
	}
	if err := json.Unmarshal(ligne, &d); err != nil {
		return d, nil, err
	}
	c, ok := agentproto.CibleWeb(d.URL)
	if !ok || c != d.URL {
		return d, nil, errors.New(RaisonCibleRefusee)
	}
	d.Largeur, d.Hauteur = agentproto.TailleWeb(d.Largeur, d.Hauteur)
	var interdits []netip.Prefix
	for _, s := range d.Interdits {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return d, nil, fmt.Errorf("réseau interdit illisible : %q", s)
		}
		interdits = append(interdits, p.Masked())
	}
	return d, interdits, nil
}

func repondre(conn net.Conn, erreur string) {
	b, _ := json.Marshal(Reponse{Erreur: erreur})
	conn.SetWriteDeadline(time.Now().Add(delaiDemande))
	conn.Write(append(b, '\n'))
	conn.SetWriteDeadline(time.Time{})
}

// Servir sert une connexion de l'agent (relais-agent ecran-web) : lit la
// demande, démarre le filtre, le serveur X et le navigateur dans dossier
// (vide, propre à l'instance, jeté à la fin : aucun profil ne survit),
// répond, puis relaie le flux RFB jusqu'à la fermeture d'un des deux
// bouts. Tout ce qui a été lancé est tué au retour.
func Servir(conn net.Conn, dossier string) error {
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(delaiDemande))
	lecteur := bufio.NewReader(conn)
	d, interdits, err := LireDemande(lecteur)
	conn.SetReadDeadline(time.Time{})
	if err != nil {
		repondre(conn, RaisonCibleRefusee)
		return err
	}
	navigateur, serveurX := trouver(navigateurs), trouver(serveursX)
	switch {
	case navigateur == "":
		repondre(conn, RaisonNavigateurAbsent)
		return errors.New(RaisonNavigateurAbsent)
	case serveurX == "":
		repondre(conn, RaisonEcranAbsent)
		return errors.New(RaisonEcranAbsent)
	}
	// Tout ce qui est lancé est tué avant le retour, par groupe de
	// processus ; systemd tue ensuite ce qui resterait du cgroup.
	var lances []*exec.Cmd
	defer func() {
		for _, c := range lances {
			tuer(c)
		}
	}()

	filtre, err := EcouterFiltre(interdits)
	if err != nil {
		repondre(conn, RaisonDemarrage)
		return err
	}
	defer filtre.Close()

	x, rfb, affichage, err := lancerEcran(serveurX, dossier, d.Largeur, d.Hauteur)
	if x != nil {
		lances = append(lances, x)
	}
	if err != nil {
		repondre(conn, RaisonDemarrage)
		return err
	}
	defer rfb.Close()
	n, err := lancerNavigateur(navigateur, dossier, affichage, filtre.Addr().String(), d)
	if err != nil {
		repondre(conn, RaisonDemarrage)
		return err
	}
	lances = append(lances, n)
	repondre(conn, "")

	fini := make(chan struct{}, 2)
	go func() { io.Copy(rfb, lecteur); fini <- struct{}{} }()
	go func() { io.Copy(conn, rfb); fini <- struct{}{} }()
	<-fini
	return nil
}

// lancerEcran démarre le serveur X virtuel, sans écoute TCP ni
// authentification RFB : le seul accès est le socket Unix de dossier
// (0600), et rend la connexion RFB avec le numéro d'affichage.
func lancerEcran(programme, dossier string, largeur, hauteur int) (*exec.Cmd, net.Conn, string, error) {
	socket := filepath.Join(dossier, "rfb.sock")
	lit, ecrit, err := os.Pipe()
	if err != nil {
		return nil, nil, "", err
	}
	defer lit.Close()
	c := exec.Command(programme,
		"-displayfd", "3",
		"-rfbunixpath", socket, "-rfbunixmode", "0600", "-rfbport", "-1",
		"-SecurityTypes", "None",
		"-geometry", strconv.Itoa(largeur)+"x"+strconv.Itoa(hauteur), "-depth", "24",
		"-nolisten", "tcp", "-AlwaysShared=0", "-NeverShared=1",
		"-AcceptSetDesktopSize=0", "-SendCutText=0", "-AcceptCutText=0")
	c.ExtraFiles = []*os.File{ecrit}
	c.Env = environnement(dossier, "")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		ecrit.Close()
		return nil, nil, "", err
	}
	ecrit.Close()
	go c.Wait()

	lit.SetReadDeadline(time.Now().Add(delaiEcran))
	ligne, err := bufio.NewReader(lit).ReadString('\n')
	if err != nil {
		return c, nil, "", fmt.Errorf("%s : pas d'affichage : %w", filepath.Base(programme), err)
	}
	affichage := ":" + strings.TrimSpace(ligne)
	limite := time.Now().Add(delaiEcran)
	for {
		rfb, err := net.Dial("unix", socket)
		if err == nil {
			return c, rfb, affichage, nil
		}
		if time.Now().After(limite) {
			return c, nil, "", fmt.Errorf("%s : socket RFB : %w", filepath.Base(programme), err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// lancerNavigateur ouvre la page en plein écran, profil neuf dans dossier,
// toutes les requêtes par le filtre (boucle locale comprise).
func lancerNavigateur(programme, dossier, affichage, filtre string, d Demande) (*exec.Cmd, error) {
	c := exec.Command(programme,
		"--user-data-dir="+filepath.Join(dossier, "profil"),
		"--proxy-server=http://"+filtre, "--proxy-bypass-list=<-loopback>",
		"--no-first-run", "--no-default-browser-check", "--disable-sync", "--disable-extensions",
		"--disable-background-networking", "--disable-component-update", "--disable-domain-reliability",
		"--disable-default-apps", "--no-pings", "--password-store=basic", "--disable-gpu",
		"--disable-dev-shm-usage", "--renderer-process-limit=2",
		"--disable-features=Translate,MediaRouter,OptimizationHints,PasswordManagerOnboarding,AutofillServerCommunication",
		// Les équipements ont des certificats auto-signés : pas d'écran
		// d'avertissement à passer à chaque ouverture (profil jetable).
		"--ignore-certificate-errors",
		"--window-position=0,0", "--window-size="+strconv.Itoa(d.Largeur)+","+strconv.Itoa(d.Hauteur),
		"--kiosk", d.URL)
	c.Env = environnement(dossier, affichage)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	journal, err := os.OpenFile(filepath.Join(dossier, "navigateur.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err == nil {
		c.Stdout, c.Stderr = journal, journal
		defer journal.Close()
	}
	if err := c.Start(); err != nil {
		return nil, err
	}
	go c.Wait()
	return c, nil
}

// tuer tue le groupe de processus de c.
func tuer(c *exec.Cmd) {
	if c.Process != nil {
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
}

// environnement : rien du service, un HOME jetable.
func environnement(dossier, affichage string) []string {
	e := []string{"HOME=" + dossier, "PATH=/usr/bin:/bin", "LANG=C.UTF-8", "XDG_RUNTIME_DIR=" + dossier,
		"XDG_CONFIG_HOME=" + filepath.Join(dossier, "config"), "XDG_CACHE_HOME=" + filepath.Join(dossier, "cache")}
	if affichage != "" {
		e = append(e, "DISPLAY="+affichage)
	}
	return e
}
