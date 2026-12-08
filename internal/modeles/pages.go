package modeles

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// trouvees : le plus de marques qu'une recherche affiche.
const trouvees = 12

func gerer(h http.HandlerFunc) http.HandlerFunc { return auth.Droit(h, droits.ReglagesGerer) }

// Register monte la page des marques suivies.
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /settings/models", gerer(func(w http.ResponseWriter, r *http.Request) { afficher(w, r, d, http.StatusOK, "") }))
	mux.HandleFunc("POST /settings/models/follow", gerer(func(w http.ResponseWriter, r *http.Request) {
		agir(w, r, d, Suivre)
	}))
	mux.HandleFunc("POST /settings/models/unfollow", gerer(func(w http.ResponseWriter, r *http.Request) {
		agir(w, r, d, NePlusSuivre)
	}))
}

type vuePage struct {
	Q        string
	Trouvees []Marque
	Suivies  []Marque
	MajLe    int64
}

func afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string) {
	ctx := r.Context()
	// Première visite : la liste des marques n'a encore jamais été lue.
	if MarquesLe(ctx, d) == 0 {
		if err := RafraichirMarques(ctx, d); err != nil {
			log.Printf("modeles: marques : %v", err)
			if message == "" {
				code, message = http.StatusBadGateway, i18n.TC(ctx, "models.error.unreachable")
			}
		}
	}
	v := vuePage{Q: r.FormValue("q"), MajLe: MarquesLe(ctx, d)}
	var err error
	if v.Suivies, err = Suivies(ctx, d); err == nil {
		v.Trouvees, err = Chercher(ctx, d, v.Q, trouvees)
	}
	if err != nil {
		log.Printf("modeles: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	ui.Afficher(w, r, gabarits, "modeles", ui.Page{Code: code, Titre: i18n.TC(ctx, "ui.settings.models"), Nav: "reglages", Donnees: v, Message: message})
}

func agir(w http.ResponseWriter, r *http.Request, d *app.Deps, f func(context.Context, *app.Deps, string) error) {
	err := f(r.Context(), d, r.PostFormValue("marque"))
	switch {
	case errors.Is(err, ErrIntrouvable):
		afficher(w, r, d, http.StatusBadRequest, i18n.TC(r.Context(), "models.error.brand"))
	case errors.Is(err, ErrInjoignable):
		log.Printf("modeles: %v", err)
		afficher(w, r, d, http.StatusBadGateway, i18n.TC(r.Context(), "models.error.unreachable"))
	case err != nil:
		log.Printf("modeles: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
	default:
		http.Redirect(w, r, "/settings/models", http.StatusSeeOther)
	}
}
