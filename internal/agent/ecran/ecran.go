// Package ecran serves the screen of a browser of the box opened on the
// page of a device of the site (web stream): a virtual X server speaking
// RFB on a Unix socket, Chromium full screen, and a filter through which
// all its requests go. It runs under the relais-web account
// (relais-web@.service), which does not read the agent's state.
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

// Socket is the relais-web.socket socket (relais group).
const Socket = "/run/relais-web/web.sock"

// Demande is the first line (JSON) sent by the agent to the service.
type Demande struct {
	// URL: page to open, canonical form of agentproto.CibleWeb.
	URL string `json:"url"`
	// Largeur, Hauteur: screen size in pixels.
	Largeur int `json:"largeur"`
	Hauteur int `json:"hauteur"`
	// Interdits: networks the browser does not reach (the box's addresses,
	// its tunnels' networks), in CIDR notation.
	Interdits []string `json:"interdits,omitempty"`
}

// Reponse is the line (JSON) returned by the service before the RFB
// stream.
type Reponse struct {
	// Erreur: empty if the screen is ready, otherwise one of the Raison*
	// reasons.
	Erreur string `json:"erreur,omitempty"`
}

// Refusal reasons, sent as is to the hub.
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

// Programs looked up in the PATH, in order.
var (
	navigateurs = []string{"chromium", "chromium-browser"}
	serveursX   = []string{"Xtigervnc", "Xvnc"}
)

// trouver returns the path of the first program present.
func trouver(noms []string) string {
	for _, n := range noms {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

// Disponible says whether the box has what it takes to serve a web stream.
func Disponible() bool { return trouver(navigateurs) != "" && trouver(serveursX) != "" }

// LireDemande reads and validates the request; the address is checked
// again here, under the service's account.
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

// Servir serves a connection from the agent (relais-agent ecran-web):
// reads the request, starts the filter, the X server and the browser in
// dossier (empty, specific to the instance, discarded at the end: no
// profile survives), answers, then relays the RFB stream until one of the
// two ends closes. Everything that was started is killed on return.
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
	// Everything started is killed before returning, by process group;
	// systemd then kills whatever would remain in the cgroup.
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

// lancerEcran starts the virtual X server, without TCP listening or RFB
// authentication: the only access is the Unix socket in dossier (0600),
// and returns the RFB connection with the display number.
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

// lancerNavigateur opens the page full screen, fresh profile in dossier,
// all requests through the filter (loopback included).
func lancerNavigateur(programme, dossier, affichage, filtre string, d Demande) (*exec.Cmd, error) {
	c := exec.Command(programme,
		"--user-data-dir="+filepath.Join(dossier, "profil"),
		"--proxy-server=http://"+filtre, "--proxy-bypass-list=<-loopback>",
		"--no-first-run", "--no-default-browser-check", "--disable-sync", "--disable-extensions",
		"--disable-background-networking", "--disable-component-update", "--disable-domain-reliability",
		"--disable-default-apps", "--no-pings", "--password-store=basic", "--disable-gpu",
		"--disable-dev-shm-usage", "--renderer-process-limit=2",
		"--disable-features=Translate,MediaRouter,OptimizationHints,PasswordManagerOnboarding,AutofillServerCommunication",
		// Devices have self-signed certificates: no warning screen to click
		// through at each opening (disposable profile).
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

// tuer kills c's process group.
func tuer(c *exec.Cmd) {
	if c.Process != nil {
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
}

// environnement: nothing from the service, a disposable HOME.
func environnement(dossier, affichage string) []string {
	e := []string{"HOME=" + dossier, "PATH=/usr/bin:/bin", "LANG=C.UTF-8", "XDG_RUNTIME_DIR=" + dossier,
		"XDG_CONFIG_HOME=" + filepath.Join(dossier, "config"), "XDG_CACHE_HOME=" + filepath.Join(dossier, "cache")}
	if affichage != "" {
		e = append(e, "DISPLAY="+affichage)
	}
	return e
}
