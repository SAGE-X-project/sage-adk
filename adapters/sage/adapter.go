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
	stderrors "errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/sage-x-project/sage/core"
	"github.com/sage-x-project/sage/core/clock"
	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/obs"
	"github.com/sage-x-project/sage/core/replay"
	"github.com/sage-x-project/sage/core/secret"

	"github.com/sage-x-project/sage-adk/config"
	"github.com/sage-x-project/sage-adk/core/protocol"
	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// DefaultMaxMessagesPerPeer is the default of config.SAGEConfig.MaxMessagesPerPeer.
const DefaultMaxMessagesPerPeer = 1_000

// maxMessagesPerPeer keeps the memory for nonces within some gigabytes.
const maxMessagesPerPeer = 1_000_000

// replayCapacity bounds the memory for the nonces of received messages, which
// are kept for six minutes. When it is full, messages are refused until old
// nonces expire. A message has one nonce in its envelope and one in its HTTP
// signature, each in a scope of its own.
func replayCapacity(perPeer int) replay.Capacity {
	all := max(50_000, 10*perPeer)
	return replay.Capacity{PerOwner: perPeer, PerScope: all, Total: 2 * all}
}

// replayLog is a store that says in the log that it is full, which the verifiers
// report like any other refused message.
type replayLog struct {
	replay.Store
	clock    clock.Clock
	settings core.Settings

	mu   sync.Mutex
	told time.Time
}

// Reserve implements replay.Store.
func (l *replayLog) Reserve(ctx context.Context, r replay.Reservation) error {
	err := l.Store.Reserve(ctx, r)
	if stderrors.Is(err, replay.ErrFull) && l.tell() {
		l.settings.Trace(ctx, obs.Event{
			Outcome: obs.OutcomeDiagnostic, Stage: obs.StageReplay, Subject: obs.Unverified(r.Owner),
			Detail: obs.Known("no room for the nonces of more messages, so they are refused until old ones expire: see MaxMessagesPerPeer"),
		})
	}
	return err
}

func (l *replayLog) tell() bool {
	now, err := clock.Read(l.clock)
	if err != nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.told.IsZero() && now.Sub(l.told) < quietTime {
		return false
	}
	l.told = now
	return true
}

// Adapter implements the ProtocolAdapter interface for the SAGE protocol. It is
// one agent: what its peers send (Peer) is signed as that agent, and the servers
// made for it (NewNetworkServer) accept only messages to that agent. It does not
// change and is safe for concurrent use.
type Adapter struct {
	agent httpwire.Config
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
	store, err := replay.NewMemStore(c, replayCapacity(options.MaxMessagesPerPeer))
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
	if agent.Store != nil {
		agent.Store = &replayLog{Store: agent.Store, clock: agent.Clock, settings: agent.Settings}
	}
	a := &Adapter{agent: agent}
	// A client checks the whole agent, and a wrong one must not wait for its
	// first message to be noticed.
	if _, err := a.Peer(agent.Self.String(), PeerOptions{}); err != nil {
		return nil, errors.ErrConfigurationError.WithMessage("invalid SAGE agent").Wrap(err)
	}
	return a, nil
}

// Name returns the adapter name.
func (a *Adapter) Name() string {
	return "sage"
}

// SendMessage is not possible without a recipient, which the signature covers. A
// Peer is the ProtocolAdapter that sends to one.
func (a *Adapter) SendMessage(ctx context.Context, msg *types.Message) error {
	return errors.ErrNotImplemented.WithMessage("a SAGE message needs a recipient: send it with Adapter.Peer")
}

// ReceiveMessage is not implemented: messages come in through a NetworkServer,
// which hands them to its handler.
func (a *Adapter) ReceiveMessage(ctx context.Context) (*types.Message, error) {
	return nil, errors.ErrNotImplemented.WithMessage("SAGE messages are received by a NetworkServer")
}

// Verify returns nil for the message that a server of this adapter has just
// handed to its handler, with the context of that call, and refuses every other
// one. A SAGE signature covers the envelope and the HTTP request around a
// message, and the server has checked both. What is in a types.Message alone
// proves nothing, also when it has the signature of an earlier version.
func (a *Adapter) Verify(ctx context.Context, msg *types.Message) error {
	d, ok := ctx.Value(deliveredKey{}).(delivered)
	if !ok || d.by != a || d.msg != msg || msg.Security == nil || msg.Security.AgentDID != d.signer {
		return errors.ErrSignatureInvalid.WithMessage("a message without its SAGE envelope cannot be verified")
	}
	return nil
}

// SupportsStreaming returns false as SAGE streaming is not implemented.
func (a *Adapter) SupportsStreaming() bool {
	return false
}

// Stream is not implemented.
func (a *Adapter) Stream(ctx context.Context, fn protocol.StreamFunc) error {
	return errors.ErrNotImplemented.WithMessage("SAGE streaming not implemented")
}
