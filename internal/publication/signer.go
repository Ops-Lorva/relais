package publication

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// ErrIntrouvable: script unknown or removed from the catalog.
var ErrIntrouvable = errors.New("publication: script introuvable")

// ErrNomScript: slug or version the box would refuse (patterns of its
// store).
var ErrNomScript = errors.New("publication: nom ou version de script refusé par les boîtiers")

// tailleMaxArchive bounds the read of an archive (scripts.TailleMaxArchive).
const tailleMaxArchive = 20 << 20

// Patterns of the box's store (internal/agent/scripts).
var (
	motifSlug    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	motifVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_~-]{0,63}$`)
)

// script is a script version of the catalog, with its archive.
type script struct {
	ID                    int64
	Slug, Version, Public string
	Nom, chemin           string
}

// lireScript returns non-removed script id, ErrIntrouvable otherwise.
func lireScript(ctx context.Context, d *app.Deps, id int64) (script, error) {
	var s script
	err := d.DB.QueryRowContext(ctx, `SELECT id, IFNULL(slug, ''), IFNULL(version, ''), IFNULL(public, ''), IFNULL(nom, ''), IFNULL(chemin, '')
		FROM scripts WHERE id = ? AND retire_le IS NULL`, id).Scan(&s.ID, &s.Slug, &s.Version, &s.Public, &s.Nom, &s.chemin)
	if errors.Is(err, sql.ErrNoRows) || err == nil && s.chemin == "" {
		return script{}, ErrIntrouvable
	}
	return s, err
}

// archive reads the script's archive in clear.
func (s script) archive(d *app.Deps) ([]byte, error) {
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(s.chemin)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	clair, err := d.Cles.Lecteur(f)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(clair, tailleMaxArchive+1))
	if err != nil {
		return nil, err
	}
	if len(b) > tailleMaxArchive {
		return nil, errors.New("publication: archive de plus de 20 Mio")
	}
	return b, nil
}

// ChargeScript returns the payload to sign of script id
// (relais-script-v1) and its published description, without a signature.
func ChargeScript(ctx context.Context, d *app.Deps, id int64) ([]byte, agentproto.ScriptPublie, error) {
	s, err := lireScript(ctx, d, id)
	if err != nil {
		return nil, agentproto.ScriptPublie{}, err
	}
	if !motifSlug.MatchString(s.Slug) || !motifVersion.MatchString(s.Version) || strings.Contains(s.Version, "..") {
		return nil, agentproto.ScriptPublie{}, ErrNomScript
	}
	b, err := s.archive(d)
	if err != nil {
		return nil, agentproto.ScriptPublie{}, err
	}
	h := sha256.Sum256(b)
	p := agentproto.ScriptPublie{Slug: s.Slug, Version: s.Version, SHA256: hex.EncodeToString(h[:]), Public: s.Public, Taille: int64(len(b))}
	return signature.ChargeScript(s.Slug, s.Version, h[:]), p, nil
}

// signer signs script id with the active key: by the hub (SignerCharge)
// or by a pasted, verified signature (offline key, or hub key signed with
// relais-sign). Nothing is kept on failure.
func signer(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, phrase, collee string) error {
	if _, err := CleActive(ctx, d); err != nil {
		return err
	}
	charge, p, err := ChargeScript(ctx, d, id)
	if err != nil {
		return err
	}
	s, err := SignerCharge(ctx, d, charge, phrase, collee)
	if err != nil {
		return err
	}
	h := sha256.Sum256(charge)
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_par, signe_le, sha256, taille)
		VALUES ('script', ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, s.CleID, hex.EncodeToString(h[:]), s.Signature, s.HorsLigne, u.ID, time.Now().Unix(), p.SHA256, p.Taille); err != nil {
		return err
	}
	journaliser(ctx, d, u, nil, "publication.audit.signed", p.Slug+" "+p.Version+" · "+s.CleID)
	return nil
}

// requeteSignes reads the last signature of each non-removed script.
const requeteSignes = `SELECT s.id, s.slug, s.version, IFNULL(s.public, ''), g.sha256, IFNULL(g.taille, 0), g.signature, g.cle_id
	FROM scripts s JOIN signatures g ON g.type = 'script' AND g.objet_id = s.id AND g.sha256 IS NOT NULL
	AND g.id = (SELECT MAX(id) FROM signatures WHERE type = 'script' AND objet_id = s.id AND sha256 IS NOT NULL)
	WHERE s.retire_le IS NULL`

func scannerSigne(sc interface{ Scan(...any) error }) (int64, agentproto.ScriptPublie, error) {
	var id int64
	var p agentproto.ScriptPublie
	err := sc.Scan(&id, &p.Slug, &p.Version, &p.Public, &p.SHA256, &p.Taille, &p.Signature, &p.CleID)
	return id, p, err
}

// ScriptSigne returns the signed description of version scriptID, to put
// into agentproto.ExecutionLancer.Script: its last signature. ErrNonSigne
// without a signature, ErrIntrouvable for a script unknown or removed
// from the catalog. Used by internal/executions.
func ScriptSigne(ctx context.Context, d *app.Deps, scriptID int64) (agentproto.ScriptPublie, error) {
	_, p, err := scannerSigne(d.DB.QueryRowContext(ctx, requeteSignes+` AND s.id = ?`, scriptID))
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := lireScript(ctx, d, scriptID); err != nil {
			return agentproto.ScriptPublie{}, err
		}
		return agentproto.ScriptPublie{}, ErrNonSigne
	}
	return p, err
}
