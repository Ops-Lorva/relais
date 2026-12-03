// Package agent est le cœur du boîtier : ports série détectés et nommés
// de façon stable, console série, sonde, réseau et réglages reçus.
package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// PortDetecte est un port série présent sur le boîtier.
type PortDetecte struct {
	Cle    string // nom dans /dev/serial/by-id, sinon chemin (/dev/ttyUSB0)
	Nom    string // nom lisible de l'adaptateur
	Chemin string // chemin à ouvrir, sous la racine
	Serie  string // numéro de série de l'adaptateur, si connu
}

// suffixeByID retire l'interface USB d'un nom by-id (-if00-port0, -if00).
var suffixeByID = regexp.MustCompile(`-if[0-9a-fA-F]+(-port[0-9]+)?$`)

// DetecterPorts liste les ports série sous racine ("/" en production) :
// d'abord dev/serial/by-id/*, puis dev/ttyUSB* et dev/ttyACM* qui n'ont
// pas de lien by-id. Un lien dont la cible n'existe plus est ignoré.
func DetecterPorts(racine string) ([]PortDetecte, error) {
	var ports []PortDetecte
	vus := map[string]bool{}

	liens, err := filepath.Glob(filepath.Join(racine, "dev/serial/by-id/*"))
	if err != nil {
		return nil, err
	}
	sort.Strings(liens)
	for _, l := range liens {
		cible, err := filepath.EvalSymlinks(l)
		if err != nil {
			continue
		}
		vus[cible] = true
		nom, serie := decrireByID(filepath.Base(l))
		ports = append(ports, PortDetecte{Cle: filepath.Base(l), Nom: nom, Chemin: l, Serie: serie})
	}

	var ttys []string
	for _, motif := range []string{"dev/ttyUSB*", "dev/ttyACM*"} {
		m, err := filepath.Glob(filepath.Join(racine, motif))
		if err != nil {
			return nil, err
		}
		ttys = append(ttys, m...)
	}
	sort.Slice(ttys, func(i, j int) bool { return avantTTY(filepath.Base(ttys[i]), filepath.Base(ttys[j])) })
	for _, p := range ttys {
		cible, err := filepath.EvalSymlinks(p)
		if err != nil || vus[cible] {
			continue
		}
		if _, err := os.Stat(cible); err != nil {
			continue
		}
		base := filepath.Base(p)
		ports = append(ports, PortDetecte{Cle: "/dev/" + base, Nom: base, Chemin: p})
	}
	return ports, nil
}

// decrireByID tire d'un nom by-id le nom lisible et le numéro de série :
// usb-FTDI_FT232R_USB_UART_A50285BI-if00-port0 → "FTDI FT232R USB UART", "A50285BI".
func decrireByID(nom string) (lisible, serie string) {
	s := strings.TrimPrefix(nom, "usb-")
	s = suffixeByID.ReplaceAllString(s, "")
	if i := strings.LastIndexByte(s, '_'); i > 0 {
		serie = s[i+1:]
		s = s[:i]
	}
	return strings.ReplaceAll(s, "_", " "), serie
}

// nomDepuisCle donne le nom lisible d'un port connu mais absent.
func nomDepuisCle(cle string) string {
	if strings.HasPrefix(cle, "/") {
		return filepath.Base(cle)
	}
	nom, _ := decrireByID(cle)
	return nom
}

// avantTTY trie ttyACM avant ttyUSB, puis par numéro.
func avantTTY(a, b string) bool {
	pa, na := decouperTTY(a)
	pb, nb := decouperTTY(b)
	if pa != pb {
		return pa < pb
	}
	return na < nb
}

func decouperTTY(s string) (string, int) {
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	n, _ := strconv.Atoi(s[i:])
	return s[:i], n
}

// numeroConsole rend N pour "consoleN", 0 sinon.
func numeroConsole(id string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "console"))
	if err != nil || !strings.HasPrefix(id, "console") {
		return 0
	}
	return n
}

// AttribuerIDs rend les IDs "consoleN" des ports : un port déjà connu
// garde le sien, un nouveau reçoit le numéro suivant le plus grand jamais
// donné. Un ID n'est jamais réattribué. connus n'est pas modifié.
func AttribuerIDs(detectes []PortDetecte, connus map[string]string) map[string]string {
	ids := make(map[string]string, len(connus)+len(detectes))
	plusGrand := 0
	for cle, id := range connus {
		ids[cle] = id
		plusGrand = max(plusGrand, numeroConsole(id))
	}
	for _, p := range detectes {
		if _, ok := ids[p.Cle]; ok {
			continue
		}
		plusGrand++
		ids[p.Cle] = fmt.Sprintf("console%d", plusGrand)
	}
	return ids
}

// FichierVitesses garde, sous le dossier d'état, la vitesse trouvée pour
// chaque port, par clé stable (nom by-id).
const FichierVitesses = "vitesses.json"

// Vitesses est la vitesse trouvée de chaque port.
type Vitesses struct {
	mu     sync.Mutex
	chemin string
	parCle map[string]int
}

// ChargerVitesses lit les vitesses gardées ; aucune si le fichier manque.
func ChargerVitesses(dossier string) (*Vitesses, error) {
	v := &Vitesses{chemin: filepath.Join(dossier, FichierVitesses), parCle: map[string]int{}}
	b, err := agentclient.LireFichier(v.chemin)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &v.parCle); err != nil {
		return nil, fmt.Errorf("%s : %w", v.chemin, err)
	}
	return v, nil
}

// Vitesse rend la vitesse gardée pour cle, 0 si aucune.
func (v *Vitesses) Vitesse(cle string) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.parCle[cle]
}

// Garder retient vitesse pour cle et l'écrit (en mémoire seulement sans
// dossier).
func (v *Vitesses) Garder(cle string, vitesse int) error {
	if _, ok := vitesses[vitesse]; !ok {
		return fmt.Errorf("vitesse %d non prise en charge", vitesse)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.parCle[cle] == vitesse {
		return nil
	}
	v.parCle[cle] = vitesse
	if v.chemin == "" {
		return nil
	}
	b, err := json.MarshalIndent(v.parCle, "", "  ")
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(v.chemin, append(b, '\n'))
}
