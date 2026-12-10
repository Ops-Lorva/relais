package scripts

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/i18n/i18ntest"
)

// VerifierTraductions: each message, produced by the real code, is
// translated into English and Spanish (text changed, no raw key) and reads
// back identically in French.
func verifierTraductions(t *testing.T, e *i18n.Erreurs, messages []string) {
	t.Helper()
	if len(messages) == 0 {
		t.Fatal("aucun message")
	}
	for _, m := range messages {
		for _, l := range []string{"en", "es"} {
			if g := e.Traduire(l, m); g == m || strings.Contains(g, "scripts.") || strings.Contains(g, "sources.") {
				t.Errorf("%s non traduit : %q → %q", l, m, g)
			}
		}
		if g := e.Traduire("fr", m); g != m {
			t.Errorf("fr : %q → %q", m, g)
		}
	}
}

// lignes returns the lines of err's message, which must exist.
func lignes(t *testing.T, err error) []string {
	t.Helper()
	if err == nil {
		t.Fatal("erreur attendue")
	}
	return strings.Split(err.Error(), "\n")
}

// TestFautesManifesteTraduites: each fault of manifeste.Lire and
// RolesRetires has its translation.
func TestFautesManifesteTraduites(t *testing.T) {
	var messages []string
	for _, y := range []string{
		"nom: [",
		`public: tous
besoin: [ciel]
executable: ../x.sh
duree_max: bientôt
parametres:
  - type: texte
  - id: a
    type: inconnu
  - id: a
    type: choix
  - id: B
    type: nombre
    min: 5
    max: 1
  - id: c
    type: texte
    source: ciel
roles: [inventaire, inventaire, pirate]
familles: [cisco-ios, x]
`,
		"nom: X\npublic: client\nroles: [inventaire]\n",
	} {
		_, err := LireManifeste([]byte(y))
		messages = append(messages, lignes(t, err)...)
	}
	m, err := LireManifeste([]byte("nom: X\npublic: client\nroles: [inventaire-stockage]\nfamilles: [cisco-ios]\n"))
	if err != nil {
		t.Fatal(err)
	}
	messages = append(messages, lignes(t, m.RolesRetires())...)
	if len(messages) < 17 {
		t.Fatalf("%d fautes seulement :\n%s", len(messages), strings.Join(messages, "\n"))
	}
	verifierTraductions(t, Erreurs, messages)
}

// TestRefusImportTraduits: each refusal of an imported archive has its
// translation.
func TestRefusImportTraduits(t *testing.T) {
	d := apptest.Deps(t)
	run := entree{"poe/run.sh", "#!/bin/sh\n"}
	poe := entree{"poe/relais.yaml", manifestePoE}
	var messages []string
	refuse := func(z []byte, taille int64) {
		t.Helper()
		if taille == 0 {
			taille = int64(len(z))
		}
		_, err := Importer(context.Background(), d, bytes.NewReader(z), taille, 0)
		var ea *ErrArchive
		if !errors.As(err, &ea) {
			t.Fatalf("refus attendu : %v", err)
		}
		messages = append(messages, lignes(t, err)...)
	}
	borner := func(v *int64, n int64) func() {
		vieux := *v
		*v = n
		return func() { *v = vieux }
	}

	refuse(archivePoE(t), TailleMaxArchive+1)
	refuse([]byte("pas un zip"), 0)
	refuse(archive(t, poe, entree{"poe/autre.sh", ""}), 0)
	refuse(archive(t, entree{"relais.yaml", strings.Replace(manifestePoE, "Reset ports PoE", `"***"`, 1)}, entree{"run.sh", ""}), 0)
	long := strings.Repeat("a", slugMax+1)
	refuse(archive(t, entree{long + "/relais.yaml", manifestePoE}, entree{long + "/run.sh", ""}), 0)
	vieux := maxEntrees
	maxEntrees = 1
	refuse(archive(t, poe, run), 0)
	maxEntrees = vieux
	refuse(archive(t, poe, run, entree{"../evil.sh", ""}), 0)
	refuse(archive(t, entree{"poe/run.sh", ""}), 0)
	refuse(archive(t, entree{"a/relais.yaml", manifestePoE}, entree{"b/run.sh", ""}), 0)
	refuse(archive(t, entree{"relais.yaml", "nom: X\npublic: client\nroles: [inventaire-stockage]\nfamilles: [cisco-ios]\n"}, entree{"run.sh", ""}), 0)
	defer borner(&maxDecompresse, 1<<10)()
	refuse(archive(t, poe, run, entree{"poe/gros", strings.Repeat("0", 2<<10)}), 0)
	defer borner(&maxManifeste, 10)()
	refuse(archivePoE(t), 0)

	// Symbolic link.
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	h := &zip.FileHeader{Name: "lien"}
	h.SetMode(os.ModeSymlink | 0o777)
	z.CreateHeader(h)
	z.Close()
	refuse(b.Bytes(), 0)

	// Entry whose CRC check fails.
	b.Reset()
	z = zip.NewWriter(&b)
	w, _ := z.CreateRaw(&zip.FileHeader{Name: "relais.yaml", Method: zip.Store, CRC32: crc32.ChecksumIEEE([]byte("autre")),
		CompressedSize64: uint64(len(manifestePoE)), UncompressedSize64: uint64(len(manifestePoE))})
	w.Write([]byte(manifestePoE))
	z.Close()
	refuse(b.Bytes(), 0)

	verifierTraductions(t, Erreurs, messages)
}

