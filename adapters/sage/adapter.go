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

package sage

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/sage-x-project/sage/core/clock"
	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/fetch"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/replay"
	"github.com/sage-x-project/sage/core/secret"

	"github.com/sage-x-project/sage-adk/config"
	"github.com/sage-x-project/sage-adk/core/protocol"
	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// replayCapacity bounds the memory for the nonces of received messages. When it
// is full, messages are refused until old nonces expire.
var replayCapacity = replay.Capacity{PerOwner: 1_000, PerScope: 50_000, Total: 100_000}

// Adapter implements the ProtocolAdapter interface for the SAGE protocol. It is
// one agent: it signs what it sends as that agent, and the servers made for it
// (NewNetworkServer) accept only messages to that agent.
type Adapter struct {
	agent httpwire.Config

	// Whoever registered a remote agent chose the endpoint in the registry, so
	// the client for it reaches public addresses only. The operator client is
	// for SetRemoteEndpoint.
	registry *httpwire.Client
	operator *httpwire.Client

	mu             sync.RWMutex
	remoteAgent    did.DID
	remoteEndpoint string
}

// NewAdapter creates the adapter of the agent cfg.DID. Its signing key comes
// from the encrypted key store at cfg.PrivateKeyPath, and the keys of its peers
// from the registry of cfg.Network. There is no adapter without them.
//
// The nonces of received messages are in memory. So for the first minute after
// a start, the adapter refuses messages that could have been received before
// it. Use one adapter for all servers of the agent in a process. An agent with
// several processes needs NewAdapterFor and a replay store that they share.
func NewAdapter(cfg *config.SAGEConfig, passphrase secret.Bytes) (*Adapter, error) {
	return newAdapter(cfg, passphrase, clock.System(), slog.Default())
}

func newAdapter(cfg *config.SAGEConfig, passphrase secret.Bytes, c clock.Clock, log *slog.Logger) (*Adapter, error) {
	refuse := func(err error) (*Adapter, error) {
		return nil, errors.ErrConfigurationError.WithMessage("invalid SAGE configuration").Wrap(err)
	}
	options, err := FromADKConfig(cfg)
	if err != nil {
		return refuse(err)
	}
	self, err := did.Parse(options.LocalDID)
	if err != nil {
		return refuse(err)
	}
	if self.Chain() != did.ChainEthereum {
		return refuse(fmt.Errorf("the registry of %s lists no agents of the chain in the DID", cfg.Network))
	}
	settings, err := newSettings(options, log)
	if err != nil {
		return refuse(err)
	}
	resolver, err := newDIDResolver(options, c, settings)
	if err != nil {
		return refuse(err)
	}
	keys, err := NewKeyManager(options.KeyStore.Directory)
	if err != nil {
		return refuse(err)
	}
	signer, err := keys.Signer(options.LocalDID, passphrase)
	if err != nil {
		return refuse(err)
	}
	store, err := replay.NewMemStore(c, replayCapacity)
	if err != nil {
		return refuse(err)
	}
	return NewAdapterFor(httpwire.Config{
		Clock: c, Settings: settings, Store: store, Resolver: resolver.Resolver(), Self: self, Signer: signer,
	})
}

// NewAdapterFor creates the adapter of an agent that the host describes itself,
// for example with a key in an HSM or a replay store that several processes
// share. Every member of agent is required.
func NewAdapterFor(agent httpwire.Config) (*Adapter, error) {
	refuse := func(err error) (*Adapter, error) {
		return nil, errors.ErrConfigurationError.WithMessage("invalid SAGE agent").Wrap(err)
	}
	public, err := fetch.NewRegistry(fetch.RegistryOptions{Options: fetch.DefaultOptions()})
	if err != nil {
		return refuse(err)
	}
	chosen, err := fetch.NewOperator(fetch.DefaultOptions())
	if err != nil {
		return refuse(err)
	}
	registry, err := httpwire.NewClient(agent, public)
	if err != nil {
		return refuse(err)
	}
	operator, err := httpwire.NewClient(agent, chosen)
	if err != nil {
		return refuse(err)
	}
	return &Adapter{agent: agent, registry: registry, operator: operator}, nil
}

