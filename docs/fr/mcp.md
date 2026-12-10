[English](../en/mcp.md) · **Français**

# Clés d'API et serveur MCP

Le hub sert le protocole MCP (Model Context Protocol) sur `/mcp`. Une IA branchée dessus lit la documentation des sites que voit le compte de sa clé : sites, réseaux, équipements, ports, topologie, baies, liste des fichiers. Elle n'écrit rien.

Une clé porte les droits et les sites de son compte, rien de plus. Ce qui n'en sort jamais :

- les valeurs des identifiants : une fiche d'équipement donne le **nom** de son identifiant, pas l'utilisateur ni le mot de passe, même pour un compte qui a le droit « Voir les mots de passe » ;
- le contenu des fichiers : leur nom, leur dossier, leur taille et leur date seulement ;
- les relevés de réseau : un réseau rend ses adresses documentées et réservées.

## Le droit

Créer une clé et s'en servir demandent le droit **« Clés d'API (IA, MCP) »** (`api.cles`). Le groupe Administrateur l'a ; le groupe Technicien livré ne l'a pas. Cochez-le dans le groupe voulu (Réglages › Utilisateurs › Groupes de droits). Voir [Groupes de droits](security.md#groupes-de-droits).

Sans ce droit, la section n'apparaît pas dans le profil, et une clé déjà créée est refusée (`403`).

## Créer une clé

1. Mon compte › Accès terrain, carte **Clés d'API**.
2. « Créer une clé », nommez-la (le poste ou l'outil qui s'en servira). Le second facteur est redemandé.
3. La clé, `rls_…`, s'affiche **une seule fois**. Le hub n'en garde qu'une empreinte : perdue, elle se révoque et se remplace.

Un compte peut avoir plusieurs clés. La carte donne, pour chacune, sa date de création et de dernière utilisation, et le bouton « Révoquer ». La création et la révocation sont écrites au journal ; chaque appel d'outil aussi (« Lit la documentation par clé d'API », avec l'outil et ses arguments).

Une clé révoquée, ou celle d'un compte désactivé, est refusée aussitôt (`401`). Désactiver un compte révoque ses clés ; elles ne reviennent pas à la réactivation.

## Brancher un client MCP

- Adresse : `https://relais.example.com/mcp` (rappelée sur la carte).
- Transport : HTTP (« Streamable HTTP »), `POST` seulement, réponses en JSON. Sans session.
- Authentification : en-tête `Authorization: Bearer rls_…`.
- Versions du protocole : `2026-07-28`, et `2025-11-25`, `2025-06-18`, `2025-03-26`.

Format courant des fichiers de configuration des clients MCP :

```json
{
  "mcpServers": {
    "relais": {
      "type": "http",
      "url": "https://relais.example.com/mcp",
      "headers": { "Authorization": "Bearer rls_votre_cle" }
    }
  }
}
```

Gardez la clé hors des dépôts de code : c'est un accès en lecture à vos sites.

Le hub borne les appels à 120 par minute et par adresse (`429` au-delà).

## Outils

| Outil | Arguments | Rend |
|---|---|---|
| `list_sites` | — | les sites visibles, avec leur id |
| `get_site_overview` | `site_id` | adresse, contact, notes, compteurs, boîtiers et leur état en ligne |
| `list_networks` | `site_id` | réseaux : VLAN, sous-réseau, passerelle, plage DHCP |
| `get_network` | `site_id`, `network_id` | le réseau, sa charge, ses adresses documentées et réservées |
| `list_equipment` | `site_id`, `type` et `query` facultatifs | équipements, filtrés par type ou par texte (nom, marque, modèle, numéro de série, adresse IP ou MAC) |
| `get_equipment` | `site_id`, `equipment_id` | la fiche : adresses, interfaces, baie, nom de l'identifiant, ports documentés (libellé, mode, réseau natif, réseaux tagués, équipement et port en face) |
| `get_topology` | `site_id` | liens entre équipements d'infrastructure, panneaux traversés, extrémités nommées, nombre de clients |
| `list_racks` | `site_id` | baies : hauteur, unités occupées, nombre d'équipements |
| `list_files` | `site_id` | fichiers du site : nom, dossier, taille, date |

Un site que le compte ne voit pas répond comme un site inexistant (« site not found »).
