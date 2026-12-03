package agent

import (
	"os"
	"path/filepath"
	"testing"
)

// arbo crée sous racine les fichiers et liens donnés (lien si cible non vide).
func arbo(t *testing.T, racine string, entrees map[string]string) {
	t.Helper()
	for chemin, cible := range entrees {
		p := filepath.Join(racine, chemin)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if cible != "" {
			if err := os.Symlink(cible, p); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDetecterPorts(t *testing.T) {
	racine := t.TempDir()
	arbo(t, racine, map[string]string{
		"dev/ttyUSB0": "",
		"dev/ttyACM0": "",
		"dev/serial/by-id/usb-FTDI_FT232R_USB_UART_A50285BI-if00-port0": "../../ttyUSB0",
	})
	ports, err := DetecterPorts(racine)
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 2 {
		t.Fatalf("%d ports : %+v", len(ports), ports)
	}
	p := ports[0]
	if p.Cle != "usb-FTDI_FT232R_USB_UART_A50285BI-if00-port0" || p.Serie != "A50285BI" || p.Nom != "FTDI FT232R USB UART" {
		t.Fatalf("premier port %+v", p)
	}
	if p.Chemin != filepath.Join(racine, "dev/serial/by-id/usb-FTDI_FT232R_USB_UART_A50285BI-if00-port0") {
		t.Fatalf("chemin %q", p.Chemin)
	}
	q := ports[1]
	if q.Cle != "/dev/ttyACM0" || q.Nom != "ttyACM0" || q.Chemin != filepath.Join(racine, "dev/ttyACM0") || q.Serie != "" {
		t.Fatalf("second port %+v", q)
	}
}

func TestDetecterPortsLienMort(t *testing.T) {
	racine := t.TempDir()
	arbo(t, racine, map[string]string{
		"dev/serial/by-id/usb-FTDI_FT232R_USB_UART_A50285BI-if00-port0": "../../ttyUSB0",
		"dev/ttyUSB1": "/inexistant/pts/9",
	})
	ports, err := DetecterPorts(racine)
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 0 {
		t.Fatalf("liens morts détectés : %+v", ports)
	}
}

func TestDetecterPortsRacineVide(t *testing.T) {
	ports, err := DetecterPorts(t.TempDir())
	if err != nil || len(ports) != 0 {
		t.Fatalf("ports=%+v err=%v", ports, err)
	}
}

func TestIDsStables(t *testing.T) {
	a := PortDetecte{Cle: "usb-FTDI_FT232R_USB_UART_A50285BI-if00-port0"}
	b := PortDetecte{Cle: "usb-Prolific_PL2303_0001-if00-port0"}
	c := PortDetecte{Cle: "usb-Silicon_Labs_CP2102_0042-if00-port0"}

	ids := AttribuerIDs([]PortDetecte{a, b}, nil)
	if ids[a.Cle] != "console1" || ids[b.Cle] != "console2" {
		t.Fatalf("premiers IDs %v", ids)
	}
	// a rebranché ailleurs : même clé by-id, même ID ; b absent ; c nouveau.
	ids = AttribuerIDs([]PortDetecte{c, a}, ids)
	if ids[a.Cle] != "console1" || ids[b.Cle] != "console2" || ids[c.Cle] != "console3" {
		t.Fatalf("IDs après rebranchement %v", ids)
	}
	d := PortDetecte{Cle: "/dev/ttyACM0"}
	ids2 := AttribuerIDs([]PortDetecte{d}, ids)
	if ids2[d.Cle] != "console4" {
		t.Fatalf("ID réattribué : %v", ids2)
	}
	if len(ids) != 3 {
		t.Fatalf("connus modifiés : %v", ids)
	}
}
