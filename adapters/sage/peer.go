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
	"crypto/x509"
	stderrors "errors"
	"fmt"
	"time"

	"github.com/sage-x-project/sage/adapters/registry/ethereum"
	"github.com/sage-x-project/sage/core"
	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/fetch"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/obs"
	"github.com/sage-x-project/sage/core/wire"

	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// DefaultPeerTimeout is a little longer than DefaultHandlerTimeout, so that the
// answer of a handler that used all of its time still arrives.
const DefaultPeerTimeout = DefaultHandlerTimeout + 30*time.Second

// PeerOptions say how to reach a remote agent. The zero value is for an agent
// that is reached at its endpoint in the registry.
type PeerOptions struct {
	// Endpoint is the address of the remote agent, a scheme and an authority
	// such as "https://agent.example", for messages that do not go to the
	// endpoint in the registry. Loopback and private addresses are allowed, so
	// it must be the choice of the operator and not come from a peer.
	Endpoint string

	// Timeout bounds one message, from the lookup of the remote agent to the
	// end of its answer. Zero is DefaultPeerTimeout. A context can end earlier.
	Timeout time.Duration

	// RootCAs replaces the certificate authorities of the system, for a remote
	// agent with a certificate of a private one.
	RootCAs *x509.CertPool
}

// sender keeps the embedded Adapter out of reach of other packages.
type sender = Adapter

// Peer sends messages to one remote agent. It is the ProtocolAdapter for that
// agent. It does not change and is safe for concurrent use, so a message cannot
// go to another agent or to the address of another agent.
type Peer struct {
	*sender
	peer     did.DID
	endpoint string
	timeout  time.Duration
	client   *httpwire.Client
}

// Peer returns the handle for the remote agent with this DID. Each message is
// signed for that agent, and only its signature makes an answer valid. Peer
// contacts nobody.
func (a *Adapter) Peer(agentDID string, options PeerOptions) (*Peer, error) {
	d, err := did.Parse(agentDID)
	if err != nil {
		return nil, errors.ErrInvalidInput.WithMessage("invalid DID of the remote agent").Wrap(err)
	}
	limits := fetch.DefaultOptions()
	limits.RootCAs = options.RootCAs
	limits.Timeout = options.Timeout
	if limits.Timeout == 0 {
		limits.Timeout = DefaultPeerTimeout
	}
	// Whoever registered the remote agent chose the endpoint in the registry,
	// so the client for it reaches public addresses only.
	var web *fetch.Client
	if options.Endpoint == "" {
		web, err = fetch.NewRegistry(fetch.RegistryOptions{Options: limits})
	} else {
		web, err = fetch.NewOperator(limits)
	}
	if err != nil {
		return nil, errors.ErrConfigurationError.WithMessage("invalid options of the remote agent").Wrap(err)
	}
	client, err := httpwire.NewClient(a.agent, web)
	if err != nil {
		return nil, errors.ErrConfigurationError.WithMessage("the adapter is not valid").Wrap(err)
	}
	return &Peer{sender: a, peer: d, endpoint: options.Endpoint, timeout: limits.Timeout, client: client}, nil
}

// DID returns the DID of the remote agent.
func (p *Peer) DID() string { return p.peer.String() }

// SendMessage sends a signed message to the remote agent and drops the reply.
// It returns nil only if the remote agent signed that it accepted the message.
// For errors see Request.
func (p *Peer) SendMessage(ctx context.Context, msg *types.Message) error {
	_, err := p.Request(ctx, msg)
	return err
}

// Request sends a signed message to the remote agent and returns its verified
// reply, or nil if it accepted the message without one. The security metadata of
// msg are not sent, because the signature is made over the whole message.
//
// Nothing is sent when the message is not valid or too large
// (errors.ErrInvalidInput), or when the registry does not list the remote agent
// (errors.ErrDIDNotFound), lists it as inactive (errors.ErrAgentInactive), or
// cannot be read. The text of the error then says so. After other errors it is
// not known whether the message arrived. A second call signs a new message, so it
// can make the remote handler run twice; a handler that must not do that compares
// the MessageID. An error is core.ErrAuthentication when the registry or the
// answer does not prove the remote agent.
func (p *Peer) Request(ctx context.Context, msg *types.Message) (*types.Message, error) {
	if msg == nil {
		return nil, errors.ErrInvalidInput.WithMessage("message is nil")
	}
	payload, err := encodeMessage(msg)
	if err != nil {
		return nil, errors.ErrInvalidInput.WithMessage("message validation failed").Wrap(err)
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	// An answer can only be verified for an active agent of the registry, so
	// nothing is sent to another one.
	agent, err := p.lookUp(ctx)
	if err != nil {
		return nil, err
	}
	endpoint := p.endpoint
	if endpoint == "" {
		if endpoint = agent.Profile().Endpoint; endpoint == "" {
			return nil, errors.ErrConfigurationError.WithMessage("nothing was sent: the registry has no endpoint for the remote agent")
		}
	}
	answer, err := p.client.Send(ctx, endpoint, envelope(msg, p.peer, payload))
	switch {
	case stderrors.Is(err, core.ErrAuthentication):
		return nil, errors.ErrSignatureInvalid.WithMessage("no signed answer of the remote agent, as when it refuses a message").Wrap(explain(err))
	case stderrors.Is(err, wire.ErrMessage):
		return nil, errors.ErrInvalidInput.WithMessage("nothing was sent").Wrap(err)
	case stderrors.Is(err, fetch.ErrURL), stderrors.Is(err, fetch.ErrAddress):
		return nil, errors.ErrConfigurationError.WithMessage("nothing was sent to the endpoint of the remote agent").Wrap(err)
	case err != nil:
		return nil, errors.ErrOperationFailed.WithMessage("no answer of the remote agent").Wrap(err)
	}
	return openReply(answer)
}

// lookUp is did.ResolveAgent, which drops the error of the resolver. That error
// tells an unknown agent from a wrong registry and from a node that is down.
func (p *Peer) lookUp(ctx context.Context) (did.Agent, error) {
	record, seen, err := p.agent.Resolver.Resolve(ctx, p.peer)
	if err != nil {
		kind := errors.ErrOperationFailed.WithMessage("no usable answer from the registry")
		if stderrors.Is(err, ethereum.ErrNotFound) {
			kind = errors.ErrDIDNotFound
		}
		return did.Agent{}, kind.WithMessage("nothing was sent").Wrap(fmt.Errorf("%w: %w", core.ErrAuthentication, err))
	}
	agent, err := did.Evaluate(ctx, p.peer, record, seen, did.Policy{Clock: p.agent.Clock, Settings: p.agent.Settings})
	if err != nil {
		kind := errors.ErrOperationFailed.WithMessage("the registry does not prove the remote agent")
		var rejected *core.Rejection
		if stderrors.As(err, &rejected) && rejected.Reason() == obs.ReasonInactive {
			kind = errors.ErrAgentInactive
		}
		return did.Agent{}, kind.WithMessage("nothing was sent").Wrap(explain(err))
	}
	return agent, nil
}

// explain adds what this host found out to the text of a Rejection, which is
// always the same. A detail that quotes a peer is left out.
func explain(err error) error {
	var rejected *core.Rejection
	if !stderrors.As(err, &rejected) {
		return err
	}
	if d := rejected.Detail(); !d.IsZero() && !d.Unverified() {
		return fmt.Errorf("%s: %s: %w", rejected.Reason(), d, err)
	}
	return fmt.Errorf("%s: %w", rejected.Reason(), err)
}
