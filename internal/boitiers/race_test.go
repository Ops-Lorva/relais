//go:build race

package boitiers

// sousRace: the race detector slows everything down, timings no longer
// make sense.
const sousRace = true
