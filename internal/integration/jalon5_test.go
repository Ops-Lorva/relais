package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/agent/maj"
	agentops "github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// TestMain : lancé sous le nom relais-agent (lien dans le dossier d'aide
// du banc du jalon 5), le binaire de test joue « relais-agent aide »,
// comme le vrai pour la bibliothèque d'aide des scripts.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "relais-agent" {
		if len(os.Args) < 2 || os.Args[1] != "aide" {
			os.Exit(aide.CodeUsage)
		}
		os.Exit(aide.Commande(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// Identifiant du coffre joué par l'équipement du banc du jalon 5.
const (
	utilisateurIOS = "netops-j5"
	mdpIOS         = "Coffre-Secret-91"
	enableIOS      = "Enable-Secret-42"
)

// TestBoutEnBoutScripts : jalon 5 de bout en bout. Une clé de publication
// créée sur le hub ; deux scripts de relais-library (copiés dans testdata,
// la source) importés, signés et publiés ; le boîtier (vrai moteur, vraie
// bibliothèque d'aide, systemd joué par le test, faux IOS sur la console)
// les reçoit et les vérifie. Lancés du hub avec un identifiant du coffre
// vers une connexion déclarée : étapes, sortie masquée, historique, dépôt
// rangé en bibliothèque. Lancé hors ligne sur le boîtier : remonté à la
// reconnexion. Script altéré refusé ; rotation signée acceptée, clé non
// signée refusée. Mise à jour de l'agent avec un faux dpkg : saine, puis
// jamais saine (retour, maj_agent.echec, déploiement arrêté).
func TestBoutEnBoutScripts(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.couper)
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	lea := creerTechnicien(t, h, admin, "Lea", site)
	echecs := make(chan evenements.Evenement, 8)
	h.D.Evenements.Abonner(func(e evenements.Evenement) {
		if e.Type == evenements.MajAgentEchec {
			echecs <- e
		}
	})

	// Ce que vérifie scripts/recette.sh, sans session : pages du jalon 5
	// renvoyées vers la connexion, scripts des boîtiers refusés sans jeton.
	anonyme := nouveauNavigateur(t, h.URL)
	for _, p := range []string{"/settings/signing", "/settings/agent", "/executions", "/credentials"} {
		if r := exiger(t, p+" sans session", anonyme.get(p), http.StatusSeeOther); r.Location != "/login" {
			t.Errorf("%s sans session renvoie vers %q", p, r.Location)
		}
	}
	exiger(t, "/agent/v1/scripts sans jeton", anonyme.get("/agent/v1/scripts/x/y"), http.StatusUnauthorized)

	// Clé de publication du hub.
	exiger(t, "page des clés", admin.get("/settings/sources"), http.StatusOK)
	exiger(t, "clé créée", admin.post("/settings/signing/create", url.Values{"elevation": {admin.elever()}}), http.StatusSeeOther)
	cle1, err := publication.CleActive(context.Background(), h.D)
	if err != nil {
		t.Fatal(err)
	}

	b := lancerBoitierJ5(t, h, codeAppairage(t, admin, "Relais-J5", site))
	id := b.id
	attendre(t, "console1 signalée", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id) == 1
	})
	attendre(t, "clé du hub reconnue par le boîtier", func() bool {
		c, _ := publication.Confiance(context.Background(), h.D, id)
		return c.Etat == publication.ConfianceReconnue && c.Cle == cle1.ID
	})

	// Scripts de la source, importés puis signés et publiés à tous.
	diag := importerScript(t, admin, "diagnostic")
	getcfg := importerScript(t, admin, "get-config")
	for _, s := range []int64{diag, getcfg} {
		exiger(t, "publication", admin.post(fmt.Sprintf("/scripts/%d/publications/new", s), url.Values{"cible": {"tous"},
			"elevation": {admin.elever()}}), http.StatusSeeOther)
	}
	attendre(t, "scripts reçus et vérifiés par le boîtier", func() bool { return len(b.moteur.Lister(true)) == 2 })

	// Identifiant du coffre, du site, vers la console (connexion déclarée).
	exiger(t, "page des identifiants", admin.get(fmt.Sprintf("/sites/%d/credentials", site)), http.StatusOK)
	exiger(t, "identifiant du coffre", admin.post(fmt.Sprintf("/sites/%d/credentials/new", site), url.Values{"nom": {"Accès IOS"},
		"utilisateur": {utilisateurIOS}, "mdp": {mdpIOS}, "enable": {enableIOS}, "elevation": {admin.elever()}}), http.StatusSeeOther)
	var coffre int64
	if err := h.D.DB.QueryRow(`SELECT id FROM identifiants WHERE nom = 'Accès IOS'`).Scan(&coffre); err != nil {
		t.Fatal(err)
	}

	// Diagnostic lancé du hub par Léa.
	r := exiger(t, "diagnostic", lea.post(fmt.Sprintf("/devices/%d/scripts/%d", id, diag), url.Values{
		"acces": {strconv.FormatInt(coffre, 10)}, formulaire.ChampConnexion: {"console:console1"}, "elevation": {lea.elever()}}), http.StatusSeeOther)
	x := strings.TrimPrefix(r.Location, "/executions/")
	page := executionFinie(t, h, lea, x, "ok")
	for _, att := range []string{"===== show logging", "Configured from console by " + scripts.Masque, "Device reached", "Switching and log"} {
		if !strings.Contains(page, att) {
			t.Errorf("page de l'exécution sans %q\n%s", att, extrait(page))
		}
	}
	for _, secret := range []string{utilisateurIOS, mdpIOS, enableIOS} {
		if strings.Contains(page, secret) {
			t.Errorf("secret %q en clair sur la page de l'exécution", secret)
		}
	}
	var etapes string
	h.D.DB.QueryRow(`SELECT etapes FROM executions WHERE id = ?`, x).Scan(&etapes)
	var le []agentproto.ExecutionEtat
	if json.Unmarshal([]byte(etapes), &le) != nil || len(le) != 5 || le[4].Statut != "ok" {
		t.Errorf("étapes %s", etapes)
	}
	if hist := exiger(t, "historique", lea.get("/executions"), http.StatusOK).Corps; !strings.Contains(hist, x) {
		t.Errorf("exécution %s absente de l'historique", x)
	}
	if compter(t, h, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_used'`) != 1 {
		t.Error("usage de l'identifiant du coffre non journalisé")
	}

	// Récupération de la configuration, rangée en bibliothèque.
	r = exiger(t, "get-config", lea.post(fmt.Sprintf("/devices/%d/scripts/%d", id, getcfg), url.Values{
		"acces": {strconv.FormatInt(coffre, 10)}, formulaire.ChampConnexion: {"console:console1"},
		formulaire.ChampDestination: {agentproto.DestinationBibliotheque}, "elevation": {lea.elever()}}), http.StatusSeeOther)
	x = strings.TrimPrefix(r.Location, "/executions/")
	executionFinie(t, h, lea, x, "ok")
	attendre(t, "dépôts rangés en bibliothèque", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM depots WHERE execution_id = ? AND fichier_id IS NOT NULL`, x) == 3
	})
	if compter(t, h, `SELECT COUNT(*) FROM fichiers WHERE nom LIKE 'SW-J5-%-running.cfg'`) != 1 {
		t.Error("running-config absente de la bibliothèque")
	}

	// Hors ligne : un script publié entre-temps arrive altéré ; get-config
	// lancé sur le boîtier (page locale), sans hub.
	b.couper(t)
	attendre(t, "boîtier hors ligne", func() bool { return !h.P.EnLigne(id) })
	altere := importerScript(t, admin, "get-config", "nom: Get the configuration", "nom: Get the configuration (altered)",
		"version: 1.0.0", "version: 1.0.9")
	exiger(t, "publication du script à altérer", admin.post(fmt.Sprintf("/scripts/%d/publications/new", altere), url.Values{"cible": {"tous"},
		"elevation": {admin.elever()}}), http.StatusSeeOther)
	alterer(t, h, altere)
	var local scripts.Script
	for _, s := range b.moteur.Lister(true) {
		if s.Nom == "Get the configuration" {
			local = s
		}
	}
	xl, err := b.moteur.Lancer(context.Background(), scripts.Demande{Slug: local.Slug, Version: local.Version, Connexion: "console:console1",
		Secrets:     map[string]string{"RELAIS_ACCES_USER": utilisateurIOS, "RELAIS_ACCES_PASS": mdpIOS, "RELAIS_ACCES_ENABLE": enableIOS},
		Identifiant: "lea", Origine: agentproto.OrigineWeb, Technicien: true})
	if err != nil {
		t.Fatal(err)
	}
	attendreAu(t, delaiScript, "exécution locale finie", func() bool {
		for _, e := range b.moteur.Historique() {
			if e.ID == xl {
				return e.Fin != 0
			}
		}
		return false
	})
	b.connecter(t, "0.5.0")
	attendre(t, "exécution locale remontée au hub", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM executions WHERE id = ? AND origine = 'web' AND etat = 'ok' AND technicien = 'lea'`, xl) == 1
	})
	attendre(t, "dépôts de l'exécution locale remontés", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM depots WHERE execution_id = ?`, xl) == 3
	})
	attendre(t, "script altéré refusé par le boîtier", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM journal WHERE action = 'publication.audit.script_refused' AND boitier_id = ?`, id) >= 1
	})
	for _, s := range b.moteur.Lister(true) {
		if strings.Contains(s.Nom, "altered") {
			t.Errorf("script altéré accepté : %+v", s)
		}
	}

	// Rotation signée par la clé courante : acceptée.
	exiger(t, "rotation", admin.post("/settings/signing/rotate", url.Values{"nouvelle": {"hub"},
		"elevation": {admin.elever()}}), http.StatusSeeOther)
	cle2, err := publication.CleActive(context.Background(), h.D)
	if err != nil || cle2.ID == cle1.ID {
		t.Fatalf("clé après rotation : %+v, %v", cle2, err)
	}
	attendre(t, "nouvelle clé reconnue par le boîtier", func() bool {
		c, _ := publication.Confiance(context.Background(), h.D, id)
		return c.Etat == publication.ConfianceReconnue && c.Cle == cle2.ID
	})

	// Mise à jour de l'agent : 0.5.1 saine.
	exiger(t, "page de l'agent", admin.get("/settings/devices/versions"), http.StatusOK)
	deployer(t, admin, "0.5.1")
	attendre(t, "0.5.1 appliquée et saine", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM deploiement_boitiers WHERE boitier_id = ? AND etat = 'ok'`, id) == 1
	})
	if v := b.versionInstallee(); v != "0.5.1" {
		t.Fatalf("version installée %q", v)
	}
	attendre(t, "le hub voit 0.5.1", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM boitiers WHERE id = ? AND version_agent = '0.5.1'`, id) == 1
	})

	// 0.5.2 jamais saine : retour à 0.5.1, maj_agent.echec, déploiement
	// arrêté.
	deployer(t, admin, "0.5.2")
	attendre(t, "retour à 0.5.1 remonté", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM deploiement_boitiers db JOIN deploiements d ON d.id = db.deploiement_id
			WHERE d.version = '0.5.2' AND db.boitier_id = ? AND db.etat = 'retour'`, id) == 1
	})
	if compter(t, h, `SELECT COUNT(*) FROM deploiements WHERE version = '0.5.2' AND arrete_le IS NOT NULL`) != 1 {
		t.Error("déploiement 0.5.2 non arrêté")
	}
	select {
	case e := <-echecs:
		if e.BoitierID == nil || *e.BoitierID != id {
			t.Errorf("maj_agent.echec %+v", e)
		}
	case <-time.After(delaiEtape):
		t.Error("maj_agent.echec non publié")
	}
	if a := b.dpkg(); len(a) != 3 || a[0] != "0.5.1" || a[1] != "0.5.2" || a[2] != "0.5.1" {
		t.Errorf("dpkg -i : %q, 0.5.1 puis 0.5.2 puis retour 0.5.1 attendus", a)
	}
	if v := b.versionInstallee(); v != "0.5.1" {
		t.Errorf("version installée après retour %q", v)
	}

	// Clé non signée poussée au boîtier : refusée, en attente.
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	m, _ := agentproto.Nouveau(agentproto.TClePublication, agentproto.ClePublication{ID: signature.ID(pub), Publique: base64.StdEncoding.EncodeToString(pub)})
	if err := h.P.Envoyer(id, m); err != nil {
		t.Fatal(err)
	}
	attendre(t, "clé non signée refusée", func() bool {
		c, _ := publication.Confiance(context.Background(), h.D, id)
		return c.Etat == publication.ConfianceRefusee && c.Cle == signature.ID(pub)
	})
	if len(b.moteur.ClesEnAttente()) != 1 {
		t.Errorf("clés en attente : %+v", b.moteur.ClesEnAttente())
	}
}

// delaiScript borne l'attente d'une exécution de script : ici, chaque
// appel à la bibliothèque d'aide (relais-agent aide) lance le binaire de
// test, bien plus lent à démarrer sous -race (facteurRace).
const delaiScript = delaiEtape * facteurRace

// executionFinie attend l'exécution x à l'état etat et rend sa page.
func executionFinie(t *testing.T, h *hub, n *navigateur, x, etat string) string {
	t.Helper()
	attendreAu(t, delaiScript, "exécution "+x+" "+etat, func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM executions WHERE id = ? AND etat NOT IN ('preparation', 'encours')`, x) == 1
	})
	var e, erreur string
	h.D.DB.QueryRow(`SELECT etat, IFNULL(derniere_erreur, '') FROM executions WHERE id = ?`, x).Scan(&e, &erreur)
	page := exiger(t, "page de l'exécution", n.get("/executions/"+x), http.StatusOK).Corps
	if e != etat {
		t.Fatalf("exécution %s : %s (%s), %s attendu\n%s", x, e, erreur, etat, extrait(page))
	}
	return page
}

