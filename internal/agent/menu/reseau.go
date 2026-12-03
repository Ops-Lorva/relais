package menu

import (
	"net/netip"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// reseau montre l'état du réseau et des profils ; on y active, confirme
// ou crée un profil.
func (m *menu) reseau() {
	actions := []string{m.t("menu.network.activate"), m.t("menu.network.confirm"), m.t("menu.network.new")}
	for {
		i, ok := m.choisir(m.t("menu.network"), m.etatReseau(), actions, m.t("menu.back"))
		if !ok {
			return
		}
		switch i {
		case 0:
			m.activerProfil()
		case 1:
			err := m.svc.ConfirmerProfil(m.id)
			m.resultat(m.t("menu.network"), err, m.t("menu.network.confirmed"))
		case 2:
			m.nouveauProfil()
		}
	}
}

func (m *menu) etatReseau() []string {
	r := m.svc.Etat().Reseau
	profils, etat := m.svc.Profils()
	aucun := m.t("menu.none")
	l := []string{
		m.t("menu.network.addresses") + " : " + valeur(strings.Join(r.Adresses, " "), aucun),
		m.t("menu.network.gateway") + " : " + valeur(r.Passerelle, aucun),
	}
	profil := valeur(r.Profil, aucun)
	if etat.Nom != "" {
		profil = etat.Nom + " (" + m.t("menu.network.state."+etat.Etat) + ")"
	}
	l = append(l, m.t("menu.network.profile")+" : "+profil)
	voisins := r.Voisins
	if len(voisins) == 0 && r.Voisin != nil {
		voisins = []agentproto.Voisin{*r.Voisin}
	}
	if len(voisins) == 0 {
		l = append(l, m.t("menu.network.neighbors")+" : "+aucun)
	}
	for _, v := range voisins {
		l = append(l, m.t("menu.network.neighbors")+" : "+v.Nom+" "+v.Port+" ("+v.Protocole+")")
	}
	noms := make([]string, len(profils.Liste))
	for i, p := range profils.Liste {
		noms[i] = p.Nom
	}
	return append(l, m.t("menu.network.profiles")+" : "+valeur(strings.Join(noms, ", "), aucun))
}

func (m *menu) activerProfil() {
	profils, _ := m.svc.Profils()
	if len(profils.Liste) == 0 {
		m.message(m.t("menu.network.activate"), m.t("menu.network.no_profile"))
		return
	}
	noms := make([]string, len(profils.Liste))
	for i, p := range profils.Liste {
		noms[i] = p.Nom
	}
	i, ok := m.choisir(m.t("menu.network.activate"), nil, noms, m.t("menu.back"))
	if !ok {
		return
	}
	err := m.svc.ActiverProfil(m.id, noms[i])
	m.resultat(m.t("menu.network.activate"), err, m.t("menu.network.activated", noms[i]))
}

// nouveauProfil : listes pour l'interface et le mode, saisie vérifiée pour
// le reste.
func (m *menu) nouveauProfil() {
	titre := m.t("menu.network.new")
	interfaces := m.svc.Interfaces()
	if len(interfaces) == 0 {
		m.message(titre, m.t("menu.profile.no_interface"))
		return
	}
	m.page(titre, nil)
	nom, ok := m.saisirValide(m.t("menu.profile.name"), func(s string) bool { return s != "" && largeur(s) <= 64 })
	if !ok {
		return
	}
	i, ok := m.choisir(titre+" · "+nom, []string{m.t("menu.profile.interface")}, interfaces, m.t("menu.back"))
	if !ok {
		return
	}
	modes := []string{"dhcp", "fixe", "aucun"}
	libelles := make([]string, len(modes))
	for j, mo := range modes {
		libelles[j] = m.t("menu.profile.mode." + mo)
	}
	j, ok := m.choisir(titre+" · "+nom, []string{m.t("menu.profile.mode")}, libelles, m.t("menu.back"))
	if !ok {
		return
	}
	p := agentproto.Profil{Nom: nom, Interfaces: []agentproto.InterfaceProfil{{Nom: interfaces[i], Mode: modes[j]}}}
	if modes[j] == "fixe" {
		m.page(titre+" · "+nom, []string{interfaces[i] + " · " + libelles[j]})
		adresse, ok := m.saisirValide(m.t("menu.profile.address"), func(s string) bool {
			_, err := netip.ParsePrefix(s)
			return err == nil
		})
		if !ok {
			return
		}
		p.Interfaces[0].Adresses = []string{adresse}
		passerelle, ok := m.saisirValide(m.t("menu.profile.gateway"), func(s string) bool {
			_, err := netip.ParseAddr(s)
			return s == "" || err == nil
		})
		if !ok {
			return
		}
		if passerelle != "" {
			p.Passerelle = &agentproto.Passerelle{Adresse: passerelle, Interface: interfaces[i]}
		}
		dns, ok := m.saisirValide(m.t("menu.profile.dns"), func(s string) bool {
			for _, a := range strings.Fields(s) {
				if _, err := netip.ParseAddr(a); err != nil {
					return false
				}
			}
			return true
		})
		if !ok {
			return
		}
		if l := strings.Fields(dns); len(l) > 0 {
			p.DNS = l
		}
	}
	err := m.svc.EnregistrerProfil(m.id, p)
	m.resultat(titre, err, m.t("menu.profile.saved", nom))
}
