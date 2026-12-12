package journal

import (
	"encoding/json"
	"io"
	"log"
	"sync"
	"time"
)

// TypeCopie is the "type" field, always first, of the JSON lines copied
// out of the database: a log collector filters on it.
const TypeCopie = "relais.audit"

// copie is where each line of the log is copied, nil for nowhere (the
// tests). The hub sets the standard output unless RELAIS_AUDIT_STDOUT is
// false: a copy that survives the database, for a collector.
var copie struct {
	mu sync.Mutex
	w  io.Writer
}

// CopierVers sets where each line of the log is copied as JSON; nil stops
// the copy.
func CopierVers(w io.Writer) {
	copie.mu.Lock()
	copie.w = w
	copie.mu.Unlock()
}

// ligneCopie is a line of the log as copied. Its fields are those of the
// database: an action never puts a secret in its detail.
type ligneCopie struct {
	Type    string `json:"type"`
	Time    string `json:"time"`
	Action  string `json:"action"`
	ActorID *int64 `json:"actor_id"`
	Actor   string `json:"actor"`
	BoxID   *int64 `json:"box_id"`
	Detail  string `json:"detail"`
}

// copier writes the line to the copy, if any, in one write.
func copier(quand time.Time, acteurID *int64, acteur string, boitierID *int64, action, detail string) {
	copie.mu.Lock()
	defer copie.mu.Unlock()
	if copie.w == nil {
		return
	}
	b, err := json.Marshal(ligneCopie{Type: TypeCopie, Time: quand.UTC().Format(time.RFC3339), Action: action,
		ActorID: acteurID, Actor: acteur, BoxID: boitierID, Detail: detail})
	if err != nil {
		log.Printf("journal: copy: %v", err)
		return
	}
	copie.w.Write(append(b, '\n'))
}
