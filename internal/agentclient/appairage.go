package agentclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"golang.org/x/crypto/curve25519"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Appairer présente le code d'appairage au hub (POST /api/v1/pairing).
func Appairer(ctx context.Context, urlHub string, d agentproto.DemandeAppairage) (agentproto.ReponseAppairage, error) {
	var rep agentproto.ReponseAppairage
	corps, err := json.Marshal(d)
	if err != nil {
		return rep, err
	}
	url := strings.TrimRight(urlHub, "/") + "/api/v1/pairing"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(corps))
	if err != nil {
		return rep, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return rep, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return rep, err
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Erreur string `json:"erreur"`
		}
		if json.Unmarshal(b, &e) == nil && e.Erreur != "" {
			return rep, fmt.Errorf("appairage refusé (%d) : %s", res.StatusCode, e.Erreur)
		}
		return rep, fmt.Errorf("appairage refusé : %s", res.Status)
	}
	if err := json.Unmarshal(b, &rep); err != nil {
		return rep, fmt.Errorf("réponse d'appairage illisible : %w", err)
	}
	if rep.JetonAgent == "" || rep.URLAgent == "" {
		return rep, fmt.Errorf("réponse d'appairage incomplète")
	}
	return rep, nil
}

// NouvelleCleWG génère une paire X25519 au format WireGuard (base64).
func NouvelleCleWG() (privee, publique string, err error) {
	k := make([]byte, curve25519.ScalarSize)
	if _, err := rand.Read(k); err != nil {
		return "", "", err
	}
	k[0] &= 248
	k[31] = k[31]&127 | 64
	pub, err := curve25519.X25519(k, curve25519.Basepoint)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(k), base64.StdEncoding.EncodeToString(pub), nil
}

// EtatDepuisAppairage construit l'état local d'un boîtier appairé, avec
// sa clé WireGuard privée et les IDs de ports déjà donnés. Sans tunnel
// côté hub, url_agent est l'URL de secours.
func EtatDepuisAppairage(rep agentproto.ReponseAppairage, cleWGPrivee string, ports map[string]string) EtatLocal {
	e := EtatLocal{
		BoitierID: rep.BoitierID, Nom: rep.Nom, URLAgent: rep.URLAgent, Jeton: rep.JetonAgent,
		CleWGPrivee: cleWGPrivee, Ports: ports, URLSecours: rep.URLSecours,
	}
	if e.URLSecours == "" && rep.WireGuard == nil {
		e.URLSecours = rep.URLAgent
	}
	if rep.WireGuard != nil {
		e.Tunnel = &agentproto.Tunnel{
			IP: rep.IPTunnel, Reseau: rep.ReseauTunnel, WireGuard: *rep.WireGuard,
			URLAgent: rep.URLAgent, URLSecours: rep.URLSecours,
		}
	}
	return e
}
