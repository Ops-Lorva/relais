package web

import (
	"net/http"
	"net/url"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// tailleDepotScript bounds the upload of a local script (the store
// refuses an archive over 20 MiB).
const tailleDepotScript = 21 << 20

// monterDepot mounts the upload of a local script and the publishing
// keys waiting for trust (technician).
func monterDepot(mux *http.ServeMux, p *pageScripts) {
	mux.HandleFunc("POST /scripts/deposer", technicien(p.deposer))
	mux.HandleFunc("GET /scripts/cles", technicien(p.cles))
	mux.HandleFunc("POST /scripts/cles/accepter", technicien(p.accepterCle))
}

// deposer receives a .zip archive, verified by the store (manifest, safe
// paths); the script stays local, unsigned, technician audience.
func (p *pageScripts) deposer(w http.ResponseWriter, r *http.Request, id local.Identite) {
	r.Body = http.MaxBytesReader(w, r.Body, tailleDepotScript)
	mr, err := r.MultipartReader()
	if err != nil {
		p.refuserListe(w, r, http.StatusBadRequest, "box.scripts.deposit.error", "")
		return
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			p.refuserListe(w, r, http.StatusBadRequest, "box.scripts.deposit.error", "")
			return
		}
		if part.FormName() != "archive" {
			continue
		}
		s, err := p.moteur().DeposerLocal(id.Identifiant, part)
		if err != nil {
			p.refuserListe(w, r, http.StatusUnprocessableEntity, "box.scripts.deposit.refused", err.Error())
			return
		}
		p.a.s.Journal(id, "scripts.deposer", s.Slug+" "+s.Version)
		http.Redirect(w, r, "/scripts?ok=depot", http.StatusSeeOther)
		return
	}
}

// refuserListe redisplays the list of scripts with a refusal.
func (p *pageScripts) refuserListe(w http.ResponseWriter, r *http.Request, code int, cle, detail string) {
	d := p.donneesTechnicien()
	p.a.afficher(w, r, "scripts", Page{Titre: "box.scripts.title", Nav: "scripts", Donnees: d,
		Message: i18n.T(langueDe(r), cle, detail), Erreur: true, Code: code})
}

// cleVue is a pending key, readable time.
type cleVue struct {
	scripts.Cle
	Recue string
}

func (p *pageScripts) cles(w http.ResponseWriter, r *http.Request, _ local.Identite) {
	p.afficherCles(w, r, http.StatusOK, "")
}

func (p *pageScripts) afficherCles(w http.ResponseWriter, r *http.Request, code int, message string) {
	var l []cleVue
	for _, c := range p.moteur().ClesEnAttente() {
		l = append(l, cleVue{c, heure(c.Recue)})
	}
	p.a.afficher(w, r, "cles", Page{Titre: "box.scripts.keys.title", Nav: "scripts", Donnees: l,
		Message: message, Erreur: message != "", Code: code})
}

// accepterCle makes trusted the key with the posted fingerprint, after
// comparison by the technician with the one displayed on the hub.
func (p *pageScripts) accepterCle(w http.ResponseWriter, r *http.Request, id local.Identite) {
	empreinte := r.PostFormValue("empreinte")
	if err := p.moteur().AccepterCle(id.Identifiant, empreinte); err != nil {
		p.afficherCles(w, r, http.StatusUnprocessableEntity, i18n.T(langueDe(r), "box.scripts.keys.error"))
		return
	}
	p.a.s.Journal(id, "scripts.accepter_cle", empreinte)
	http.Redirect(w, r, "/scripts?ok=cle&empreinte="+url.QueryEscape(empreinte), http.StatusSeeOther)
}
