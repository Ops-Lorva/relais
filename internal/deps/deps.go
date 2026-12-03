// Package deps importe à blanc les dépendances du jalon 1 pour que
// `go mod tidy` les garde dans go.mod avant que le code ne les utilise.
// Seule la tâche 0 modifie go.mod/go.sum.
package deps

import (
	_ "github.com/coder/websocket"
	_ "github.com/ncruces/go-sqlite3/driver"
	_ "golang.org/x/crypto/argon2"
	_ "golang.org/x/crypto/ssh"
	_ "gopkg.in/yaml.v3"
)
