package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Console : la page sert terminal.js du hub (internal/statique), qui
// ouvre /ws/terminal ; même protocole que le hub : octets en binaire,
// commandes {"t":"main|rendre|taille|break"}, états {"t":"etat"} et
// {"t":"fin"} en texte.
const (
	delaiEcritureWS = 10 * time.Second
	// pasClavier : le clavier peut changer de main depuis le hub ; l'état
	// est relu à ce rythme.
	pasClavier = time.Second
)

func monterConsole(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /console", technicien(a.pageConsole))
	mux.HandleFunc("GET /ws/terminal", technicien(a.terminal))
}

type donneesConsole struct {
	Ports []agentproto.Port
	Port  *agentproto.Port // choisi
}

func (a *appli) pageConsole(w http.ResponseWriter, r *http.Request, id local.Identite) {
	var d donneesConsole
	for _, p := range a.s.Etat().Ports {
		if p.Adaptateur {
			d.Ports = append(d.Ports, p)
		}
	}
	choisi := r.URL.Query().Get("port")
	if choisi == "" && len(d.Ports) == 1 {
		choisi = d.Ports[0].ID
	}
	for i := range d.Ports {
		if d.Ports[i].ID == choisi {
			d.Port = &d.Ports[i]
		}
	}
	a.afficher(w, r, "console", Page{Titre: "box.console.title", Nav: "console", Donnees: d})
}

type commandeTerminal struct {
	T      string `json:"t"`
	Cols   int    `json:"cols"`
	Lignes int    `json:"lignes"`
}

// terminal sert GET /ws/terminal?port=<id>[&cols=n&rows=n] : la console
// du port, partagée avec le hub. Seul le détenteur du clavier écrit.
func (a *appli) terminal(w http.ResponseWriter, r *http.Request, id local.Identite) {
	q := r.URL.Query()
	port := q.Get("port")
	if port == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	term, err := a.s.Console(id, port, dimension(q.Get("cols"), 80), dimension(q.Get("rows"), 24))
	if err != nil {
		http.Error(w, i18n.T(langueDe(r), "box.console.error.open", err.Error()), http.StatusNotFound)
		return
	}
	defer term.Close()
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	moiTexte, autreTexte := i18n.T(langueDe(r), "box.console.keyboard.mine"), i18n.T(langueDe(r), "box.console.keyboard.other")
	ctx, fin := context.WithCancel(r.Context())
	defer fin()

	envoyerEtat := func(moi bool) error {
		texte := autreTexte
		if moi {
			texte = moiTexte
		}
		b, _ := json.Marshal(map[string]any{"t": "etat", "moi": moi, "texte": texte})
		return ecrireWS(ctx, ws, websocket.MessageText, b)
	}
	// Sortie de l'équipement vers le navigateur.
	go func() {
		defer fin()
		b := make([]byte, 4096)
		for {
			n, err := term.Read(b)
			if n > 0 && ecrireWS(ctx, ws, websocket.MessageBinary, b[:n]) != nil {
				return
			}
			if err != nil {
				m, _ := json.Marshal(map[string]string{"t": "fin"})
				ecrireWS(ctx, ws, websocket.MessageText, m)
				ws.Close(websocket.StatusNormalClosure, "")
				return
			}
		}
	}()
	// Le clavier peut changer de main ailleurs (hub) : l'état suit.
	moi := term.Clavier()
	if envoyerEtat(moi) != nil {
		return
	}
	changements := make(chan bool, 1)
	go func() {
		tic := time.NewTicker(pasClavier)
		defer tic.Stop()
		dernier := moi
		for {
			select {
			case <-ctx.Done():
				return
			case <-tic.C:
				if c := term.Clavier(); c != dernier {
					dernier = c
					select {
					case changements <- c:
					default:
					}
				}
			}
		}
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case c := <-changements:
				if envoyerEtat(c) != nil {
					return
				}
			}
		}
	}()

	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageBinary {
			if term.Clavier() {
				term.Write(b)
			}
			continue
		}
		var c commandeTerminal
		if json.Unmarshal(b, &c) != nil {
			continue
		}
		switch c.T {
		case "main":
			term.PrendreLaMain()
		case "rendre":
			term.RendreLaMain()
		case "taille":
			if term.Clavier() {
				term.Taille(dimension(strconv.Itoa(c.Cols), 80), dimension(strconv.Itoa(c.Lignes), 24))
			}
		case "break":
			if term.Clavier() {
				term.Break()
				a.s.Journal(id, "console.break", port)
			}
		}
		if envoyerEtat(term.Clavier()) != nil {
			return
		}
	}
}

func ecrireWS(ctx context.Context, ws *websocket.Conn, typ websocket.MessageType, b []byte) error {
	ctx, fin := context.WithTimeout(ctx, delaiEcritureWS)
	defer fin()
	return ws.Write(ctx, typ, b)
}

// dimension lit un entier entre 1 et 1000, sinon defaut.
func dimension(s string, defaut int) int {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || n > 1000 {
		return defaut
	}
	return n
}
