package agent

import "time"

// DelaiRetour : un profil activé sans lien ni passerelle joignable dans ce
// délai cède la place au précédent. Le gardien de l'essai est la tâche 4.
const DelaiRetour = 90 * time.Second
