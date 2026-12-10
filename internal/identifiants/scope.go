package identifiants

import (
	"context"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// ScopeValues returns the secret values (password, enable, SNMP
// community, SSH key) of every credential the hub could use through box
// boxID: its site's, its own and its ports', in service; never a user
// name. They are only for masking a session's output (scrub.New): a
// device may print a credential other than the session's. Not journaled,
// since nothing goes out; the caller clears them after use. An unknown or
// revoked box: none.
func ScopeValues(ctx context.Context, d *app.Deps, boxID int64) ([]string, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT i.id FROM identifiants i, boitiers b WHERE b.id = ? AND b.revoque_le IS NULL
		AND i.retire_le IS NULL AND i.archive_le IS NULL AND (
		(i.portee = 'site' AND i.site_id = b.site_id) OR (i.portee IN ('boitier', 'port') AND i.boitier_id = b.id))
		ORDER BY i.id`, boxID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var l []string
	for _, id := range ids {
		v, err := ouvrir(ctx, d, id)
		if err != nil {
			return nil, err
		}
		for _, k := range []string{agentproto.ChampPass, agentproto.ChampEnable, agentproto.ChampSNMP, agentproto.ChampCleSSH} {
			if v[k] != "" {
				l = append(l, v[k])
			}
		}
		clear(v)
	}
	return l, nil
}
