package web

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

func envoi(t *testing.T, nom string, contenu []byte) (*bytes.Buffer, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	fw, err := mw.CreateFormFile("fichier", nom)
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(contenu)
	mw.Close()
	return &b, mw.FormDataContentType()
}

func TestEnvoiFichier(t *testing.T) {
	f := &local.Faux{}
	h := Nouveau(f, t.TempDir())
	corps, typ := envoi(t, "config-sw1.txt", []byte("hostname sw1\n"))
	w := demander(t, h, "POST", "/fichiers/echange", corps, typ)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/fichiers" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if string(f.Contenus["echange"]["config-sw1.txt"]) != "hostname sw1\n" {
		t.Fatalf("contenus %v", f.Contenus)
	}
	// A path in the name does not leave echange/.
	corps, typ = envoi(t, "../../etc/passwd", []byte("x"))
	if w := demander(t, h, "POST", "/fichiers/echange", corps, typ); w.Code != http.StatusSeeOther {
		t.Fatalf("%d", w.Code)
	}
	if _, ok := f.Contenus["echange"]["passwd"]; !ok {
		t.Fatalf("contenus %v", f.Contenus["echange"])
	}
	// Never an overwrite.
	corps, typ = envoi(t, "config-sw1.txt", []byte("autre"))
	if w := demander(t, h, "POST", "/fichiers/echange", corps, typ); w.Code != http.StatusConflict {
		t.Fatalf("%d", w.Code)
	}
	if string(f.Contenus["echange"]["config-sw1.txt"]) != "hostname sw1\n" {
		t.Fatal("fichier écrasé")
	}
	// Without a name: refused.
	corps, typ = envoi(t, "", []byte("x"))
	if w := demander(t, h, "POST", "/fichiers/echange", corps, typ); w.Code != http.StatusBadRequest {
		t.Fatalf("%d", w.Code)
	}
	// The page lists the drop and offers the upload.
	page := demander(t, h, "GET", "/fichiers", nil, "").Body.String()
	contient(t, page, `href="/fichiers/echange/config-sw1.txt"`, `enctype="multipart/form-data"`, `action="/fichiers/echange"`)
}

func TestTelechargementCapture(t *testing.T) {
	f := &local.Faux{Contenus: map[string]map[string][]byte{
		"captures": {"eth0-20261203.pcapng": []byte("\x0a\x0d\x0d\x0apcap")},
		"depots":   {"ios.bin": []byte("image")},
	}}
	h := Nouveau(f, t.TempDir())
	page := demander(t, h, "GET", "/fichiers", nil, "").Body.String()
	contient(t, page, `href="/fichiers/captures/eth0-20261203.pcapng"`, `href="/fichiers/depots/ios.bin"`)
	w := demander(t, h, "GET", "/fichiers/captures/eth0-20261203.pcapng", nil, "")
	if w.Code != http.StatusOK || w.Body.String() != "\x0a\x0d\x0d\x0apcap" {
		t.Fatalf("%d %q", w.Code, w.Body)
	}
	if got := w.Header().Get("Content-Disposition"); got != `attachment; filename=eth0-20261203.pcapng` {
		t.Fatalf("Content-Disposition %q", got)
	}
	if w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("en-têtes %v", w.Header())
	}
	for _, c := range []string{"/fichiers/captures/absent.pcapng", "/fichiers/etc/passwd"} {
		if w := demander(t, h, "GET", c, nil, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s : %d", c, w.Code)
		}
	}
	// Only echange/ receives files.
	corps, typ := envoi(t, "x.pcapng", []byte("x"))
	if w := demander(t, h, "POST", "/fichiers/captures", corps, typ); w.Code != http.StatusMethodNotAllowed && w.Code != http.StatusNotFound {
		t.Fatalf("%d", w.Code)
	}
}

// TestLibelleDepots: the depots folder receives what devices write over
// TFTP, not the files prepared by the hub.
func TestLibelleDepots(t *testing.T) {
	for langue, attendu := range map[string]string{"fr": "Dépôts des équipements", "en": "Device uploads", "es": "Subidas de los equipos"} {
		if got := i18n.T(langue, "box.files.folder.depots"); got != attendu {
			t.Errorf("%s : %q", langue, got)
		}
	}
}
