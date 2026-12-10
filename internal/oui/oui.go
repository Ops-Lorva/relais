// Package oui names the manufacturer of a MAC address from the IEEE's
// public registry of prefixes (MA-L). The hub keeps a copy of it in
// RELAIS_DATA_DIR/oui/oui.csv, downloaded from RELAIS_OUI_URL when it is
// missing or more than thirty days old. Only the list is requested: no
// MAC address leaves the hub.
package oui

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// URLParDefaut is the IEEE's MA-L registry, in CSV format.
	URLParDefaut = "https://standards-oui.ieee.org/oui/oui.csv"
	// Sans: value of RELAIS_OUI_URL that turns the download off.
	Sans = "off"

	tailleMax = 32 << 20
	ageMax    = 30 * 24 * time.Hour
	// entreesMin: below it, the received file is not the registry.
	entreesMin = 1000
)

var (
	mu   sync.RWMutex
	base map[string]string
)

// Fabricant returns the organisation the MAC address's prefix is assigned
// to, empty if it is unknown or the database absent.
func Fabricant(mac string) string {
	m, err := net.ParseMAC(strings.TrimSpace(mac))
	if err != nil || len(m) != 6 {
		return ""
	}
	mu.RLock()
	defer mu.RUnlock()
	return base[fmt.Sprintf("%02X%02X%02X", m[0], m[1], m[2])]
}

// Connus returns the number of prefixes in the database.
func Connus() int {
	mu.RLock()
	defer mu.RUnlock()
	return len(base)
}

// lire reads the CSV registry: Registry, Assignment, Organization Name, …
func lire(r io.Reader) (map[string]string, error) {
	c := csv.NewReader(r)
	c.FieldsPerRecord = -1
	c.LazyQuotes = true
	m := map[string]string{}
	for {
		l, err := c.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(l) < 3 || l[0] != "MA-L" || len(l[1]) != 6 {
			continue
		}
		m[strings.ToUpper(l[1])] = strings.TrimSpace(l[2])
	}
	if len(m) < entreesMin {
		return nil, fmt.Errorf("oui : %d préfixes seulement, ce n'est pas le registre", len(m))
	}
	return m, nil
}

// Charger replaces the database with the registry read; returns the number of prefixes.
func Charger(r io.Reader) (int, error) {
	m, err := lire(r)
	if err != nil {
		return 0, err
	}
	mu.Lock()
	base = m
	mu.Unlock()
	return len(m), nil
}

func chargerFichier(chemin string) (int, error) {
	f, err := os.Open(chemin)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return Charger(f)
}

// telecharger writes the URL's registry into chemin, after reading it in
// full: a truncated file or something other than a registry replaces
// nothing.
func telecharger(url, chemin string) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "relais-hub")
	res, err := (&http.Client{Timeout: 3 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("oui : %s répond %d", url, res.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(chemin), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(chemin), ".oui-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(res.Body, tailleMax+1))
	if errc := tmp.Close(); err == nil {
		err = errc
	}
	if err == nil && n > tailleMax {
		err = errors.New("oui : registre trop gros")
	}
	if err != nil {
		return err
	}
	f, err := os.Open(tmp.Name())
	if err != nil {
		return err
	}
	_, err = lire(f)
	f.Close()
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), chemin)
}

var demarrage sync.Once

// Demarrer loads the copy of the registry kept under donnees, then, in the
// background, downloads it from the URL when it is missing or has aged,
// and rechecks every day. An empty URL or Sans: no download. apres, if
// given, is called after each successful load.
func Demarrer(donnees, url string, apres func()) {
	demarrage.Do(func() {
		chemin := filepath.Join(donnees, "oui", "oui.csv")
		charger := func() bool {
			n, err := chargerFichier(chemin)
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					log.Printf("oui: %v", err)
				}
				return false
			}
			log.Printf("oui: %d préfixes de fabricants", n)
			if apres != nil {
				apres()
			}
			return true
		}
		charge := charger()
		if url == "" || url == Sans {
			return
		}
		go func() {
			for {
				info, err := os.Stat(chemin)
				if err != nil || !charge || time.Since(info.ModTime()) > ageMax {
					if err := telecharger(url, chemin); err != nil {
						log.Printf("oui: téléchargement : %v", err)
					} else {
						charge = charger()
					}
				}
				time.Sleep(24 * time.Hour)
			}
		}()
	})
}
