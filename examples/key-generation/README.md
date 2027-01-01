# Key Generation Tool

Makes the signing key of a SAGE agent and stores it encrypted.

```bash
export SAGE_KEY_PASSPHRASE='a long passphrase'
go run -tags examples . -dir ./keys -did did:sage:ethereum:my-agent
```

| Flag | Default | Description |
|------|---------|-------------|
| `-dir` | `./keys` | Directory of the encrypted key store. It is made if it does not exist. |
| `-did` | | DID of the agent that the key is for. |

The output is the public key, which you need to register the agent. The tool never
prints or writes the private key in plain text, and it does not replace a key
that the agent has.

## The Key Store

Each key is a file that is encrypted with a key derived from the passphrase
(Argon2id, XChaCha20-Poly1305). Only your user may have access to the directory
and its files; otherwise the store refuses to open them. Nobody can recover a key
without its passphrase.

A DID does not name its network, so use one directory for each network.

## Next Steps

1. Register the DID with the public key in the agent registry of your network.
   Peers verify the messages of the agent with the key that they find there.
2. Set `PrivateKeyPath` of the `config.SAGEConfig` to the directory and pass the
   passphrase to `sage.NewAdapter`. See [sage-enabled-agent](../sage-enabled-agent/).

## Existing Keys

Earlier versions of this tool wrote plain PEM and JWK files. The `sage-crypto`
tool of [sage](https://github.com/sage-x-project/sage) puts such a key into the
store:

```bash
sage-crypto import did:sage:ethereum:my-agent --in agent.pem --format pem --keys ./keys
```

Delete the plain file afterwards. Anyone who could read it may have the key, so a
new key is the better choice.

## License

LGPL-3.0-or-later
