# Protocol Layer Architecture

## Overview

The Protocol Layer in SAGE ADK provides a unified abstraction over two distinct agent communication protocols:

1. **A2A (Agent-to-Agent)**: Standard protocol for interoperability
2. **SAGE (Secure Agent Guarantee Engine)**: Enhanced security with blockchain identity

This layer enables seamless protocol switching, transparent security enforcement, and backward compatibility.

## Design Principles

### 1. Protocol Agnostic Core

The ADK core is designed to work with any protocol by defining a common `Protocol` interface:

```go
type Protocol interface {
    // Message Operations
    SendMessage(ctx context.Context, msg *Message) (*Response, error)
    StreamMessage(ctx context.Context, msg *Message) (<-chan *Event, error)

    // Task Operations
    GetTask(ctx context.Context, taskID string) (*Task, error)
    CancelTask(ctx context.Context, taskID string) error

    // Protocol Metadata
    Name() string
    Version() string
    RequiresSecurity() bool
}
```

### 2. Transparent Security Layer

A handler is the same function for both protocols. Behind a `message.Router` or a
`sage.NetworkServer`, `msg.Security.AgentDID` is the agent whose signature the SAGE
adapter has verified. A message that nobody signed has none.

```go
func handle(ctx context.Context, msg *types.Message) (*types.Message, error) {
    if msg.Security != nil && msg.Security.AgentDID != "" {
        log.Printf("signed by %s", msg.Security.AgentDID)
    }
    return answer(msg), nil
}
```

### 3. Progressive Enhancement

Start simple with A2A, add SAGE when needed:

```go
// A2A only: the builder makes the whole agent.
agent, err := builder.NewAgent("my-agent").OnMessage(onMessage).Build()

// SAGE: an adapter with the key of the agent, and a server for the handler.
adapter, err := sage.NewAdapter(cfg, passphrase)
server, err := sage.NewNetworkServer(adapter, sage.ServerConfig{
    Addr: ":8443", Origin: "https://my-agent.example",
}, handle)
```

## Protocol Implementations

### A2A Protocol Adapter

**Location**: `adapters/a2a/`

**Purpose**: Wraps `sage-a2a-go` library to provide A2A protocol support.

**Key Components**:

```go
type A2AProtocol struct {
    client       *a2aclient.Client
    server       *a2asrv.Server
    taskManager  taskmanager.TaskManager
    storage      storage.Storage
}

// Implementation
func (p *A2AProtocol) SendMessage(ctx context.Context, msg *Message) (*Response, error) {
    // Convert ADK message to A2A protocol message
    a2aMsg := convertToA2AMessage(msg)

    // Send via sage-a2a-go client
    params := protocol.SendMessageParams{
        Message: a2aMsg,
    }

    result, err := p.client.SendMessage(ctx, params)
    if err != nil {
        return nil, err
    }

    // Convert A2A response back to ADK response
    return convertFromA2AResponse(result), nil
}
```

**Features**:
- Task lifecycle management (submitted → working → completed)
- Message history with contextID
- Streaming via Server-Sent Events (SSE)
- Redis or memory-based storage
- Push notifications

### SAGE Protocol Adapter

**Location**: `adapters/sage/`

**Purpose**: Signs the messages of an agent and verifies those of other agents, as
SAGE 0.9.0-draft.1.1 says.

**Key Components**:

```go
// One agent: its DID, its signing key, and the registry it trusts.
adapter, err := sage.NewAdapter(cfg, passphrase)

// Send to one other agent. The signature covers the recipient.
peer, err := adapter.Peer("did:sage:ethereum:other-agent", sage.PeerOptions{})
reply, err := peer.Request(ctx, msg)

// Receive. The handler gets verified messages only.
server, err := sage.NewNetworkServer(adapter, sage.ServerConfig{
    Addr: ":8443", Origin: "https://my-agent.example",
}, handler)
```

**Features**:
- Lookup of agents in one registry on Ethereum, read from several nodes that must
  agree
- RFC 9421 signature over the HTTP request and the answer, and a signature over the
  message envelope
- Replay protection: each nonce is accepted once
- Limits on the work for senders that nobody has verified

**What it does not do**: it encrypts nothing. Whoever reads the connection reads
the messages, so agents talk over TLS, and a proxy that ends TLS reads them too.
How agents carry encrypted session records to each other is not defined in this
version of the specification.

See the [SAGE adapter](../../adapters/sage/README.md).

## Message Format

### Base A2A Message

```json
{
  "message_id": "msg-550e8400-e29b-41d4-a716-446655440000",
  "context_id": "ctx-7c9e6679-7425-40de-944b-e07fc1f90ae7",
  "role": "user",
  "parts": [
    {
      "kind": "text",
      "text": "What is the weather today?"
    }
  ],
  "metadata": {
    "timestamp": "2024-01-15T10:30:00Z"
  }
}
```

### SAGE Message

The A2A message is the payload of a signed envelope, which goes to
`POST /messages`. The envelope repeats its ID, context, task and role, and names
the recipient. There is no signature inside of the message itself. The specification
is the reference for the format.

After the server has verified it, the handler gets the message with the agent that
signed it:

```json
{
  "security": {
    "mode": "sage",
    "agentDid": "did:sage:ethereum:other-agent",
    "timestamp": "2027-01-01T09:00:00Z"
  }
}
```

A message that brings security metadata of its own is refused. Nothing but the
envelope says who signed it.

## Protocol Selection Logic

### How a Message Gets Its Adapter

`message.Router` of `core/message` has one adapter for each protocol and one handler
for both. Its mode says which adapter a message belongs to:

