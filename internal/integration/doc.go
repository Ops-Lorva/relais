// Package integration prouve le hub de bout en bout : vrai routeur, vraie
// base, vraie clé, et un boîtier joué par le vrai client d'agent branché
// sur un pseudo-terminal ; au jalon 2, ce boîtier joint le hub par un
// vrai tunnel WireGuard en espace utilisateur (netstack). Tout est dans les fichiers _test.go : le paquet
// ne livre aucun code.
package integration
