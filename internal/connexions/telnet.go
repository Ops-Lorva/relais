package connexions

import (
	"context"
	"net/netip"

	"github.com/Ops-Lorva/relais/internal/app"
)

// TelnetPort is the port of a telnet address declared without one.
const TelnetPort = 23

// AddTelnet declares telnet address a:port on the box, like AjouterSSH:
// same rights (adresses.gerer or ssh.declare), elevation required by the
// route, private IPv4 address only, once per box. A vault secret can then
// go there in clear text over the site's network: the hub's command line
// (console.OpenCLI) logs in through it. Logged.
func AddTelnet(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, a netip.Addr, port int) (int64, error) {
	return addAddress(ctx, d, u, boitierID, "telnet", a, port, "connexions.audit.added_telnet")
}
