// Package agent is the core of the box: serial ports detected and named
// stably, serial console, probe, network and settings received.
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

// PortDetecte is a serial port present on the box.
type PortDetecte struct {
	Cle    string // name in /dev/serial/by-id, otherwise path (/dev/ttyUSB0)
	Nom    string // readable name of the adapter
	Chemin string // path to open, under the root
	Serie  string // serial number of the adapter, if known
}

// suffixeByID removes the USB interface from a by-id name (-if00-port0, -if00).
var suffixeByID = regexp.MustCompile(`-if[0-9a-fA-F]+(-port[0-9]+)?$`)

// DetecterPorts lists the serial ports under racine ("/" in production):
// first dev/serial/by-id/*, then the dev/ttyUSB* and dev/ttyACM* that
// have no by-id link. A link whose target no longer exists is ignored.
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

// decrireByID derives from a by-id name the readable name and the serial
// number:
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

// nomDepuisCle gives the readable name of a known but absent port.
func nomDepuisCle(cle string) string {
	if strings.HasPrefix(cle, "/") {
		return filepath.Base(cle)
	}
	nom, _ := decrireByID(cle)
	return nom
}

// avantTTY sorts ttyACM before ttyUSB, then by number.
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

// numeroConsole returns N for "consoleN", 0 otherwise.
func numeroConsole(id string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "console"))
	if err != nil || !strings.HasPrefix(id, "console") {
		return 0
	}
	return n
}

// AttribuerIDs returns the "consoleN" IDs of the ports: a port already
// known keeps its own, a new one receives the number following the
// highest ever assigned. An ID is never reassigned. connus is not
// modified.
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

// FichierVitesses keeps, under the state folder, the speed found for each
// port, by stable key (by-id name).
const FichierVitesses = "vitesses.json"

// Vitesses is the speed found for each port.
type Vitesses struct {
	mu     sync.Mutex
	chemin string
	parCle map[string]int
}

// ChargerVitesses reads the kept speeds; none if the file is missing.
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

// Vitesse returns the speed kept for cle, 0 if none.
func (v *Vitesses) Vitesse(cle string) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.parCle[cle]
}

// Garder remembers vitesse for cle and writes it (in memory only without
// a folder).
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
