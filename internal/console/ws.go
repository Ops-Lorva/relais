package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/ui"
)

const (
	intervallePing = 30 * time.Second
	delaiEcriture  = 10 * time.Second
)

// commande est un message texte du navigateur.
type commande struct {
	T      string `json:"t"` // main | rendre | taille | break
	Cols   int    `json:"cols"`
	Lignes int    `json:"lignes"`
}

// terminal sert GET /ws/terminal?boitier=<id>&port=<port_id>[&cols=n&lignes=n] :
// cols et lignes, facultatifs, servent si le flux est ouvert par cette connexion.
func terminal(s *Salles) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := app.UtilisateurDe(r.Context())
		cible, ok, err := chercherCible(r, s.d, u)
		if err != nil {
			log.Printf("console: %s : %v", r.URL, err)
			ui.Erreur(w, r, http.StatusInternalServerError, "Erreur interne")
			return
		}
		if !ok {
			ui.Erreur(w, r, http.StatusNotFound, "Introuvable")
			return
		}
		if !s.d.Agents.EnLigne(cible.BoitierID) {
			ui.Erreur(w, r, http.StatusConflict, "Boîtier hors ligne")
			return
		}
		cols, lignes := dimension(r, "cols", 80), dimension(r, "lignes", 24)

		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()

		c, err := s.Rejoindre(cible, u, cols, lignes)
		if err != nil {
			fin, _ := json.Marshal(map[string]string{"t": "fin", "raison": err.Error()})
			ecrire(ctx, ws, websocket.MessageText, fin)
			ws.Close(websocket.StatusNormalClosure, "")
			return
		}
		defer c.Quitter()

		go func() {
			defer ws.CloseNow()
			ping := time.NewTicker(intervallePing)
			defer ping.Stop()
			for {
				select {
				case e, ouvert := <-c.Sortie():
					if !ouvert {
						ws.Close(websocket.StatusNormalClosure, "")
						return
					}
					typ := websocket.MessageText
					if e.Binaire {
						typ = websocket.MessageBinary
					}
					if ecrire(ctx, ws, typ, e.Donnees) != nil {
						return
					}
				case <-ping.C:
					pctx, annuler := context.WithTimeout(ctx, delaiEcriture)
					err := ws.Ping(pctx)
					annuler()
					if err != nil {
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()

		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				c.Taper(b)
				continue
			}
			var m commande
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			switch m.T {
			case "main":
				c.Main()
			case "rendre":
				c.Rendre()
			case "taille":
				c.Taille(m.Cols, m.Lignes)
			case "break":
				c.Break()
			}
		}
	}
}

func ecrire(ctx context.Context, ws *websocket.Conn, typ websocket.MessageType, b []byte) error {
	ctx, annuler := context.WithTimeout(ctx, delaiEcriture)
	defer annuler()
	return ws.Write(ctx, typ, b)
}

// chercherCible lit le boîtier et le port de la requête ; ok est faux si le
// boîtier n'existe pas, est révoqué ou n'est pas visible par u.
func chercherCible(r *http.Request, d *app.Deps, u *app.Utilisateur) (Cible, bool, error) {
	id, err := strconv.ParseInt(r.URL.Query().Get("boitier"), 10, 64)
	port := r.URL.Query().Get("port")
	if err != nil || port == "" {
		return Cible{}, false, nil
	}
	c := Cible{BoitierID: id, Port: port}
	var site *int64
	var nomPort sql.NullString
	err = d.DB.QueryRowContext(r.Context(), `SELECT b.nom, b.site_id, p.nom FROM boitiers b
		LEFT JOIN ports_console p ON p.boitier_id = b.id AND p.port_id = ?
		WHERE b.id = ? AND b.revoque_le IS NULL`, port, id).Scan(&c.Boitier, &site, &nomPort)
	if errors.Is(err, sql.ErrNoRows) {
		return Cible{}, false, nil
	}
	if err != nil {
		return Cible{}, false, err
	}
	if !auth.PeutVoirSite(u, site) {
		return Cible{}, false, nil
	}
	c.NomPort = port
	if nomPort.Valid && nomPort.String != "" {
		c.NomPort = nomPort.String
	}
	return c, true, nil
}

// dimension lit un entier de la requête entre 1 et 1000, sinon défaut.
func dimension(r *http.Request, nom string, defaut int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(nom))
	if err != nil || n <= 0 || n > 1000 {
		return defaut
	}
	return n
}
