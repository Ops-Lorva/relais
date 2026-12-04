package outils

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestFiltreInvalideRefuse(t *testing.T) {
	o, x, f := essai(t)
	x.refus = "invalide"
	_, err := o.Capturer(context.Background(), Capture{Interface: "eth0", Filtre: "port invalide", Duree: time.Minute})
	if !errors.Is(err, ErrInvalide) {
		t.Fatalf("filtre invalide : %v", err)
	}
	if x.nombre() != 1 || strings.Join(x.appels[0], " ") != "dumpcap -i eth0 -f port invalide -d" {
		t.Fatalf("vérification : %v", x.appels)
	}
	if f.nombre() != 0 {
		t.Fatalf("capture lancée malgré le filtre : %v", f.appels)
	}
	// Retour à la ligne ou caractère de contrôle : refusé sans rien lancer.
	for _, filtre := range []string{"port 22\n-w /etc/x", "port\x0022", strings.Repeat("a", 2000)} {
		if _, err := o.Capturer(context.Background(), Capture{Interface: "eth0", Filtre: filtre, Duree: time.Minute}); !errors.Is(err, ErrInvalide) {
			t.Fatalf("%q : %v", filtre, err)
		}
	}
	if x.nombre() != 1 || f.nombre() != 0 {
		t.Fatalf("commande lancée : %v %v", x.appels, f.appels)
	}
}

// TestFiltreInvalideSansErreur : dumpcap -d (4.4) sort en 0 sur un filtre
// invalide, sans code BPF : refusé avant toute tâche.
func TestFiltreInvalideSansErreur(t *testing.T) {
	o, x, f := essai(t)
	x.muet = "reboot"
	_, err := o.Capturer(context.Background(), Capture{Interface: "eth0", Filtre: "arp; reboot", Duree: time.Minute})
	if !errors.Is(err, ErrInvalide) {
		t.Fatalf("filtre invalide : %v", err)
	}
	if f.nombre() != 0 || len(o.Liste()) != 0 {
		t.Fatalf("capture lancée malgré le filtre : %v %v", f.appels, o.Liste())
	}
	// Un filtre valide passe.
	if _, err := o.Capturer(context.Background(), Capture{Interface: "eth0", Filtre: "arp", Duree: time.Minute}); err != nil {
		t.Fatal(err)
	}
}

func TestCaptureLimites(t *testing.T) {
	o, _, f := essai(t)
	ctx := context.Background()
	refus := []Capture{
		{Interface: "eth0", Duree: 16 * time.Minute},
		{Interface: "eth0", Duree: time.Minute, TailleMax: 201 << 20},
		{Interface: "eth0", Duree: -time.Second},
		{Interface: "lo", Duree: time.Minute},
		{Interface: "relais0", Duree: time.Minute},
		{Interface: "wg0", Duree: time.Minute},
		{Interface: "tun0", Duree: time.Minute},
		{Interface: "eth9", Duree: time.Minute},
		{Interface: "-w/etc/x", Duree: time.Minute},
	}
	for _, c := range refus {
		if _, err := o.Capturer(ctx, c); !errors.Is(err, ErrInvalide) {
			t.Fatalf("%+v : %v", c, err)
		}
	}
	if f.nombre() != 0 {
		t.Fatalf("capture lancée : %v", f.appels)
	}

	o.placeLibre = func(string) (uint64, uint64, error) { return 9, 100, nil }
	if _, err := o.Capturer(ctx, Capture{Interface: "eth0", Duree: time.Minute}); !errors.Is(err, ErrPlace) {
		t.Fatalf("place : %v", err)
	}
	o.placeLibre = func(string) (uint64, uint64, error) { return 10, 100, nil }

	o.maintenant = func() time.Time { return time.Date(2026, 12, 3, 15, 4, 5, 0, time.UTC) }
	id, err := o.Capturer(ctx, Capture{Interface: "eth0.20", Filtre: "port 22", Duree: 90 * time.Second, TailleMax: 3 << 20})
	if err != nil {
		t.Fatal(err)
	}
	_, r := attendre(t, o, id)
	fichier := filepath.Join(o.dossier, "captures", "20261203-150405-eth0.20.pcapng")
	attendu := []string{"dumpcap", "-q", "-i", "eth0.20", "-f", "port 22", "-a", "duration:90", "-a", "filesize:3072", "-w", fichier}
	if strings.Join(f.dernier(), "|") != strings.Join(attendu, "|") {
		t.Fatalf("commande\n %q\nattendu\n %q", f.dernier(), attendu)
	}
	if r.Type != "capture" || r.Fichier != "20261203-150405-eth0.20.pcapng" || r.Fin == 0 {
		t.Fatalf("%+v", r)
	}

	// Sans durée ni taille : les maximums, et jamais d'écrasement.
	if err := os.WriteFile(fichier, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err = o.Capturer(ctx, Capture{Interface: "eth0.20"})
	if err != nil {
		t.Fatal(err)
	}
	_, r = attendre(t, o, id)
	a := strings.Join(f.dernier(), " ")
	if !strings.Contains(a, "duration:900 ") || !strings.Contains(a, "filesize:204800 ") || strings.Contains(a, " -f ") {
		t.Fatalf("maximums : %s", a)
	}
	if !regexp.MustCompile(`^20261203-150405-eth0\.20-2\.pcapng$`).MatchString(r.Fichier) {
		t.Fatalf("fichier écrasé ? %q", r.Fichier)
	}
}

func TestUneCaptureALaFois(t *testing.T) {
	o, _, f := essai(t)
	f.bloquer = true
	ctx := context.Background()
	id, err := o.Capturer(ctx, Capture{Interface: "eth0", Duree: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Capturer(ctx, Capture{Interface: "wlan0", Duree: time.Minute}); !errors.Is(err, ErrOccupe) {
		t.Fatalf("deuxième capture : %v", err)
	}
	// Un scan reste possible pendant une capture.
	sc, err := o.Scanner(ctx, Scan{Profil: "decouverte", Cible: "192.0.2.0/24"})
	if err != nil {
		t.Fatalf("scan pendant la capture : %v", err)
	}
	if err := o.Arreter(id); err != nil {
		t.Fatal(err)
	}
	if _, r := attendre(t, o, id); r.Fin == 0 {
		t.Fatalf("capture non finie : %+v", r)
	}
	if err := o.Arreter(sc); err != nil {
		t.Fatal(err)
	}
	attendre(t, o, sc)
	if _, err := o.Capturer(ctx, Capture{Interface: "wlan0", Duree: time.Minute}); err != nil {
		t.Fatalf("capture après arrêt : %v", err)
	}
	// La liste garde la capture finie.
	var vue bool
	for _, r := range o.Liste() {
		vue = vue || r.ID == id
	}
	if !vue {
		t.Fatalf("liste : %+v", o.Liste())
	}
}

// TestNouveauAvecPlace : la mesure de place fournie remplace celle du
// disque (bancs d'intégration dont le disque est presque plein).
func TestNouveauAvecPlace(t *testing.T) {
	dossier := t.TempDir()
	o := NouveauAvecPlace(dossier, nil, func(string) (uint64, uint64, error) { return 1, 100, nil }).(*lanceur)
	if libre, total, err := o.placeLibre(dossier); libre != 1 || total != 100 || err != nil {
		t.Fatalf("place : %d/%d %v", libre, total, err)
	}
}
