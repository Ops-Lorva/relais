package integration

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	agentops "github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/formulaire"
)

// Bench device (milestone 6, 0.7 redesign: without an inventory).
const (
	serieJ6       = "FOC2041X0J6"
	communauteJ6  = "J6-Communaute-Secrete"
	imageEnCours  = "c2960x-universalk9-mz.152-7.E8.bin"
	imageInactive = "c2960x-universalk9-mz.152-7.E6.bin"
)

// TestBoutEnBoutConnexions: operations and configurations without an
// inventory (0.7 redesign, from the milestone 6 test archived under
// internal/_archive/integration), real hub, real 0.6.0 agent (script
// engine, prepared operations) and fake IOS switch on the console. The
// inventory and storage launched by Léa create nothing in the database
// (their lines are ignored); the dropped configuration becomes a site
// file under elevation; an operation prepared by Léa on the console goes
// to the box, the customer presses, the hub answers with an execution.lancer
// of customer origin, and the operation ends on both sides; an expired
// operation is refused at the button and goes to "annulée" on the
// box.
func TestBoutEnBoutConnexions(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.couper)
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	lea := creerTechnicien(t, h, admin, "Lea", site)
	// What scripts/recette.sh checks, without a session.
	anonyme := nouveauNavigateur(t, h.URL)
	for _, p := range []string{"/operations", "/operations/new"} {
		if r := exiger(t, p+" sans session", anonyme.get(p), http.StatusSeeOther); r.Location != "/login" {
			t.Errorf("%s sans session renvoie vers %q", p, r.Location)
		}
	}
	// Old inventory addresses (0.6.1), through the complete router: 301 to a
	// page that exists, never 404 (0.7 redesign).
	for p, cible := range map[string]string{
		"/equipment": "/devices", "/equipment?device=99": "/devices", "/equipment/1": "/devices",
		"/equipment/1/storage": "/devices",
	} {
		if r := exiger(t, p, lea.get(p), http.StatusMovedPermanently); r.Location != cible {
			t.Errorf("%s renvoie vers %q, %q attendu", p, r.Location, cible)
		}
	}
	exiger(t, "clé créée", admin.post("/settings/signing/create", url.Values{"elevation": {admin.elever()}}), http.StatusSeeOther)

	b := lancerBoitierJ5(t, h, codeAppairage(t, admin, "Relais-J6", site),
		func(b *boitierJ5) { b.equipement, b.avecOperations, b.version = equipementIOSJ6, true, "0.6.0" })
	id := b.id
	attendre(t, "console1 signalée", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id) == 1
	})

	inventaire := importerSource(t, admin, "inventaire-j6", manifesteJ6("Inventaire J6", "technicien", "roles: [inventaire]\nfamilles: [cisco-ios]\n"),
		scriptJ6(`cmd "terminal length 0" >/dev/null
ok 1
version=$(cmd "show version")
inv=$(cmd "show inventory")
serie=$(printf '%s\n' "$inv" | sed -n 's/.*SN: *\([A-Za-z0-9]*\).*/\1/p' | head -n 1)
modele=$(printf '%s\n' "$inv" | sed -n 's/^PID: *\([^ ,]*\).*/\1/p' | head -n 1)
ios=$(printf '%s\n' "$version" | sed -n 's/.*Version \([^ ,]*\).*/\1/p' | head -n 1)
nom=$(printf '%s\n' "$version" | sed -n 's/^\([^ ]*\) uptime is.*/\1/p' | head -n 1)
[ -n "$serie" ] || fail "no serial number"
echo "@equipement serie=$serie nom=$nom modele=$modele version=$ios plateforme=C2960X"
cmd "show interfaces status" | awk '$1 ~ /^Gi/ { print "@interface nom=" $1 " etat=" $2 " vlan=" $3 }'
ok 2 "$nom $serie"`))
	sauvegarde := importerSource(t, admin, "sauvegarde-j6", manifesteJ6("Sauvegarde J6", "technicien", "roles: [sauvegarde-config]\nfamilles: [cisco-ios]\ndepose: true\n"),
		scriptJ6(`cmd "terminal length 0" >/dev/null
ok 1
cmd "show running-config" | sed -e '$d' -e '/^Building configuration/d' >running.cfg
grep -q '^end$' running.cfg || fail "running-config incomplete"
relais_deposer --type running running.cfg || fail "cannot send the configuration"
ok 2`))
	stockage := importerSource(t, admin, "stockage-j6", manifesteJ6("Stockage J6", "technicien", "familles: [cisco-ios]\n"),
		scriptJ6(`cmd "terminal length 0" >/dev/null
ok 1
image=$(cmd "show version" | sed -n 's/^System image file is "[^:]*:\/*\([^"]*\)".*/\1/p' | head -n 1)
cmd "dir flash:" | awk -v image="$image" '
$2 ~ /^-/ { etat = ($NF == image) ? "en_service" : "inactif"; print "@fichier fs=flash nom=" $NF " taille=" $3 " etat=" etat }
/bytes total/ { gsub(/\(/, "", $4); print "@stockage fs=flash total=" $1 " libre=" $4 }'
ok 2`))
	verification := importerSource(t, admin, "verification-j6", manifesteJ6("Vérification J6", "client", ""),
		scriptJ6(`cmd "terminal length 0" >/dev/null
ok 1
ios=$(cmd "show version" | sed -n 's/.*Version \([^ ,]*\).*/\1/p' | head -n 1)
ok 2 "$ios"`))
	for _, s := range []int64{inventaire, sauvegarde, stockage, verification} {
		exiger(t, "publication", admin.post(fmt.Sprintf("/scripts/%d/publications/new", s), url.Values{"cible": {"tous"},
			"elevation": {admin.elever()}}), http.StatusSeeOther)
	}
	attendre(t, "scripts reçus par le boîtier", func() bool { return len(b.moteur.Lister(true)) == 4 })
	exiger(t, "identifiant du coffre", admin.post(fmt.Sprintf("/sites/%d/credentials/new", site), url.Values{"nom": {"Accès IOS"},
		"utilisateur": {utilisateurIOS}, "mdp": {mdpIOS}, "enable": {enableIOS}, "elevation": {admin.elever()}}), http.StatusSeeOther)
	var coffre int64
	if err := h.D.DB.QueryRow(`SELECT id FROM identifiants WHERE nom = 'Accès IOS'`).Scan(&coffre); err != nil {
		t.Fatal(err)
	}
	lancerParLea := func(script int64) string {
		t.Helper()
		v := url.Values{"acces": {strconv.FormatInt(coffre, 10)}, formulaire.ChampConnexion: {"console:console1"}, "elevation": {lea.elever()}}
		if script == sauvegarde {
			v.Set(formulaire.ChampDestination, "site")
		}
		r := exiger(t, "lancement", lea.post(fmt.Sprintf("/devices/%d/scripts/%d", id, script), v), http.StatusSeeOther)
		x := strings.TrimPrefix(r.Location, "/executions/")
		executionFinie(t, h, lea, x, "ok")
		return x
	}

	// Inventory and storage: lines received, nothing written (no inventory),
	// no device page.
	avant := comptesInventaire(t, h)
	lancerParLea(inventaire)
	lancerParLea(stockage)
	if apres := comptesInventaire(t, h); apres != avant {
		t.Errorf("inventaire écrit en base : %d lignes, %d avant", apres, avant)
	}

	// Dropped configuration → file in the site's Configurations folder (0.7
	// redesign), sensitive: download under elevation only; filed to the site
	// at launch, it is nevertheless not copied elsewhere, where it would be
	// served without elevation (red team J6).
	lancerParLea(sauvegarde)
	var fichierConfig int64
	attendre(t, "configuration rangée en fichier du site", func() bool {
		return h.D.DB.QueryRow(`SELECT f.id FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id
			WHERE o.nom = 'Configurations' AND o.sensible = 1 AND o.site_id IS NOT NULL AND f.nom LIKE 'SW-J6\_%.cfg' ESCAPE '\'`).Scan(&fichierConfig) == nil
	})
	if n := compter(t, h, `SELECT COUNT(*) FROM depots WHERE nom = 'running.cfg' AND fichier_id = ?`, fichierConfig); n != 1 {
		t.Errorf("dépôt sans son fichier : %d", n)
	}
	if n := compter(t, h, `SELECT COUNT(*) FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id WHERE o.sensible = 0`); n != 0 {
		t.Errorf("%d fichier(s) hors d'un dossier sensible après la sauvegarde", n)
	}
	telechargement := fmt.Sprintf("/library/files/%d/download", fichierConfig)
	if r := lea.get(telechargement); r.Code != http.StatusForbidden || strings.Contains(r.Corps, communauteJ6) {
		t.Errorf("configuration servie sans élévation : %d", r.Code)
	}
	if r := lea.post(telechargement, url.Values{"elevation": {lea.elever()}}); r.Code != http.StatusOK || !strings.Contains(r.Corps, "hostname SW-J6") {
		t.Errorf("configuration sous élévation : %d", r.Code)
	}
	lancerParLea(sauvegarde)
	attendre(t, "second dépôt rangé", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM fichiers WHERE nom LIKE 'SW-J6\_%.cfg' ESCAPE '\'`) == 2
	})

	// Prepared operation → customer's button → customer execution.lancer →
	// end, on both sides.
	preparer := func() int64 {
		t.Helper()
		r := exiger(t, "opération préparée", lea.post("/operations", url.Values{"device": {strconv.FormatInt(id, 10)},
			"connection": {"console:console1"}, "script": {strconv.FormatInt(verification, 10)}, "credential": {strconv.FormatInt(coffre, 10)},
			"days": {"1"}, "elevation": {lea.elever()}}), http.StatusSeeOther)
		op := idDans(t, r.Location, "/operations/")
		attendre(t, "opération prête sur le boîtier", func() bool {
			v, ok := b.ops.Courante()
			return ok && v.ID == op && v.Etat == agentops.EtatPrete
		})
		return op
	}
	op := preparer()
	if err := b.ops.Demarrer(op); err != nil {
		t.Fatal(err)
	}
	attendre(t, "opération terminée sur le hub", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM operations WHERE id = ? AND terminee_le IS NOT NULL AND resultat = 'ok'`, op) == 1
	})
	attendre(t, "opération terminée sur le boîtier", func() bool {
		v, ok := b.ops.Courante()
		return ok && v.ID == op && v.Etat == agentops.EtatTerminee
	})
	var exec, declencheur string
	if err := h.D.DB.QueryRow(`SELECT o.execution_id, e.declencheur FROM operations o JOIN executions e ON e.id = o.execution_id WHERE o.id = ?`, op).
		Scan(&exec, &declencheur); err != nil || declencheur != "client" {
		t.Fatalf("exécution de l'opération %q, déclencheur %q (%v)", exec, declencheur, err)
	}
	if p := executionFinie(t, h, lea, exec, "ok"); strings.Contains(p, mdpIOS) || strings.Contains(p, enableIOS) {
		t.Error("secret en clair sur la page de l'exécution de l'opération")
	}
	var origine string
	for _, e := range b.moteur.Historique() {
		if e.ID == exec {
			origine = e.Origine
		}
	}
	if origine != agentproto.OrigineClient {
		t.Errorf("historique local : origine %q, client attendue", origine)
	}

	// Expired operation: refused at the button, cancelled on the box, nothing
	// launches.
	expiree := preparer()
	if _, err := h.D.DB.Exec(`UPDATE operations SET jusqua = ? WHERE id = ?`, time.Now().Add(-time.Minute).Unix(), expiree); err != nil {
		t.Fatal(err)
	}
	if err := b.ops.Demarrer(expiree); err != nil {
		t.Fatal(err)
	}
	attendre(t, "opération expirée annulée sur le boîtier", func() bool {
		v, ok := b.ops.Courante()
		return ok && v.ID == expiree && v.Etat == agentops.EtatAnnulee && v.Erreur == agentops.ErreurRefusee
	})
	if n := compter(t, h, `SELECT COUNT(*) FROM operations WHERE id = ? AND (lancee_le IS NOT NULL OR execution_id IS NOT NULL)`, expiree); n != 0 {
		t.Error("opération expirée lancée")
	}
	if n := compter(t, h, `SELECT COUNT(*) FROM executions WHERE declencheur = 'client'`); n != 1 {
		t.Errorf("%d exécutions client, 1 attendue", n)
	}
}

// comptesInventaire returns the total rows of the 0.6 inventory tables
// (equipement*, candidats, stockages, under their original or archived
// name).
func comptesInventaire(t *testing.T, h *hub) int {
	t.Helper()
	rows, err := h.D.DB.Query(`SELECT name FROM sqlite_master WHERE type = 'table'
		AND (name LIKE '%equipement%' OR name IN ('candidats', 'stockages', 'archive_candidats', 'archive_stockages'))`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	if len(tables) == 0 {
		t.Fatal("aucune table d'inventaire trouvée")
	}
	total := 0
	for _, n := range tables {
		total += compter(t, h, `SELECT COUNT(*) FROM "`+n+`"`)
	}
	return total
}

// manifesteJ6 returns the relais.yaml of a bench script: vault credential
// required, two steps; extra: additional lines (roles).
func manifesteJ6(nom, public, extra string) string {
	return "nom: " + nom + "\nversion: 1.0.0\npublic: " + public + "\nbesoin: [equipement]\n" + extra +
		"parametres:\n  - id: acces\n    type: identifiant\n    libelle: Accès\n    requis: true\n" +
		"etapes:\n  - Équipement joint\n  - Lecture\nduree_max: 2m\nexecutable: run.sh\n"
}

// scriptJ6 returns a run.sh that reaches the console (acces credential),
// with corps after it; cmd LIGNE returns the command's output without its
// echo or carriage returns, prompt included as the last line.
func scriptJ6(corps string) string {
	return `#!/bin/sh
set -eu
LC_ALL=C
export LC_ALL
exec 3>&1
. "${RELAIS_AIDE:?}"
current=1
ok() { echo "@etape $1 ok ${2:-}" >&3; current=$(($1 + 1)); }
fail() { echo "@etape $current ko $*" >&3; echo "$*" >&2; exit 1; }
cmd() {
	relais_envoyer "$1"
	_r=$(relais_attendre_invite '[>#] *$' 60) || fail "no answer to $1"
	printf '%s\n' "$_r" | sed 1d | tr -d '\r'
}
relais_connect acces || fail "cannot connect to the device"
` + corps + "\n"
}

// importerSource imports a script made of relais.yaml and run.sh.
func importerSource(t *testing.T, admin *navigateur, nom, manifeste, run string) int64 {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range []struct {
		nom, contenu string
		mode         os.FileMode
	}{{"relais.yaml", manifeste, 0o644}, {"run.sh", run, 0o755}} {
		fh := &zip.FileHeader{Name: nom + "/" + f.nom, Method: zip.Deflate}
		fh.SetMode(f.mode)
		w, err := z.CreateHeader(fh)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(f.contenu))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	r := exiger(t, "import de "+nom, admin.envoyer("/scripts", nil, "archive", nom+".zip", buf.Bytes()), http.StatusSeeOther)
	return idDans(t, r.Location, "/scripts/")
}

// equipementIOSJ6 plays the milestone 6 switch: serial, interfaces, a
// running-config with secrets, and a flash with two images, one in
// service.
func equipementIOSJ6(maitre *os.File) {
	jouerIOS(maitre, "SW-J6", map[string]string{
		"terminal length 0": "",
		"show version": "Cisco IOS Software, C2960X Software (C2960X-UNIVERSALK9-M), Version 15.2(7)E8, RELEASE SOFTWARE (fc1)\r\n" +
			"SW-J6 uptime is 3 weeks, 2 days\r\nSystem image file is \"flash:" + imageEnCours + "\"",
		"show inventory": "NAME: \"1\", DESCR: \"WS-C2960X-24PS-L\"\r\nPID: WS-C2960X-24PS-L  , VID: V05  , SN: " + serieJ6,
		"show interfaces status": "Port      Name   Status       Vlan  Duplex Speed Type\r\n" +
			"Gi1/0/1          connected    10    a-full a-1000 10/100/1000BaseTX\r\n" +
			"Gi1/0/2          notconnect   1     auto   auto  10/100/1000BaseTX",
		"show running-config": "Building configuration...\r\n\r\nCurrent configuration : 180 bytes\r\n!\r\nhostname SW-J6\r\n!\r\n" +
			"enable secret 9 $9$J6abcdefgh$secrethash\r\nsnmp-server community " + communauteJ6 + " RO\r\n!\r\n" +
			"interface GigabitEthernet1/0/1\r\n switchport mode access\r\n!\r\nend",
		"dir flash:": "Directory of flash:/\r\n\r\n" +
			"    2  -rwx    20000000   Mar 1 1993 00:00:00 +00:00  " + imageEnCours + "\r\n" +
			"    3  -rwx    18000000   Mar 1 1993 00:00:00 +00:00  " + imageInactive + "\r\n\r\n" +
			"122185728 bytes total (30000000 bytes free)",
	})
}
