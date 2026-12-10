// Package deps blank-imports the hub's and the agent's dependencies so
// that `go mod tidy` keeps them in go.mod before the code uses them. Only
// the contracts task modifies go.mod/go.sum.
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