| Mode | Adapter |
|------|---------|
| `protocol.ProtocolA2A` | always the A2A adapter |
| `protocol.ProtocolSAGE` | always the SAGE adapter |
| `protocol.ProtocolAuto` | the SAGE adapter if `msg.Security.Mode` is `sage`, otherwise the A2A adapter |

The choice proves nothing, because a sender can write anything into a message. In the
SAGE mode, and in every mode for a message that names its signer, `Route` calls the
handler only after the SAGE adapter has verified the message. The adapter verifies
messages that arrive at its own `NetworkServer`, and no others.

### Configuration Options

**A2A only.** The builder makes the agent, and no registry is needed:

```go
agent, err := builder.NewAgent("my-agent").
    WithProtocol(protocol.ProtocolA2A).
    OnMessage(onMessage).
    Build()
```

**SAGE only.** An adapter has the identity of the agent, and a server gives the
handler verified messages only:

```go
adapter, err := sage.NewAdapter(&config.SAGEConfig{
    DID:             "did:sage:ethereum:my-agent",
    Network:         "ethereum",
    RPCEndpoint:     "https://node-a.example",
    RPCEndpoints:    []string{"https://node-b.example"},
    ContractAddress: "0x...",
    PrivateKeyPath:  "./keys", // directory of the key store
    CacheEnabled:    true,
}, passphrase)

server, err := sage.NewNetworkServer(adapter, sage.ServerConfig{
    Addr: ":8443", Origin: "https://my-agent.example",
}, handle)
```

**Both.** One router is the handler for the SAGE server, and the host gives the A2A
messages to it as well:

```go
router := message.NewRouter(protocol.ProtocolAuto)
err := router.RegisterAdapter(adapter)
err = router.RegisterAdapter(a2aAdapter)
router.SetHandler(handle)

server, err := sage.NewNetworkServer(adapter, serverConfig, router.Route)
```

An agent that must not act on unsigned messages uses SAGE only. In the other two
setups the handler also gets messages that nobody signed.

`Build` returns `errors.ErrNotImplemented` for `ProtocolSAGE` and `ProtocolAuto`. The
builder makes A2A agents only in this version.

## SAGE Security Features

### 1. DID-Based Identity

**DID Format**: `did:sage:ethereum:<name>`, such as `did:sage:ethereum:my-agent`.
The DID names the chain. Which network of that chain counts is a setting, so the
same DID can belong to different agents on the main network and on a test network.

**DID Resolution**: the key of an agent comes from the one registry of the
configured network. The nodes that it is read from must all give the same answer.
A record is used for at most one minute, and comes from a finalized block that is at
most 30 minutes old.

### 2. Signatures

The HTTP signature (RFC 9421) covers the method, the address, the digest of the body
and the DID of the sender. The answer is signed too, together with the request that
it answers. The envelope in the body has a signature of its own over the message and
its recipient. `core/httpwire` and `core/wire` of the sage library make and check
both.

A server checks the size and form of a message, its age, the registry record of the
sender, both signatures, the recipient and the nonce. A message that fails gets the
same answer whatever the reason is, and the log has the reason.

### 3. Confidentiality

SAGE signatures hide nothing. Confidentiality comes from TLS. Messages without TLS
are accepted only from a loopback address, or from a proxy that the operator
declares.

## Protocol Comparison

| Feature | A2A Protocol | SAGE Protocol |
|---------|-------------|---------------|
| **Identity** | Agent name (string) | DID on blockchain |
| **Authentication** | Optional API key | Required signature |
| **Message Integrity** | HTTPS only | Signatures over request, answer and message |
| **Encryption** | TLS in transit | TLS in transit |
| **Replay Protection** | None | Nonce cache |
| **Key Management** | None | Blockchain registry |
| **Latency** | ~10-50ms | ~100-200ms |
| **Blockchain Dependency** | No | Yes (Ethereum) |
| **Use Case** | Internal agents | Cross-organization |

## Performance Optimization

### DID Resolution Caching

The SAGE adapter keeps the registry records of agents for `CacheTTL`, and for at
most one minute, so that a revoked key is not used for long. The cache cannot be
turned off.

## Error Handling

### Protocol-Specific Errors

```go
// A2A Errors
var (
    ErrTaskNotFound = errors.New("task not found")
    ErrInvalidMessage = errors.New("invalid message format")
)

// SAGE Errors
var (
    ErrInvalidSignature = errors.New("invalid signature")
    ErrDIDNotResolved = errors.New("DID resolution failed")
    ErrReplayAttack = errors.New("nonce already used")
)
```

### No Fallback

A SAGE message that cannot be signed or verified fails, also when the registry is
unreachable. It is never sent or accepted as an A2A message instead: an attacker
could otherwise get an unsigned message accepted by disturbing the lookup.

## Testing

### Protocol Mocking

```go
type MockProtocol struct {
    SendMessageFunc func(ctx context.Context, msg *Message) (*Response, error)
}

func (m *MockProtocol) SendMessage(ctx context.Context, msg *Message) (*Response, error) {
    return m.SendMessageFunc(ctx, msg)
}

// Test
func TestAgentWithMockProtocol(t *testing.T) {
    mock := &MockProtocol{
        SendMessageFunc: func(ctx context.Context, msg *Message) (*Response, error) {
            return &Response{Text: "Mocked response"}, nil
        },
    }

    agent := adk.NewAgent("test").
        WithProtocol(mock).
        Build()

    resp, err := agent.SendMessage(ctx, msg)
    assert.NoError(t, err)
    assert.Equal(t, "Mocked response", resp.Text)
}
```

---

[← Architecture Overview](overview.md) | [Message Flow →](message-flow.md)
