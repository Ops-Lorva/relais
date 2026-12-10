//go:build race

package integration

// facteurRace lengthens the wait for a script execution (delaiScript):
// under -race, each "relais-agent aide" call of the script relaunches the
// instrumented test binary, whose initialisation costs ~1.3 s instead of
// ~80 ms; the milestone 5 diagnostic makes about thirty of them.
const facteurRace = 4
