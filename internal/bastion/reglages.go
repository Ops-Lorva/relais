package bastion

// "Rebond SSH" card of Settings → Network (/settings/network, tunnel
// package): state, fingerprint, published address and listening port.

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/tunnel"
	"github.com/Ops-Lorva/relais/internal/ui"
)

func init() { tunnel.Rebond = carte }

// Register mounts POST /settings/network/ssh (admin, elevation).
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("POST /settings/network/ssh", gerer(auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { changer(w, r, d) })))
}

// carte returns the "Rebond SSH" card.
func carte(ctx context.Context, d *app.Deps) (*tunnel.VueRebond, error) {
	p, err := LirePublication(ctx, d)
	if err != nil {
		return nil, err
	}
	v := &tunnel.VueRebond{Coupe: p.Coupe}
	if p.Coupe {
		return v, nil
	}
	pub, err := CleHote(ctx, d)
	if err != nil {
		return nil, err
	}
	v.Empreinte, v.Adresse, v.Port = ssh.FingerprintSHA256(pub), p.Adresse, p.Port
	if d.Rebond != nil {
		v.Ecoute = d.Rebond.Ecoute()
	}
	v.Defaut = p.AdresseDefaut
	if v.Defaut == "" && p.Adresse == "" {
		v.Defaut = p.Hote
	}
	return v, nil
}

// changer saves the listening port and the published address. A new port
// is opened before any write: if it does not open, nothing changes.
func changer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	avant, err := LirePublication(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if avant.Coupe {
		tunnel.Afficher(w, r, d, http.StatusConflict, i18n.TC(ctx, "bastion.reglages.coupe"))
		return
	}
	port, adresse := strings.TrimSpace(r.PostFormValue("port")), strings.TrimSpace(r.PostFormValue("adresse"))
	if !portValide(port) {
		tunnel.Afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "bastion.reglages.port_invalide"))
		return
	}
	if adresse != "" {
		if _, _, err := decouperAdresse(adresse); err != nil {
			tunnel.Afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "bastion.reglages.adresse_invalide"))
			return
		}
	}
	if d.Rebond != nil {
		if _, actuel, err := net.SplitHostPort(d.Rebond.Ecoute()); err == nil && actuel != port {
			hoteEcoute, _, _ := net.SplitHostPort(d.Cfg.SSHListen)
			if err := d.Rebond.Rouvrir(net.JoinHostPort(hoteEcoute, port)); err != nil {
				log.Printf("bastion: port %s : %v", port, err)
				tunnel.Afficher(w, r, d, http.StatusConflict, i18n.TC(ctx, "bastion.reglages.port_indisponible", port))
				return
			}
		}
	}
	if err := EnregistrerPublication(ctx, d, port, adresse); err != nil {
		if errors.Is(err, ErrPort) || errors.Is(err, ErrAdresse) {
			tunnel.Afficher(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "bastion.reglages.adresse_invalide"))
			return
		}
		erreurInterne(w, r, err)
		return
	}
	if port != avant.Port || adresse != avant.Adresse {
		u := app.UtilisateurDe(ctx)
		detail := "port " + avant.Port + " → " + port + ", " + ouDefaut(avant.Adresse) + " → " + ouDefaut(adresse)
		if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.ssh_settings_changed", detail); err != nil {
			log.Printf("bastion: journal : %v", err)
		}
		d.Evenements.Publier(evenements.Evenement{
			Type: evenements.ReglagesModifies, ActeurID: &u.ID, Acteur: u.Nom,
			Detail: map[string]string{"ssh_port": port, "ssh_adresse": adresse},
		})
	}
	http.Redirect(w, r, "/settings/network", http.StatusSeeOther)
}

// ouDefaut returns a, or "-" if a is empty (environment's address).
func ouDefaut(a string) string {
	if a == "" {
		return "-"
	}
	return a
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("bastion: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
