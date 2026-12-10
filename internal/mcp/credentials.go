package mcp

import (
	"context"
	"encoding/json"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/identifiants"
)

// credentialItem is a vault credential as a model sees it: its id, its
// name and which fields are set. Never a value, not even the user name.
type credentialItem struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Scope       string `json:"scope"`
	Target      string `json:"target,omitempty"`
	HasUsername bool   `json:"has_username"`
	HasPassword bool   `json:"has_password"`
	HasEnable   bool   `json:"has_enable"`
	HasSSHKey   bool   `json:"has_ssh_key"`
	HasSNMP     bool   `json:"has_snmp"`
}

func listCredentials(ctx context.Context, d *app.Deps, u *app.Utilisateur, raw json.RawMessage) (any, error) {
	site, err := lireSite(ctx, d, u, raw)
	if err != nil {
		return nil, err
	}
	l, err := identifiants.ListForSite(ctx, d, u, site)
	if err != nil {
		return nil, err
	}
	x := []credentialItem{}
	for _, c := range l {
		x = append(x, credentialItem{c.ID, c.Name, c.Scope, c.Target, c.HasUsername, c.HasPassword, c.HasEnable, c.HasSSHKey, c.HasSNMP})
	}
	return map[string]any{"credentials": x}, nil
}
