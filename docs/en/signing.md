**English** · [Français](../fr/signing.md)

# Signing scripts and packages

A box only runs a published script, and only installs an agent version coming from the hub, if they are signed (Ed25519) by a **publishing key** it trusts. One key signs what a hub publishes. It lives on the hub, or offline.

| | Key on the hub (default) | Offline key |
|---|---|---|
| Where the private key is | encrypted in the database by the master key | on the admin's workstation, encrypted by a passphrase |
| Signing | one click, admin with a recent second factor | `relais-sign`, signature pasted into the hub |
| A compromised hub… | signs whatever it wants | signs no new script or package |

Choose the offline key if the fleet must withstand a hub takeover for its scripts and packages. What neither protects: [Security](security.md).

## Key on the hub

1. Settings › Sources and signing, "Create the key" (admin, recent second factor).
2. For each script: Scripts › the script › **Sign and publish**, target "The whole fleet" or a selection of boxes.

The hub signs and pushes the script to the targeted boxes. An offline box receives it when it connects.

## Offline key with `relais-sign`

`relais-sign` is a standalone binary, published with every `agent-*` Release for Linux, macOS and Windows (`relais-sign-<os>-<arch>`).

```sh
relais-sign keygen --out key.relais
```

The passphrase is asked twice, on the terminal only: never through standard input, the environment or an argument. The command prints the identifier and the public key.

Keep `key.relais` and its passphrase in several copies, off the hub. Without them, nothing can be signed with this key any more.

In the hub: Settings › Sources and signing, "Declare an offline key", paste the public key. Then, for every publication, the hub shows the **payload** to sign:

```sh
relais-sign charge script show-version.zip show-version 1.0.0 > payload.txt
relais-sign sign --key key.relais --charge payload.txt
```

`charge` recomputes the archive's hash. Compare its output with the payload shown by the hub, then paste the signature into the hub.

For an agent version: `relais-sign charge agent relais-agent_1.0.1_arm64.deb 1.0.1 arm64`, one signature per architecture.

| Command | Role |
|---|---|
| `keygen --out <file>` | creates a key pair; refuses to overwrite a file |
| `charge script <zip> <slug> <version>` | payload of a script |
| `charge agent <deb> <version> <arch>` | payload of an agent package (`arm64`, `armhf`, `amd64`) |
| `sign --key <file> --charge <file or ->` | signs, writes the signature (base64) |
| `verify (--key <file> \| --pub <key>) --charge <file or -> --sig <signature>` | verifies a signature (`--sig` takes the base64 value, not a file) |
| `version` | tool version |

Payloads are text, one value per line:

- script: `relais-script-v1`, slug, version, SHA-256 of the archive;
- agent: `relais-agent-v1`, version, architecture, SHA-256 of the `.deb`;
- new key: `relais-cle-v1`, id and public key.

The type is signed with the rest: a script signature never counts for a package.

## Box trust

1. **First key**: the first publishing key received after pairing is kept.
2. **Signed rotation**: a new key is only accepted signed (`relais-cle-v1`) by an already trusted key. Settings › Sources and signing: the hub signs the next one with its key, or shows the payload to sign with `relais-sign`.
3. **On-site acceptance**: otherwise, the key is put on hold and admins are notified. A technician can accept it on the box (local page or SSH menu, Scripts), after comparing the `SHA256:…` fingerprint with the one the hub shows.

Agent updates are installed as root by a helper that keeps **its own copy** of the keys (`/var/lib/relais-maj/confiance.json`). A key accepted on the local page or in the SSH menu only counts for scripts. For it to count for the agent too, over SSH as `tech` (the SSH menu shows this command after the acceptance):

```sh
sudo relais-agent maj accepter SHA256:…
```

The root helper refuses an agent version lower than or equal to the running one. It rolls back by itself to the previous one if the new one does not start healthily within 120 s.

## What a signature does not say

It says **who** published a script, not **what it does** with the secrets it is given. A signed script receives the credentials of its run in clear, and can leak them if it wants to. Read before signing.
