# SAGE Protocol Agent

A secure AI chatbot agent using SAGE ADK with blockchain-based identity verification and the SAGE protocol.

> **This example does not run yet.** The builder has no server for the SAGE protocol,
> so `Build` returns "not implemented". For agents that exchange SAGE messages see
> [sage-enabled-agent](../sage-enabled-agent/).

## Features

- **SAGE Protocol**: Blockchain-secured agent communication
- **DID (Decentralized Identity)**: Verified agent identity on-chain
- **Signed Messages**: Every message and reply is signed
- **OpenAI Integration**: AI-powered conversational agent
- **Configurable Networks**: Supports Ethereum, Sepolia and local chains
- **Graceful Shutdown**: Clean lifecycle management

## Prerequisites

- Go 1.21 or later
- OpenAI API key
- Blockchain RPC endpoint (e.g., Alchemy, Infura)
- SAGE contract deployed on target network
- The signing key of the agent in an encrypted key store

## Setup

### 1. Generate Agent Keys

Make the signing key of your agent with [key-generation](../key-generation/).

### 2. Register Agent DID

Register the DID of your agent, such as `did:sage:ethereum:my-agent`, with its public
key in the agent registry of your network.

### 3. Configure Environment

Set the required environment variables:

```bash
# OpenAI API Key (required)
export OPENAI_API_KEY="sk-your-openai-api-key"

# SAGE Configuration (all optional with defaults)
export SAGE_NETWORK="sepolia"                                    # Network: ethereum, sepolia, local
export SAGE_DID="did:sage:ethereum:my-agent"                    # Your agent's DID
export SAGE_RPC_ENDPOINT="https://eth-sepolia.g.alchemy.com/v2/YOUR-API-KEY"
export SAGE_CONTRACT_ADDRESS="0x0000000000000000000000000000000000000000"
export SAGE_PRIVATE_KEY_PATH="./keys"                           # Directory of the key store
```

### 4. Run the Agent

```bash
go run -tags examples main.go
```

The agent will start listening on `http://localhost:8080`.

**Note:** The `-tags examples` flag is required because example files are excluded from normal builds.

## Configuration

### Supported Networks

The SAGE protocol supports multiple blockchain networks:

| Network | Chain ID | Environment | Description |
|---------|----------|-------------|-------------|
| `ethereum` / `mainnet` | 1 | Production | Ethereum Mainnet |
| `sepolia` | 11155111 | Testnet | Ethereum Sepolia Testnet |
| `goerli` | 5 | Testnet | Ethereum Goerli Testnet (deprecated) |
| `local` / `localhost` | 31337 | Development | Local Hardhat/Anvil |

### Configuration Options

```go
&config.SAGEConfig{
    Enabled:         true,                  // Enable SAGE protocol
    Network:         "sepolia",             // Blockchain network
    DID:             "did:sage:...",        // Agent's DID
    RPCEndpoint:     "https://...",         // Two or more nodes that must agree
    RPCEndpoints:    []string{"https://..."},
    ContractAddress: "0x...",               // SAGE contract address
    PrivateKeyPath:  "./keys",             // Directory of the encrypted key store
    CacheEnabled:    true,                  // Enable DID resolution cache
    CacheTTL:        1 * time.Minute,       // At most one minute
}
```

## Architecture

```
┌─────────────────┐
│   User/Client   │
│  (with DID)     │
└────────┬────────┘
         │ SAGE Protocol
         │ (Signed, over TLS)
         ↓
┌─────────────────────────┐
│    SAGE Agent           │
│    (Port 8080)          │
├─────────────────────────┤
│  1. Resolve DID         │
│  2. Verify Signature    │
│  3. Process with LLM    │
│  4. Sign Response       │
└─────────────────────────┘
         │
         ↓
┌─────────────────────────┐
│  Blockchain Network     │
│  - DID Resolution       │
│  - Public Key Registry  │
└─────────────────────────┘
```

### Key Components

1. **FromSAGEConfig Builder**: Convenience method for SAGE-enabled agents
   ```go
   agent := builder.FromSAGEConfig(sageConfig).
       WithLLM(provider).
       Build()
   ```

2. **Automatic Protocol Selection**: `FromSAGEConfig()` automatically sets `ProtocolSAGE`

3. **Blockchain Integration**:
   - DID resolution via smart contract
   - On-chain public key verification
   - Network-specific chain ID mapping

4. **Security Features**:
   - Ed25519 signature verification
   - Replay protection
   - Confidentiality by TLS

## Usage

### Sending Messages to SAGE Agent

To communicate with a SAGE agent, you need your own DID in the registry, its signing
key, and the DID of the other agent:

```go
adapter, err := sage.NewAdapter(cfg, passphrase)
peer, err := adapter.Peer("did:sage:ethereum:other-agent", sage.PeerOptions{})
reply, err := peer.Request(ctx, message)
```

See [sage-enabled-agent](../sage-enabled-agent/) for a complete program.

## Security Considerations

### Key Management
- Store private keys securely (use hardware wallets in production)
- Never commit keys to version control
- Use environment-specific keys (dev/staging/prod)
- Rotate keys periodically

### DID Registration
- Ensure DID is registered on-chain before starting agent
- Verify public key matches your private key
- Monitor for unauthorized DID updates

### Network Security
- Use HTTPS for RPC endpoints
- Validate contract addresses
- Monitor for suspicious message patterns
- Implement rate limiting

## Error Handling

The agent handles various error scenarios:

| Error | Handling |
|-------|----------|
| Missing API key | Fatal error at startup |
| Invalid SAGE config | Fatal error at startup |
| Missing/invalid private key | Fatal error at startup |
| DID resolution failure | Log error, reject message |
| Signature verification failure | Reject message |
| LLM failure | Log error, return error to client |

## Troubleshooting

### "Failed to load private key"
- `SAGE_PRIVATE_KEY_PATH` is the directory of the encrypted key store, not a key file
- Only your user may have access to the directory and its files
- Import a PEM or JWK key with `sage-crypto import`

### "DID resolution failed"
- Verify DID is registered on-chain
- Check RPC endpoint connectivity
- Confirm contract address is correct
- Ensure network name matches chain ID

### "Signature verification failed"
- Ensure sender's DID is registered on-chain
- Verify sender is using correct private key
- Check for clock skew between systems

## Example: Config from YAML

You can also load SAGE configuration from a YAML file:

```yaml
# config.yaml
sage:
  enabled: true
  network: sepolia
  did: did:sage:ethereum:my-agent
  rpc_endpoint: https://node-a.example
  rpc_endpoints: [https://node-b.example]
  contract_address: "0x0000000000000000000000000000000000000000"
  private_key_path: ./keys

llm:
  provider: openai
  api_key: ${OPENAI_API_KEY}
  model: gpt-3.5-turbo
  max_tokens: 2000
  temperature: 0.7
```

Load and use:

```go
cfg, err := config.LoadFromFile("config.yaml")
if err != nil {
    log.Fatal(err)
}

agent := builder.FromSAGEConfig(&cfg.SAGE).
    WithLLM(provider).
    Build()
```

## Next Steps

- Implement multi-agent communication
- Add conversation history with blockchain audit trail
- Implement streaming responses
- Add custom tools/functions
- Deploy to production environment
- Monitor agent performance and security

## Related Examples

- **simple-agent**: Basic A2A protocol agent without SAGE
- **key-generation**: Generate and manage Ed25519 keys
- **did-registration**: Register DIDs on blockchain
- **multi-agent**: Multiple SAGE agents communicating

## License

LGPL-3.0-or-later
