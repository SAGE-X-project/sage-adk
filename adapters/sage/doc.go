// Copyright (C) 2025 sage-x-project
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as
// published by the Free Software Foundation, either version 3 of the
// License, or (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

// SPDX-License-Identifier: LGPL-3.0-or-later

// Package sage is the adapter for the SAGE protocol, 0.9.0-draft.1.1.
//
// An Adapter is one agent. It sends a types.Message as the payload of a signed
// envelope, over HTTP with an RFC 9421 signature around it, and returns the
// signed reply. A NetworkServer receives such messages at POST /messages. Both
// are made with the packages core/httpwire and core/wire of the sage library;
// this package adds no check and no format of its own to them, except that the
// message in the payload must say the same as its envelope.
//
// There is no mode without signatures, and no older format is accepted.
//
// # Keys and identities
//
// The signing key of an agent is in the encrypted key store of sage
// (KeyManager). A key in a PEM, JWK or hex file is imported into it with
// "sage-crypto import". The owner lists the public key for the DID of the agent
// in the registry. Peers take the key from there, never from a message.
//
// The registry is one contract on one network. A DID names the chain, as in
// "did:sage:ethereum:my-agent", and not the network, so the configuration does.
// The records are read from two or more independent nodes that must agree. One
// node is enough only if its operator is the operator of the agent
// (SingleTrustedNode), because that node decides which agents exist.
//
// # Usage
//
//	cfg := &config.SAGEConfig{
//	    Network:         "sepolia",
//	    DID:             "did:sage:ethereum:my-agent",
//	    RPCEndpoint:     "https://node-a.example",
//	    RPCEndpoints:    []string{"https://node-b.example"},
//	    ContractAddress: "0x...",
//	    PrivateKeyPath:  "./keys", // directory of the key store
//	    CacheEnabled:    true,     // as in config.DefaultConfig
//	}
//	adapter, err := sage.NewAdapter(cfg, passphrase)
//
//	// Send. Without an Endpoint in the options the message goes to the one
//	// that the registry has for the remote agent.
//	peer, err := adapter.Peer("did:sage:ethereum:other-agent", sage.PeerOptions{})
//	reply, err := peer.Request(ctx, msg)
//
//	// Receive.
//	server, err := sage.NewNetworkServer(adapter, sage.ServerConfig{
//	    Addr: ":8443", Origin: "https://my-agent.example",
//	}, handler)
//	err = server.StartTLS("cert.pem", "key.pem")
//
// # Limits
//
//   - The nonces of received messages are in memory. For the first minute after
//     a start, an agent refuses messages, because it cannot know whether it had
//     received them before. Several processes of one agent, or several adapters
//     in one process, need NewAdapterFor with a replay store that they share.
//   - Signatures hide nothing. TLS is required, except to a loopback address.
//   - An HTTP body is at most 1 MiB and has the message in base64, so a message or
//     a reply is a little less than 768 KiB of JSON. A MessageID, ContextID or
//     TaskID is at most 128 printable ASCII characters.
//   - 1000 messages of one agent within six minutes, unless
//     config.SAGEConfig.MaxMessagesPerPeer says more.
//   - Messages of agents that were not seen before wait in line for the registry
//     (Limits). See there what a flood of them can still do.
//   - A key that its owner revoked is used until the block with the revocation is
//     final, and then for up to CacheTTL. A node that is behind can add to that:
//     blocks up to 30 minutes old are used.
//   - The log says why a message was refused; the peer does not learn it.
//   - Streaming is not implemented, and ReceiveMessage is not either: a
//     NetworkServer hands its messages to a handler.
package sage
