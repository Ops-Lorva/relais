//go:build race

package integration

// facteurRace allonge l'attente d'une exécution de script (delaiScript) :
// sous -race, chaque appel « relais-agent aide » du script relance le
// binaire de test instrumenté, dont l'initialisation coûte ~1,3 s au lieu
// de ~80 ms ; le diagnostic du jalon 5 en fait une trentaine.
const facteurRace = 4
