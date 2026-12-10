package menu

import (
	"net/netip"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// reseau shows the state of the network and the profiles; a profile is
// activated, confirmed or created there.
func (m *menu) reseau() {
	actions := []string{i18n.T(m.langue, "menu.network.activate"), i18n.T(m.langue, "menu.network.confirm"), i18n.T(m.langue, "menu.network.new")}
	for {
		i, ok := m.choisir(i18n.T(m.langue, "menu.profiles"), m.etatReseau(), actions, i18n.T(m.langue, "menu.back"))
		if !ok {
			return
		}
		switch i {
		case 0:
			m.activerProfil()
		case 1:
			err := m.svc.ConfirmerProfil(m.id)
			m.resultat(i18n.T(m.langue, "menu.profiles"), err, i18n.T(m.langue, "menu.network.confirmed"))
		case 2:
			m.nouveauProfil()
		}
	}
}

func (m *menu) etatReseau() []string {
	r := m.svc.Etat().Reseau
	profils, etat := m.svc.Profils()
	aucun := i18n.T(m.langue, "menu.none")
	t := func(c string) string { return i18n.T(m.langue, c) }
	l := [][]string{
		{t("menu.network.addresses"), valeur(strings.Join(r.Adresses, " "), aucun)},
		{t("menu.network.gateway"), valeur(r.Passerelle, aucun)},
	}
	profil := valeur(r.Profil, aucun)
	if etat.Nom != "" {
		profil = etat.Nom + " · " + t("menu.network.state."+etat.Etat)
	}
	l = append(l, []string{t("menu.network.profile"), profil})
	voisins := r.Voisins
	if len(voisins) == 0 && r.Voisin != nil {
		voisins = []agentproto.Voisin{*r.Voisin}
	}
	if len(voisins) == 0 {
		l = append(l, []string{t("menu.network.neighbors"), aucun})
	}
	for _, v := range voisins {
		l = append(l, []string{t("menu.network.neighbors"), v.Nom + " " + v.Port + " (" + v.Protocole + ")"})
	}
	noms := make([]string, len(profils.Liste))
	for i, p := range profils.Liste {
		noms[i] = p.Nom
	}
	l = append(l, []string{t("menu.network.profiles"), valeur(strings.Join(noms, ", "), aucun)})
	lignes := tableau(l, 0)
	if m.svc.Wifi().Desactive {
		lignes = append(lignes, t("menu.network.wifi_off"))
	}
	return lignes
}

func (m *menu) activerProfil() {
	profils, _ := m.svc.Profils()
	if len(profils.Liste) == 0 {
		m.message(i18n.T(m.langue, "menu.network.activate"), i18n.T(m.langue, "menu.network.no_profile"))
		return
	}
	noms := make([]string, len(profils.Liste))
	for i, p := range profils.Liste {
		noms[i] = p.Nom
	}
	i, ok := m.choisir(i18n.T(m.langue, "menu.network.activate"), nil, noms, i18n.T(m.langue, "menu.back"))
	if !ok {
		return
	}
	err := m.svc.ActiverProfil(m.id, noms[i])
	m.resultat(i18n.T(m.langue, "menu.network.activate"), err, i18n.T(m.langue, "menu.network.activated", noms[i]))
}

// nouveauProfil: lists for the interface and the mode, checked input for
// the rest.
func (m *menu) nouveauProfil() {
	titre := i18n.T(m.langue, "menu.network.new")
	interfaces := m.svc.Interfaces()
	if len(interfaces) == 0 {
		m.message(titre, i18n.T(m.langue, "menu.profile.no_interface"))
		return
	}
	m.page(titre, nil)
	nom, ok := m.saisirValide(i18n.T(m.langue, "menu.profile.name"), func(s string) bool { return s != "" && largeur(s) <= 64 })
	if !ok {
		return
	}
	i, ok := m.choisir(titre+" · "+nom, []string{i18n.T(m.langue, "menu.profile.interface")}, interfaces, i18n.T(m.langue, "menu.back"))
	if !ok {
		return
	}
	modes := []string{"dhcp", "fixe", "aucun"}
	libelles := make([]string, len(modes))
	for j, mo := range modes {
		libelles[j] = i18n.T(m.langue, "menu.profile.mode."+mo)
	}
	j, ok := m.choisir(titre+" · "+nom, []string{i18n.T(m.langue, "menu.profile.mode")}, libelles, i18n.T(m.langue, "menu.back"))
	if !ok {
		return
	}
	p := agentproto.Profil{Nom: nom, Interfaces: []agentproto.InterfaceProfil{{Nom: interfaces[i], Mode: modes[j]}}}
	if modes[j] == "fixe" {
		m.page(titre+" · "+nom, []string{interfaces[i] + " · " + libelles[j]})
		adresse, ok := m.saisirValide(i18n.T(m.langue, "menu.profile.address"), func(s string) bool {
			_, err := netip.ParsePrefix(s)
			return err == nil
		})
		if !ok {
			return
		}
		p.Interfaces[0].Adresses = []string{adresse}
		passerelle, ok := m.saisirValide(i18n.T(m.langue, "menu.profile.gateway"), func(s string) bool {
			_, err := netip.ParseAddr(s)
			return s == "" || err == nil
		})
		if !ok {
			return
		}
		if passerelle != "" {
			p.Passerelle = &agentproto.Passerelle{Adresse: passerelle, Interface: interfaces[i]}
		}
		dns, ok := m.saisirValide(i18n.T(m.langue, "menu.profile.dns"), func(s string) bool {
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
	m.resultat(titre, err, i18n.T(m.langue, "menu.profile.saved", nom))
}
