// Package integration proves the hub end to end: real router, real
// database, real key, and a box played by the real agent client plugged
// into a pseudo-terminal; at milestone 2, this box reaches the hub through
// a real user-space WireGuard tunnel (netstack). Everything is in the _test.go files: the package
// ships no code.
package integration
