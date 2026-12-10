#!/usr/bin/env bash
# 0.6.1 reference database: the database of a realistic 0.6.1 hub on which
# the 0.7 migrations are tested (internal/store/base061_test.go).
#
#   scripts/base-061.sh                         regenerates the schema
#   scripts/base-061.sh sceller < clairs.txt    seals each line (X'…')
#   scripts/base-061.sh chiffrer clair sortie   encrypts a file (.rlv),
#                                               writes "sha256 size" of the clear text
#   scripts/base-061.sh hacher < mdp.txt        hashes each line (mdp_hash)
#
# The schema is the one store.Ouvrir produces at tag hub-0.6.1, dumped in
# the order tables, indexes, views, triggers, followed by schema_migrations
# (fixed application date). It replaces the top of
# internal/store/testdata/base-0.6.1.sql, down to the "-- Données" line;
# the data that follow are written by hand and do not move: rerunning
# the script on a clean repository changes nothing (empty git diff).
#
# The data are neutral (RFC 5737 addresses, made-up names). The sealed
# values (credentials, webhooks, reference) and the configurations
# internal/store/testdata/donnees-0.6.1/configs/<id>.rlv are sealed with the
# test key internal/store/testdata/donnees-0.6.1/cle-test.txt, which only
# serves the tests; the clear text of each value is written as a comment
# next to it. sceller and chiffrer serve to produce new ones.
set -euo pipefail

racine="$(cd "$(dirname "$0")/.." && pwd)"
tag=hub-0.6.1
sql="$racine/internal/store/testdata/base-0.6.1.sql"
cle="$racine/internal/store/testdata/donnees-0.6.1/cle-test.txt"

mkdir -p "$HOME/.cache/relais-go-tmp"
arbre="$(mktemp -d "$HOME/.cache/relais-go-tmp/base061.XXXXXX")"
trap 'rm -rf "$arbre"' EXIT

# The tag's tree, so that the schema is the 0.6.1 one even when the
# repository has new migrations.
git -C "$racine" archive "$tag" | tar -x -C "$arbre"
mkdir -p "$arbre/cmd/base061"
cat >"$arbre/cmd/base061/main.go" <<'EOF'
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/store"
)

func main() {
	if err := lancer(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "base061 :", err)
		os.Exit(1)
	}
}

func lancer(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "schema":
		return schema()
	case len(args) == 2 && args[0] == "sceller":
		return sceller(args[1])
	case len(args) == 4 && args[0] == "chiffrer":
		return chiffrer(args[1], args[2], args[3])
	case len(args) == 1 && args[0] == "hacher":
		return hacher()
	}
	return fmt.Errorf("arguments %q", args)
}

func trousseau(fichier string) (*chiffrement.Trousseau, error) {
	cle, _, err := chiffrement.ChargerCle("", fichier)
	if err != nil {
		return nil, err
	}
	return chiffrement.NouveauTrousseau(cle)
}

func schema() error {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "base061")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	db, err := store.Ouvrir(ctx, filepath.Join(dir, "relais.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT sql FROM sqlite_master
		WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%'
		ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'index' THEN 1 WHEN 'view' THEN 2 ELSE 3 END, rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	w := bufio.NewWriter(os.Stdout)
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return err
		}
		fmt.Fprintf(w, "%s;\n", s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	versions, err := colonne(ctx, db, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		return err
	}
	for _, v := range versions {
		// 2026-12-01 00:00 UTC : une date fixe, le dump ne bouge pas.
		fmt.Fprintf(w, "INSERT INTO schema_migrations (version, appliquee_le) VALUES ('%s', 1796083200);\n", v)
	}
	return w.Flush()
}

func colonne(ctx context.Context, db *sql.DB, q string) ([]string, error) {
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func sceller(fichierCle string) error {
	t, err := trousseau(fichierCle)
	if err != nil {
		return err
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		b, err := t.Sceller([]byte(strings.TrimRight(sc.Text(), "\r")))
		if err != nil {
			return err
		}
		fmt.Printf("X'%s'\n", strings.ToUpper(hex.EncodeToString(b)))
	}
	return sc.Err()
}

func chiffrer(fichierCle, clair, sortie string) error {
	t, err := trousseau(fichierCle)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(clair)
	if err != nil {
		return err
	}
	s, err := t.Sceller(b)
	if err != nil {
		return err
	}
	if err := os.WriteFile(sortie, s, 0o600); err != nil {
		return err
	}
	fmt.Printf("%x %d\n", sha256.Sum256(b), len(b))
	return nil
}

func hacher() error {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		h, err := auth.HacherMotDePasse(strings.TrimRight(sc.Text(), "\r"))
		if err != nil {
			return err
		}
		fmt.Println(h)
	}
	return sc.Err()
}
EOF

generer() {
	(cd "$arbre" && "$racine/scripts/go" run ./cmd/base061 "$@")
}

case "${1:-}" in
"")
	marque='-- Données'
	if ! grep -qx -- "$marque" "$sql"; then
		echo "$sql : ligne « $marque » introuvable" >&2
		exit 1
	fi
	neuf="$(mktemp "$sql.XXXXXX")"
	{
		echo "-- Base témoin 0.6.1 : schéma produit par store.Ouvrir au tag $tag"
		echo "-- (scripts/base-061.sh), puis données écrites à la main."
		echo
		generer schema
		echo
		sed -n "/^$marque\$/,\$p" "$sql"
	} >"$neuf"
	mv "$neuf" "$sql"
	;;
sceller)
	generer sceller "$cle"
	;;
chiffrer)
	if [[ $# -ne 3 ]]; then
		echo "usage : $0 chiffrer <clair> <sortie>" >&2
		exit 2
	fi
	generer chiffrer "$cle" "$(realpath "$2")" "$(realpath -m "$3")"
	;;
hacher)
	generer hacher
	;;
*)
	echo "usage : $0 [sceller | chiffrer <clair> <sortie> | hacher]" >&2
	exit 2
	;;
esac