// TestFormatsImportDansLaTable: each import or manifest message written in
// the code is in the translation table: a message added without a
// translation makes this test fail.
func TestFormatsImportDansLaTable(t *testing.T) {
	formats := i18ntest.FormatsDErreur(t, []string{"import.go", "../manifeste/manifeste.go"}, "refus", "faute")
	connus := map[string]bool{}
	for _, e := range slices.Concat(ErreursManifeste, erreursImport) {
		connus[e.Format] = true
	}
	// ErrExiste and ErrIntrouvable are displayed by their key; "n°%d" names a
	// parameter without an id.
	verifierFormats(t, formats, connus, ErrExiste.Error(), ErrIntrouvable.Error(), "n°%d")
}

// verifierFormats: each format carrying text is known, except those of
// ignores (not kept error messages); a "%s : " prefix (path) is not part
// of it.
func verifierFormats(t *testing.T, formats []i18ntest.Cle, connus map[string]bool, ignores ...string) {
	t.Helper()
	if len(formats) == 0 {
		t.Fatal("aucun format relevé")
	}
	for _, f := range formats {
		if slices.Contains(ignores, f.Cle) || connus[f.Cle] || connus[strings.TrimPrefix(f.Cle, "%s : ")] {
			continue
		}
		texte := strings.NewReplacer("%s", "", "%v", "", "%q", "", "%d", "", "%w", "").Replace(f.Cle)
		if strings.IndexFunc(texte, unicode.IsLetter) >= 0 {
			t.Errorf("%s : %q sans traduction", f.Position, f.Cle)
		}
	}
}

// TestImportRefusDansLaLangue: the import screen renders the refusal in
// the importer's language.
func TestImportRefusDansLaLangue(t *testing.T) {
	d := apptest.Deps(t)
	admin := ajouterUtilisateur(t, d, "Bruno", "admin")
	z := archive(t, entree{"relais.yaml", "nom: X\npublic: client\nroles: [inventaire-stockage]\nfamilles: [cisco-ios]\n"}, entree{"run.sh", ""})
	for langue, veut := range map[string]string{
		"en": "Archive refused: roles: &#34;inventaire-stockage&#34; removed in 1.0.0",
		"es": "Archivo rechazado: roles: &#34;inventaire-stockage&#34; retirado en 1.0.0",
		"fr": "roles : &#34;inventaire-stockage&#34; retiré en 1.0.0",
	} {
		if corps := servir(d, apptest.EnLangue(requeteImport(t, z, admin), langue)).Body.String(); !strings.Contains(corps, veut) {
			t.Errorf("%s : %q absent :\n%s", langue, veut, corps)
		}
	}
}