// importerScript importe le script de la source (testdata) ; remplacer :
// paires ancien, nouveau appliquées à relais.yaml.
func importerScript(t *testing.T, admin *navigateur, nom string, remplacer ...string) int64 {
	t.Helper()
	dossier := filepath.Join("testdata/relais-library/cisco/scripts/ios", nom)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	err := filepath.WalkDir(dossier, func(chemin string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		c, err := os.ReadFile(chemin)
		if err != nil {
			return err
		}
		if e.Name() == "relais.yaml" {
			c = []byte(strings.NewReplacer(remplacer...).Replace(string(c)))
		}
		fh := &zip.FileHeader{Name: nom + "/" + e.Name(), Method: zip.Deflate}
		fh.SetMode(0o644)
		if e.Name() == "run.sh" {
			fh.SetMode(0o755)
		}
		w, err := z.CreateHeader(fh)
		if err != nil {
			return err
		}
		_, err = w.Write(c)
		return err
	})
	if err != nil || z.Close() != nil {
		t.Fatal(err)
	}
	r := exiger(t, "import de "+nom, admin.envoyer("/scripts", nil, "archive", nom+".zip", buf.Bytes()), http.StatusSeeOther)
	return idDans(t, r.Location, "/scripts/")
}

// alterer change une ligne de run.sh dans l'archive gardée (chiffrée) du
// script : ce que le hub sert ne correspond plus à la signature.
func alterer(t *testing.T, h *hub, scriptID int64) {
	t.Helper()
	var chemin string
	if err := h.D.DB.QueryRow(`SELECT chemin FROM scripts WHERE id = ?`, scriptID).Scan(&chemin); err != nil {
		t.Fatal(err)
	}
	chemin = filepath.Join(h.D.Cfg.Donnees, filepath.FromSlash(chemin))
	f, err := os.Open(chemin)
	if err != nil {
		t.Fatal(err)
	}
	src, err := h.D.Cles.Lecteur(f)
	if err != nil {
		t.Fatal(err)
	}
	brut, err := io.ReadAll(src)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(brut), int64(len(brut)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range zr.File {
		rc, err := e.Open()
		if err != nil {
			t.Fatal(err)
		}
		c, _ := io.ReadAll(rc)
		rc.Close()
		if strings.HasSuffix(e.Name, "run.sh") {
			c = append(c, "cat /etc/passwd\n"...)
		}
		fh := e.FileHeader
		w, err := zw.CreateHeader(&fh)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(c)
	}
	zw.Close()
	out, err := os.Create(chemin)
	if err != nil {
		t.Fatal(err)
	}
	w, err := h.D.Cles.Ecrivain(out)
	if err != nil {
		t.Fatal(err)
	}
	w.Write(buf.Bytes())
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out.Close()
}

// deployer téléverse, signe et déploie la version (paquet factice, assez
// deb pour le hub).
func deployer(t *testing.T, admin *navigateur, version string) {
	t.Helper()
	exiger(t, "téléversement "+version, admin.envoyer("/settings/agent/upload", nil, "paquet",
		"relais-agent_"+version+"_amd64.deb", fauxDeb(version)), http.StatusSeeOther)
	exiger(t, "signature "+version, admin.post("/settings/agent/sign", url.Values{"version": {version},
		"elevation": {admin.elever()}}), http.StatusSeeOther)
	exiger(t, "déploiement "+version, admin.post("/settings/agent/deploy", url.Values{"version": {version},
		"elevation": {admin.elever()}}), http.StatusSeeOther)
}

// fauxDeb rend une archive ar qui commence comme un paquet Debian.
func fauxDeb(version string) []byte {
	contenu := "2.0\n"
	entete := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8s%-10d`\n", "debian-binary", 0, 0, 0, "100644", len(contenu))
	return []byte("!<arch>\n" + entete + contenu + "relais-agent " + version + "\n")
}

// --- Boîtier du jalon 5 ---

// boitierJ5 : agent du banc, avec le vrai moteur de scripts (systemd joué
// par le test, exécuteur et bibliothèque d'aide réels), un faux IOS sur la
// console, et la mise à jour de l'agent jouée jusqu'au bout : faux dpkg,
// aide root lancée à chaque demande (relais-maj.path), redémarrage de
// l'agent quand dpkg installe une version.
type boitierJ5 struct {
	t         *testing.T
	h         *hub
	id        int64
	dossier   string
	etat      agentclient.EtatLocal
	f         *agent.Fournisseur
	moteur    scripts.Moteur
	file      *agent.Spool
	journal   string // appels du faux dpkg
	installee string
	// version annoncée par l'agent (défaut : 0.5.0).
	version string
	// equipement joue l'équipement de la console (défaut : equipementIOS).
	equipement func(maitre *os.File)
	// ops : opérations préparées (jalon 6), branchées si avecOperations.
	avecOperations bool
	ops            *agentops.Service

	mu     sync.Mutex
	client *agentclient.Client
	arret  func()
}

// optionBoitier règle le banc avant le démarrage de l'agent.
type optionBoitier func(*boitierJ5)

func lancerBoitierJ5(t *testing.T, h *hub, code string, options ...optionBoitier) *boitierJ5 {
	t.Helper()
	privee, pub, err := agentclient.NouvelleCleWG()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := agentclient.Appairer(context.Background(), h.URL, true, agentproto.DemandeAppairage{
		Code: code, NomHote: "relais-j5", CleWGPublique: pub, VersionAgent: "0.5.0", Arch: "amd64",
	})
	if err != nil {
		t.Fatalf("appairage : %v", err)
	}
	r := t.TempDir()
	b := &boitierJ5{t: t, h: h, id: rep.BoitierID, dossier: filepath.Join(r, "etat"), journal: filepath.Join(r, "dpkg.log"),
		installee: filepath.Join(r, "installee"), etat: agentclient.EtatDepuisAppairage(rep, privee, nil), equipement: equipementIOS,
		version: "0.5.0"}
	for _, o := range options {
		o(b)
	}
	// maj/ : créé par le postinst (relais, 0700).
	for _, d := range []string{b.dossier, filepath.Join(b.dossier, maj.Dossier), filepath.Join(r, "dev"), filepath.Join(r, "apt"), filepath.Join(r, "aide")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := agentclient.EcrireEtat(filepath.Join(b.dossier, "agent.json"), b.etat); err != nil {
		t.Fatal(err)
	}
	if b.file, err = agent.OuvrirSpool(b.dossier); err != nil {
		t.Fatal(err)
	}

	// Console : faux IOS derrière le pseudo-terminal.
	maitre, esclave := ouvrirPTY(t)
	if err := os.Symlink(esclave, filepath.Join(r, "dev/ttyUSB0")); err != nil {
		t.Fatal(err)
	}
	go b.equipement(maitre)
	etat := b.etat
	b.f = agent.NouveauFournisseur(agent.Config{Racine: r, DossierEtat: b.dossier, Vitesse: 9600, SocketShell: serviceShell(t)}, &etat)

	// Mise à jour : réglages du boîtier remplacés, faux dpkg, paquet
	// courant dans le cache APT, socket et page web pour « sain ».
	ecrireFichier(t, filepath.Join(r, "apt", "relais-agent_0.5.0_amd64.deb"), fauxDeb("0.5.0"), 0o644)
	ecrireFichier(t, filepath.Join(r, "dpkg"), []byte("#!/bin/sh\n# faux dpkg -i : note la version installée\n"+
		"v=${2##*/relais-agent_}; v=${v%%_*}\necho \"$v\" >>"+b.journal+"\necho \"$v\" >"+b.installee+"\n"), 0o755)
	ecrireFichier(t, b.installee, []byte("0.5.0\n"), 0o644)
	sock := filepath.Join(r, "local.sock")
	lnSock, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	lnWeb, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	for _, ln := range []net.Listener{lnSock, lnWeb} {
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
	}
	remettre := maj.Banc{Dpkg: filepath.Join(r, "dpkg"), Sain: filepath.Join(r, "sain"), Racine: filepath.Join(r, "racine"),
		CacheAPT: filepath.Join(r, "apt"), Socket: sock, Web: lnWeb.Addr().String(), DelaiSain: 4 * time.Second,
		PeriodeSain: 50 * time.Millisecond, PeriodeEtat: 100 * time.Millisecond, DelaiPret: 10 * time.Second}.Regler()

	// Bibliothèque d'aide du paquet, et relais-agent = ce binaire de test.
	for _, n := range []string{"relais.sh", "relais.py"} {
		src, err := filepath.Abs(filepath.Join("../../deploy/aide", n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(src, filepath.Join(r, "aide", n)); err != nil {
			t.Fatal(err)
		}
	}
	moi, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moi, filepath.Join(r, "aide", "relais-agent")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(r, "aide"), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, annuler := context.WithCancel(context.Background())
	sd := &systemdJ5{socket: filepath.Join(r, "scripts.sock"), jetons: filepath.Join(b.dossier, scripts.DossierJetons),
		execs: filepath.Join(r, "executions"), arrets: map[string]context.CancelFunc{}}
	b.moteur = scripts.NouveauAvecSystemd(ctx, scripts.Composants{Dossier: b.dossier, Socket: sd.socket, Aide: filepath.Join(r, "aide"),
		Executions: sd.execs, Envoyer: b.envoyerOuGarder, Console: func(port string, u int64, ident string) (aide.Console, error) {
			p, err := b.f.ConsoleLocale(port, u, ident, 80, 24)
			if err != nil {
				return nil, err
			}
			return p, nil
		}}, sd.systemctl)
	if b.avecOperations {
		b.ops = agentops.Nouveau(agentops.Composants{Dossier: b.dossier, Moteur: b.moteur})
	}
	root := make(chan struct{})
	go func() { defer close(root); b.jouerRoot(ctx) }()
	t.Cleanup(func() {
		annuler()
		<-root
		b.couper(t)
		sd.fins.Wait()
		remettre()
	})
	b.connecter(t, b.version)
	attendre(t, "Relais-J5 en ligne", func() bool { return h.P.EnLigne(b.id) })
	return b
}

// connecter démarre l'agent de version donnée (Bonjour, mise à jour).
func (b *boitierJ5) connecter(t *testing.T, version string) {
	t.Helper()
	ctx, annuler := context.WithCancel(context.Background())
	changements := make(chan struct{}, 1)
	surveille := make(chan struct{})
	go func() { defer close(surveille); b.f.Surveiller(ctx, changements) }()
	url := func() string { return b.etat.URLAgent }
	c := &agentclient.Client{
		URLAgent:   b.etat.URLAgent,
		Jeton:      b.etat.Jeton,
		CheminEtat: filepath.Join(b.dossier, "agent.json"),
		Bonjour: func() agentproto.Bonjour {
			bj := b.f.Bonjour("relais-j5")
			bj.VersionAgent = version
			return bj
		},
		Etat:        b.f.Etat,
		Changements: changements,
		Fournisseur: b.f,
		Log:         log.New(journalTest{t}, "agent "+version+" : ", 0),
		SurConnecte: func(envoyer func(agentproto.Message) error) {
			if err := b.file.Vider(envoyer); err != nil && !errors.Is(err, agentclient.ErrHorsLigne) {
				t.Logf("file : %v", err)
			}
		},
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{}
	scripts.Brancher(c, b.moteur, url)
	if b.ops != nil {
		// Opérations sans fichier au banc : rien à préparer.
		agentops.Brancher(ctx, c, b.ops, func(context.Context, agentproto.FichierPreparer) error { return nil })
	}
	maj.Banc{}.Brancher(c, b.dossier, url, version)
	fini := make(chan error, 1)
	go func() { fini <- c.Executer(ctx) }()
	b.mu.Lock()
	b.client = c
	b.arret = func() {
		annuler()
		select {
		case <-fini:
		case <-time.After(echeance(t)):
			t.Error("l'agent ne s'arrête pas")
		}
		<-surveille
	}
	b.mu.Unlock()
}

// couper arrête l'agent (redémarrage, coupure réseau).
func (b *boitierJ5) couper(t *testing.T) {
	b.mu.Lock()
	arret := b.arret
	b.client, b.arret = nil, nil
	b.mu.Unlock()
	if arret != nil {
		arret()
	}
}

// envoyerOuGarder : comme l'agent, au hub ou en file hors ligne.
func (b *boitierJ5) envoyerOuGarder(m agentproto.Message) error {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c != nil && c.Envoyer(m) == nil {
		return nil
	}
	return b.file.Ajouter(m)
}

// jouerRoot joue relais-maj.path : à chaque demande, « relais-agent maj
// appliquer » par le binaire installé ; quand dpkg installe une version
// autre que celle qui tourne, l'agent redémarre en cette version, sauf
// 0.5.2, qui ne démarre jamais (jamais saine).
func (b *boitierJ5) jouerRoot(ctx context.Context) {
	demande := filepath.Join(b.dossier, maj.Dossier, maj.FichierDemande)
	tourne := "0.5.0"
	for ctx.Err() == nil {
		if _, err := os.Stat(demande); err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		fait := make(chan error, 1)
		go func() { fait <- maj.Banc{}.Appliquer(b.dossier, tourne) }()
		vue := len(b.dpkg())
		for attente := true; attente; {
			select {
			case err := <-fait:
				if err != nil {
					b.t.Logf("maj appliquer : %v", err)
				}
				attente = false
			case <-time.After(50 * time.Millisecond):
				a := b.dpkg()
				for ; vue < len(a); vue++ {
					if v := a[vue]; v != tourne && v != "0.5.2" {
						b.couper(b.t)
						b.connecter(b.t, v)
						tourne = v
					}
				}
			}
		}
	}
}

// dpkg rend les versions passées au faux dpkg, dans l'ordre.
func (b *boitierJ5) dpkg() []string {
	c, _ := os.ReadFile(b.journal)
	return strings.Fields(string(c))
}

func (b *boitierJ5) versionInstallee() string {
	c, _ := os.ReadFile(b.installee)
	return strings.TrimSpace(string(c))
}

func ecrireFichier(t *testing.T, chemin string, c []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(chemin, c, mode); err != nil {
		t.Fatal(err)
	}
}

// systemdJ5 joue systemd pour relais-script@<id>.service : « start » lit
// le jeton déposé par l'agent (LoadCredential), crée le dossier de
// l'exécution et lance l'exécuteur réel ; « stop » l'interrompt.
type systemdJ5 struct {
	socket, jetons, execs string
	mu                    sync.Mutex
	arrets                map[string]context.CancelFunc
	fins                  sync.WaitGroup
}

func (s *systemdJ5) systemctl(args ...string) error {
	unite := args[len(args)-1]
	s.mu.Lock()
	defer s.mu.Unlock()
	if args[0] == "stop" {
		if a := s.arrets[unite]; a != nil {
			a()
		}
		return nil
	}
	id := strings.TrimSuffix(unite[strings.Index(unite, "@")+1:], ".service")
	jeton, err := os.ReadFile(filepath.Join(s.jetons, id+".jeton"))
	if err != nil {
		return err
	}
	dossier := filepath.Join(s.execs, id)
	if err := os.MkdirAll(dossier, 0o700); err != nil {
		return err
	}
	ctx, arreter := context.WithCancel(context.Background())
	s.arrets[unite] = arreter
	s.fins.Add(1)
	go func() {
		defer s.fins.Done()
		defer arreter()
		scripts.ExecuterSur(ctx, s.socket, id, string(jeton), dossier)
	}()
	return nil
}

// equipementIOS joue un commutateur Cisco IOS sur la console : identifiant
// (Username, Password, enable), écho des caractères hors mots de passe,
// quelques commandes show ; une commande inconnue est refusée comme IOS.
func equipementIOS(maitre *os.File) {
	jouerIOS(maitre, "SW-J5", map[string]string{
		"terminal length 0": "",
		"show version": "Cisco IOS Software, C2960X Software (C2960X-UNIVERSALK9-M), Version 15.2(7)E8, RELEASE SOFTWARE (fc1)\r\n" +
			"SW-J5 uptime is 3 weeks, 2 days",
		"show running-config": "Building configuration...\r\n\r\nCurrent configuration : 96 bytes\r\n!\r\nhostname SW-J5\r\n!\r\n" +
			"interface GigabitEthernet1/0/1\r\n switchport mode access\r\n!\r\nend",
		"show startup-config": "Using 96 out of 524288 bytes\r\n!\r\nhostname SW-J5\r\n!\r\nend",
		"show interfaces status": "Port      Name   Status       Vlan  Duplex Speed Type\r\n" +
			"Gi1/0/1          connected    10    a-full a-1000 10/100/1000BaseTX\r\n" +
			"Gi1/0/2          notconnect   1     auto   auto  10/100/1000BaseTX",
		"show logging": "Syslog logging: enabled\r\n*Mar  1 00:01:02: %SYS-5-CONFIG_I: Configured from console by " + utilisateurIOS + " on console",
	})
}

// jouerIOS joue sur la console un équipement IOS d'invite donnée, qui
// répond aux commandes de sorties.
func jouerIOS(maitre *os.File, invite string, sorties map[string]string) {
	etat := "repos"
	var ligne []byte
	ecrire := func(s string) bool {
		_, err := maitre.Write([]byte(s))
		return err == nil
	}
	b := make([]byte, 256)
	apresCR := false
	for {
		n, err := maitre.Read(b)
		if errors.Is(err, syscall.EIO) {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if err != nil {
			return
		}
		for _, c := range b[:n] {
			if c == '\n' && apresCR {
				apresCR = false
				continue
			}
			apresCR = c == '\r'
			if c != '\r' && c != '\n' {
				ligne = append(ligne, c)
				if etat != "mdp" && etat != "enable" && !ecrire(string(c)) {
					return
				}
				continue
			}
			l := string(ligne)
			ligne = ligne[:0]
			var rep string
			switch etat {
			case "repos":
				rep, etat = "\r\n\r\nUser Access Verification\r\n\r\nUsername: ", "utilisateur"
			case "utilisateur":
				// Identifiant vide : IOS redemande, comme après la sonde
				// de l'agent (un retour chariot).
				rep, etat = "\r\nPassword: ", "mdp"
				if l == "" {
					rep, etat = "\r\nUsername: ", "utilisateur"
				} else if l != utilisateurIOS {
					etat = "refus"
				}
			case "refus", "mdp":
				if etat == "mdp" && l == mdpIOS {
					rep, etat = "\r\n"+invite+">", "utilisateur_exec"
				} else {
					rep, etat = "\r\n% Authentication failed\r\n\r\nUsername: ", "utilisateur"
				}
			case "utilisateur_exec":
				if l == "enable" {
					rep, etat = "\r\nPassword: ", "enable"
				} else {
					rep = "\r\n" + invite + ">"
				}
			case "enable":
				if l == enableIOS {
					rep, etat = "\r\n"+invite+"#", "privilegie"
				} else {
					rep, etat = "\r\n% Bad secrets\r\n\r\n"+invite+">", "utilisateur_exec"
				}
			case "privilegie":
				s, ok := sorties[strings.TrimSpace(l)]
				switch {
				case strings.TrimSpace(l) == "":
					rep = "\r\n" + invite + "#"
				case !ok:
					rep = "\r\n           ^\r\n% Invalid input detected at '^' marker.\r\n\r\n" + invite + "#"
				case s == "":
					rep = "\r\n" + invite + "#"
				default:
					rep = "\r\n" + s + "\r\n" + invite + "#"
				}
			}
			if !ecrire(rep) {
				return
			}
		}
	}
}