// Name returns the adapter name.
func (a *Adapter) Name() string {
	return "sage"
}

// SetRemoteAgent sets the DID of the agent that messages go to. Each message is
// signed for that agent, and only its signature makes an answer valid.
func (a *Adapter) SetRemoteAgent(agentDID string) error {
	d, err := did.Parse(agentDID)
	if err != nil {
		return errors.ErrInvalidInput.WithMessage("invalid DID of the remote agent").Wrap(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.remoteAgent = d
	return nil
}

// SetRemoteEndpoint sets the address of the remote agent, a scheme and an
// authority such as "https://agent.example", for messages that do not go to the
// endpoint in the registry. Loopback and private addresses are allowed, so the
// endpoint must be the choice of the operator and not come from a peer.
func (a *Adapter) SetRemoteEndpoint(endpoint string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.remoteEndpoint = endpoint
}

// GetRemoteEndpoint returns the configured remote endpoint.
func (a *Adapter) GetRemoteEndpoint() string {
	_, endpoint := a.remote()
	return endpoint
}

func (a *Adapter) remote() (did.DID, string) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.remoteAgent, a.remoteEndpoint
}

// SendMessage sends a signed message to the remote agent and drops the reply.
// It returns nil only if the remote agent signed that it accepted the message.
func (a *Adapter) SendMessage(ctx context.Context, msg *types.Message) error {
	_, err := a.Request(ctx, msg)
	return err
}

// Request sends a signed message to the remote agent and returns its verified
// reply, or nil if it accepted the message without one. The security metadata of
// msg are not sent, because the signature is made over the whole message.
//
// After an error it is not known whether the message arrived. An error that is
// core.ErrAuthentication means that no answer of the remote agent came back.
func (a *Adapter) Request(ctx context.Context, msg *types.Message) (*types.Message, error) {
	if msg == nil {
		return nil, errors.ErrInvalidInput.WithMessage("message is nil")
	}
	payload, err := encodeMessage(msg)
	if err != nil {
		return nil, errors.ErrInvalidInput.WithMessage("message validation failed").Wrap(err)
	}
	peer, endpoint := a.remote()
	if peer.IsZero() {
		return nil, errors.ErrConfigurationError.WithMessage("no remote agent is set")
	}
	client := a.operator
	if endpoint == "" {
		client = a.registry
		if endpoint, err = a.registeredEndpoint(ctx, peer); err != nil {
			return nil, err
		}
	}
	answer, err := client.Send(ctx, endpoint, envelope(msg, peer, payload))
	if err != nil {
		return nil, notSent(err)
	}
	return openReply(answer)
}

func (a *Adapter) registeredEndpoint(ctx context.Context, peer did.DID) (string, error) {
	agent, err := did.ResolveAgent(ctx, a.agent.Resolver, peer, did.Policy{Clock: a.agent.Clock, Settings: a.agent.Settings})
	if err != nil {
		return "", notSent(err)
	}
	endpoint := agent.Profile().Endpoint
	if endpoint == "" {
		return "", errors.ErrConfigurationError.WithMessage("the registry has no endpoint for the remote agent")
	}
	return endpoint, nil
}

// ReceiveMessage is not implemented: messages come in through a NetworkServer,
// which hands them to its handler.
func (a *Adapter) ReceiveMessage(ctx context.Context) (*types.Message, error) {
	return nil, errors.ErrNotImplemented.WithMessage("SAGE messages are received by a NetworkServer")
}

// Verify refuses every message. A SAGE signature covers the envelope and the
// HTTP request around a message, and a NetworkServer checks both before its
// handler gets the message. What is in a types.Message alone proves nothing,
// also when it has the signature of an earlier version.
func (a *Adapter) Verify(ctx context.Context, msg *types.Message) error {
	return errors.ErrSignatureInvalid.WithMessage("a message without its SAGE envelope cannot be verified")
}

// SupportsStreaming returns false as SAGE streaming is not implemented.
func (a *Adapter) SupportsStreaming() bool {
	return false
}

// Stream is not implemented.
func (a *Adapter) Stream(ctx context.Context, fn protocol.StreamFunc) error {
	return errors.ErrNotImplemented.WithMessage("SAGE streaming not implemented")
}
