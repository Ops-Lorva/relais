package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// tampon is a writer safe for concurrent use.
type tampon struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *tampon) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.Write(p)
}

// TestCopieSortieStandard: with a copy set, each line of the log is also
// written as one JSON line with a stable type, an RFC 3339 time, the
// action, the actor, the box and the detail; without, nothing.
func TestCopieSortieStandard(t *testing.T) {
	ctx := context.Background()
	db := base(t)
	if _, err := db.ExecContext(ctx, `INSERT INTO boitiers (id, nom, cree_le) VALUES (4, 'Relais-04', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := Ecrire(ctx, db, nil, "système", nil, "journal.before", ""); err != nil {
		t.Fatal(err)
	}
	var out tampon
	CopierVers(&out)
	t.Cleanup(func() { CopierVers(nil) })
	boitier := int64(4)
	if err := Ecrire(ctx, db, nil, "Relais-04", &boitier, "journal.web_opened", "192.168.1.10\nforged"); err != nil {
		t.Fatal(err)
	}
	if _, err := EcrireEchec(ctx, db, nil, "", nil, "journal.login_failed", "192.0.2.1 · x", "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	lignes := strings.Split(strings.TrimSuffix(out.b.String(), "\n"), "\n")
	if len(lignes) != 2 {
		t.Fatalf("%d lignes : %q", len(lignes), out.b.String())
	}
	var l struct {
		Type, Time, Action, Actor, Detail string
		ActorID                           *int64 `json:"actor_id"`
		BoxID                             *int64 `json:"box_id"`
	}
	if err := json.Unmarshal([]byte(lignes[0]), &l); err != nil {
		t.Fatal(err)
	}
	if _, err := time.Parse(time.RFC3339, l.Time); err != nil {
		t.Errorf("time %q", l.Time)
	}
	if l.Type != "relais.audit" || l.Action != "journal.web_opened" || l.Actor != "Relais-04" || l.BoxID == nil || *l.BoxID != 4 ||
		l.ActorID != nil || l.Detail != "192.168.1.10\nforged" {
		t.Errorf("ligne %+v", l)
	}
	if !strings.HasPrefix(lignes[0], `{"type":"relais.audit",`) {
		t.Errorf("préfixe %q", lignes[0])
	}
}
