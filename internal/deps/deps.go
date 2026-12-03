// Package deps importe à blanc les dépendances du hub et de l'agent pour
// que `go mod tidy` les garde dans go.mod avant que le code ne les utilise.
// Seule la tâche des contrats modifie go.mod/go.sum.
package deps

import (
	_ "github.com/coder/websocket"
	_ "github.com/go-webauthn/webauthn/webauthn"
	_ "github.com/jsimonetti/rtnetlink/v2"
	_ "github.com/ncruces/go-sqlite3/driver"
	_ "golang.org/x/crypto/argon2"
	_ "golang.org/x/crypto/ssh"
	_ "golang.zx2c4.com/wireguard/conn"
	_ "golang.zx2c4.com/wireguard/device"
	_ "golang.zx2c4.com/wireguard/tun/netstack"
	_ "golang.zx2c4.com/wireguard/wgctrl"
	_ "gopkg.in/yaml.v3"
	_ "rsc.io/qr"
)
