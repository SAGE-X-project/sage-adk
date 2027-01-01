# SAGE-Enabled Agent Example

Two agents, each in a process of its own. Alice sends a signed message to Bob, and
Bob sends a signed reply. Both look up the key of the other one in the agent
registry.

## Prerequisites

- An agent registry (`AgentCardRegistry`), on a public network or on a local
  development chain
- Two JSON-RPC nodes of different operators, or one that you run yourself
- Alice and Bob in the registry, each with the public key that
  [key-generation](../key-generation/) prints

## Running

Each agent needs the environment that [.env.example](.env.example) describes, with
its own DID, key store and passphrase.

Terminal 1, with the environment of Bob:

```bash
go run -tags examples . receiver
```

Terminal 2, with the environment of Alice, **at least one minute later**:

```bash
go run -tags examples . sender
```

```
did:sage:ethereum:bob replied: "Hello did:sage:ethereum:alice, message received."
```

Bob refuses messages in the first minute after a start. The nonces of received
messages are in memory, so until then Bob cannot know whether a message was
received before the restart.

## What Happens

1. Alice signs the message with an envelope that names Bob, and signs the HTTP
   request around it (RFC 9421). It goes to `POST /messages`.
2. Bob checks both signatures with the key of Alice from the registry, and that the
   message is for Bob, recent and new. Only then does the handler get it, with the
   DID of Alice in `msg.Security.AgentDID`.
3. Bob signs the reply for this one request. Alice accepts no other answer.

A message that fails a check gets the same answer whatever the reason is. The log
of Bob has the reason.

The example serves plain HTTP on the loopback address. Signatures hide nothing, so
an agent that others reach needs an `https` origin and `StartTLS`.

## Troubleshooting

| Error | Likely cause |
|-------|--------------|
| `wrong passphrase or changed entry` | `SAGE_KEY_PASSPHRASE` is not the one of the key. |
| `no such key` | The key store has no key for `SAGE_ADK_SAGE_DID`. |
| `invalid configuration` | For example one node without `SAGE_ADK_SAGE_SINGLE_TRUSTED_NODE`, or an invalid registry address. |
| `nothing was sent` | The registry does not list Bob, lists Bob as inactive, or could not be read. The rest of the text says which. |
| `no signed answer of the remote agent` | Bob refused the message, for example in the first minute after a start. The log of Bob says why. |

## Documentation

- [SAGE adapter](../../adapters/sage/README.md)

## License

LGPL-3.0-or-later
