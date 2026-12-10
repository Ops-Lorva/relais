[English](../en/mcp.md) · **Français**

# Clés d'API et serveur MCP

Le hub sert le protocole MCP (Model Context Protocol) sur `/mcp`. Une IA branchée dessus lit la documentation des sites que voit le compte de sa clé : sites, réseaux, équipements, ports, topologie, baies, liste des fichiers. Avec les droits voulus, elle documente aussi réseaux, équipements, ports, câbles et fichiers, comme les pages du site. Elle ne supprime rien.

Une clé porte les droits et les sites de son compte, rien de plus. Ce qui n'en sort jamais :

- les valeurs des identifiants : une fiche d'équipement donne le **nom** de son identifiant, pas l'utilisateur ni le mot de passe, même pour un compte qui a le droit « Voir les mots de passe » ;
- le contenu des fichiers : leur nom, leur dossier, leur taille et leur date seulement ;
- les relevés de réseau : un réseau rend ses adresses documentées et réservées.

Un outil d'écriture ne fait que rattacher un identifiant existant par son id ; il n'en pose jamais la valeur.

## Le droit

Créer une clé et s'en servir demandent le droit **« Clés d'API (IA, MCP) »** (`api.cles`). Le groupe Administrateur l'a ; le groupe Technicien livré ne l'a pas. Cochez-le dans le groupe voulu (Réglages › Utilisateurs › Groupes de droits). Voir [Groupes de droits](security.md#groupes-de-droits).

Sans ce droit, la section n'apparaît pas dans le profil, et une clé déjà créée est refusée (`403`).

## Créer une clé

1. Mon compte › Accès terrain, carte **Clés d'API**.
2. « Créer une clé », nommez-la (le poste ou l'outil qui s'en servira). Le second facteur est redemandé.
3. La clé, `rls_…`, s'affiche **une seule fois**. Le hub n'en garde qu'une empreinte : perdue, elle se révoque et se remplace.

Un compte peut avoir plusieurs clés. La carte donne, pour chacune, sa date de création et de dernière utilisation, et le bouton « Révoquer ». La création et la révocation sont écrites au journal ; chaque appel d'outil aussi (« Lit la documentation par clé d'API », avec l'outil et ses arguments ; « Écrit la documentation par clé d'API », avec l'outil et sa cible, jamais le contenu d'un fichier), à côté de l'entrée qu'écrit la page elle-même.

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

Gardez la clé hors des dépôts de code : elle ouvre vos sites avec les droits de son compte.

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
| `list_credentials` | `site_id` | identifiants du coffre du site : id, nom, portée, champs renseignés ; jamais une valeur |

Un site que le compte ne voit pas répond comme un site inexistant (« site not found »).

### Écriture

Chaque outil d'écriture demande le droit de la page correspondante, vérifié après le site : « Documenter le site » (`site.documenter`), et pour `upload_file` « Fichiers du site » (`fichiers.site`) sur un site où le compte peut agir. Sans lui : « forbidden ». La validation est celle des formulaires ; une saisie refusée rend son message. Chaque outil rend l'objet écrit, comme l'outil de lecture correspondant.

| Outil | Arguments | Fait |
|---|---|---|
| `create_network` | `site_id`, `name`, `vlan`, `subnet`, `gateway`, `dhcp_start`, `dhcp_end`, `note` facultatifs | documente un réseau |
| `update_network` | `site_id`, `network_id`, les champs à changer | un champ omis reste, une chaîne vide l'efface |
| `create_equipment` | `site_id`, `name`, `type`, `brand`, `model`, `serial`, `address`, `mac`, `note`, `port_count`, `credential_id`, `interfaces` facultatifs | documente un équipement ; un modèle du catalogue donne marque, ports et connecteurs |
| `update_equipment` | `site_id`, `equipment_id`, les champs à changer, `rack_id`, `position_u`, `height_u` | changer de modèle garde les ports documentés ; `rack_id` 0 le sort de sa baie |
| `update_ports` | `site_id`, `equipment_id`, `ports` (`number`, `label`, `mode`, `native_network_id`, `tagged_network_ids`, `connector`, `medium`, `address`), `interfaces`, `primary_address` facultatifs | un lot de ports d'un équipement ; les autres ports et les câbles restent |
| `link_ports` | `site_id`, `equipment_id`, `port`, `side` facultatif, puis `to_equipment_id` et `to_port` (`to_side` facultatif), ou `to_text` | un câble, noté aux deux bouts ; un panneau a une face `rear` |
| `unlink_ports` | `site_id`, `equipment_id`, `port`, `side` facultatif | retire le câble aux deux bouts |
| `upload_file` | `site_id`, `name`, `content` ou `content_base64`, `folder` facultatif (`results`, `plans`) | dépose un fichier, 512 Kio au plus |

Le dossier `configs` demande une élévation de session (second facteur redemandé), qu'une clé ne peut pas donner : `upload_file` le refuse. Rien ne se supprime par MCP : ni équipement, ni réseau, ni baie, ni fichier, ni site.
