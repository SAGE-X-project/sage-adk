# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Initial project structure
- Core agent abstraction layer
- A2A protocol adapter (sage-a2a-go integration)
- SAGE protocol adapter (sage security integration)
- LLM provider abstraction (OpenAI, Anthropic, Gemini)
- Fluent API builder pattern
- HTTP server implementation
- Storage backends (Memory, Redis, PostgreSQL)
- Configuration management (YAML, ENV)
- Protocol switching logic (A2A/SAGE/Auto)
- Comprehensive documentation
- Example projects
- Docker support
- Makefile for common tasks
- `sage.Limits` and `ServerConfig.Middleware`: a SAGE server bounds the requests of
  an address and the registry lookups for senders that it does not know, of which one
  address gets a part only
- `SAGEConfig.MaxMessagesPerPeer`, `ServerConfig.HandlerTimeout`,
  `PeerOptions.Timeout` and `PeerOptions.RootCAs`

### Changed
- The SAGE adapter uses the `core` and `adapters` modules of sage at their first
  release `v0.9.0-draft.1.1`. The root module of sage, which the older formats
  need, stays at commit `3a65bad378c6`, and did-go at `6cd2c9c6cbe8`.
- **Breaking**: the SAGE adapter speaks SAGE 0.9.0-draft.1.1 (signed envelopes and
  RFC 9421 over `POST /messages`) and refuses every message in an older format.
  Both sides of a conversation have to be updated.
- **Breaking**: `sage.NewAdapter` takes the passphrase of the key store, and fails
  without a signing key, a registry and nodes to read it from
- **Breaking**: `SAGEConfig.PrivateKeyPath` is the directory of an encrypted key
  store. `sage-crypto import` takes over an existing PEM, JWK or hex key.
- **Breaking**: the registry is read from two or more nodes that must agree
  (`RPCEndpoints`), or from one that `SingleTrustedNode` declares as trusted
- **Breaking**: `sage.NewNetworkServer` takes an adapter and a `ServerConfig`, and
  its handler gets verified messages only
- **Breaking**: `sage.KeyManager` and `sage.DIDResolver` use the types of the new
  sage modules
- **Breaking**: an unknown SAGE network is an error and no longer the local one
- **Breaking**: a setting in the `sage` section of a configuration file that
  `SAGEConfig` does not have is an error, and so is `cache_enabled: false` for the
  SAGE adapter. The environment variables `SAGE_HANDSHAKE_ENABLED`,
  `SAGE_ENCRYPTION_ENABLED` and `SAGE_SIGNATURE_REQUIRED` are an error too, also
  without SAGE.
- **Breaking**: the clients in `client` return `ErrNotImplemented` for SAGE, in the
  SAGE mode and for a message with SAGE metadata. They cannot sign.
- **Breaking**: `message.Router` gives a message that names its signer to the handler
  only after the SAGE adapter has verified it
- **Breaking**: `Adapter.Peer` returns the handle that sends to one other agent.
  `Adapter.SendMessage` alone has no recipient and returns an error.

### Deprecated
- N/A

### Removed
- **Breaking**: `SignMessageRFC9421`, `VerifyMessageRFC9421`, `SigningManager`,
  `TransportManager` and the other parts of the handshake with its own signature
  format
- **Breaking**: the session encryption between agents. SAGE signatures hide nothing,
  so confidentiality comes from TLS.
- **Breaking**: `sage.NetworkClient`, and `SetRemoteEndpoint` and
  `GetRemoteEndpoint` of `sage.Adapter`. Use `Adapter.Peer`.
- **Breaking**: `sage.NewMultiChainDIDResolver`, `VerifyMetadata`,
  `ListAgentsByOwner` and `Search` of `sage.DIDResolver`, and the Kaia networks
- **Breaking**: `WithKeyPair` and `WithKeyPath` of the builder, which had no effect

### Fixed
- N/A

### Security
- SAGE protocol integration for secure communication
- DID-based identity verification
- RFC 9421 message signatures
- Messages without a signature are neither sent nor accepted by the SAGE adapter

## [0.1.0] - TBD

### Added
- Initial alpha release
- Basic agent functionality
- A2A protocol support
- SAGE security features
- LLM integrations
- Documentation

---

## Release Notes

### Version 0.1.0 (Alpha)

This is the initial alpha release of SAGE ADK. The framework provides:

**Core Features:**
- Agent builder with fluent API
- A2A protocol support via sage-a2a-go
- SAGE security protocol integration
- Multi-LLM support (OpenAI, Anthropic, Gemini)
- Flexible storage backends
- Production-ready features (metrics, health checks, logging)

**Known Limitations:**
- API may change before 1.0.0 release
- Limited test coverage in some areas
- Documentation in progress

**Breaking Changes:**
- N/A (initial release)

**Migration Guide:**
- N/A (initial release)

---

[Unreleased]: https://github.com/sage-x-project/sage-adk/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/sage-x-project/sage-adk/releases/tag/v0.1.0
