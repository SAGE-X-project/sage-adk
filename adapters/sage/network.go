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
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/sage-x-project/sage/core"
	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/obs"
	"github.com/sage-x-project/sage/core/wire"

	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// Timeouts of a NetworkServer. Reading and looking up come before the handler.
const (
	DefaultHandlerTimeout = 2 * time.Minute

	readHeaderTimeout = 5 * time.Second
	readTimeout       = 30 * time.Second // of the whole request
	lookupTimeout     = 30 * time.Second // of one registry lookup
	answerTimeout     = 10 * time.Second // to sign and write the answer
	maxHandlerTimeout = 24 * time.Hour   // the sum of all has to stay a time.Duration
)

// MessageHandlerFunc handles a message that passed every check of SAGE.
// Security.AgentDID of the message is the agent that signed it, and the other
// parts are what that agent says. A reply is signed and sent back; nil means
// that the message was accepted without one. After an error the peer learns only
// that there was one.
//
// The context ends with ServerConfig.HandlerTimeout, or when the sender is gone.
// A sender that got no answer may sign and send the message again. That is a new
// message for SAGE, so a handler that must not run twice has to remember the
// MessageID together with Security.AgentDID.
//
// Security of the message has no Signature and no Nonce, so the message does not
// pass types.Message.Validate. They are in the envelope, which the server has
// verified, and a field that looks like a signature would only invite a second
// check that proves nothing. Adapter.Verify takes the message, with the context
// of the handler, so the Route of a message.Router can be a handler.
type MessageHandlerFunc func(ctx context.Context, msg *types.Message) (*types.Message, error)

// ServerConfig says where a NetworkServer listens.
type ServerConfig struct {
	// Addr is the TCP address to listen on, such as ":8443".
	Addr string

	// Origin is the scheme and authority that peers use, without a path, such
	// as "https://agent.example". Peers sign it, so a request that was signed
	// for another address is refused. Behind a proxy it is the address of the
	// proxy.
	Origin string

	// Plaintext allows requests without TLS: from a loopback address, or from
	// a proxy that ends TLS. By default there are none.
	Plaintext httpwire.Plaintext

	// HandlerTimeout is how long the handler may take for one message. Zero is
	// DefaultHandlerTimeout, and more than a day is refused. The sender has to
	// wait for longer than that (PeerOptions.Timeout).
	HandlerTimeout time.Duration

	// Limits bounds the work for senders that nobody has verified yet.
	Limits Limits

	// Middleware, if not nil, wraps the handler of the whole server. It sees
	// every request first, before anything in the body is read and before
	// Limits, and can end it. It must pass on the method, the URL, the headers
	// and the body as they are, since the sender signed them. Behind a proxy it
	// can set RemoteAddr to the address that the proxy names, for
	// Limits.RequestsPerAddress.
	Middleware func(http.Handler) http.Handler
}

// NetworkServer receives the SAGE messages for one agent at POST /messages.
type NetworkServer struct {
	httpServer *http.Server
	plaintext  httpwire.Plaintext

	mu    sync.Mutex
	bound string // the address that the server listens on, after Start
}

// NewNetworkServer creates a server for the agent of the adapter. The handler
// gets only messages that were signed for this agent and for the origin of cfg,
// by an active agent of the registry, and each of them once. Every other request
// gets the same answer, and the log says why it was refused.
func NewNetworkServer(adapter *Adapter, cfg ServerConfig, handler MessageHandlerFunc) (*NetworkServer, error) {
	if adapter == nil || handler == nil {
		return nil, errors.ErrInvalidInput.WithMessage("a SAGE server needs an adapter and a handler")
	}
	refuse := func(err error) (*NetworkServer, error) {
		return nil, errors.ErrConfigurationError.WithMessage("invalid SAGE server").Wrap(err)
	}
	timeout := cfg.HandlerTimeout
	if timeout == 0 {
		timeout = DefaultHandlerTimeout
	}
	if timeout < 0 || timeout > maxHandlerTimeout {
		return refuse(fmt.Errorf("HandlerTimeout must be between 0 and %v", maxHandlerTimeout))
	}
	limits, err := cfg.Limits.withDefaults()
	if err != nil {
		return refuse(err)
	}
	// The cache in front of the limit answers for agents that were looked up
	// before. Its records are not older than those of the resolver: the time of
	// the lookup goes with each of them.
	agent, lookups := adapter.agent, newLookupLimit(adapter.agent, limits)
	if agent.Resolver, err = did.NewCachingResolver(agent.Clock, agent.Settings, lookups, serverAgents); err != nil {
		return refuse(err)
	}
	deliver := adapter.deliver(handler, timeout)
	messages, err := httpwire.NewServer(agent, httpwire.ServerOptions{
		Origin: cfg.Origin, Plaintext: cfg.Plaintext,
		Handler: func(ctx context.Context, m wire.VerifiedMessage) (wire.Response, error) {
			lookups.remember(ctx, m.Provenance().Signer())
			return deliver(ctx, m)
		},
	})
	if err != nil {
		return refuse(err)
	}

	mux := http.NewServeMux()
	mux.Handle(httpwire.Path, limitAddresses(messages, agent, limits, cfg.Plaintext))
	mux.HandleFunc("/health", handleHealth)
	var all http.Handler = mux
	if cfg.Middleware != nil {
		if all = cfg.Middleware(mux); all == nil {
			return refuse(stderrors.New("no handler from Middleware"))
		}
	}

	return &NetworkServer{
		plaintext: cfg.Plaintext,
		httpServer: &http.Server{
			Addr:              cfg.Addr,
			Handler:           all,
			ReadHeaderTimeout: readHeaderTimeout,
			ReadTimeout:       readTimeout,
			WriteTimeout:      readTimeout + lookupTimeout + timeout + answerTimeout,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    1 << 20, // 1 MB
			ErrorLog:          log.New(serverLog{agent.Settings}, "", 0),
		},
	}, nil
}

// handleHealth handles health check requests.
func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	// The status is sent. An error here means that the client has gone.
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":  "healthy",
		"service": "sage-adk",
	})
}

// serverLog takes what net/http has to say about connections, and writes it where
// the other events of the agent go. The value of a panic can hold anything, so
// only the address of the request is kept from it.
type serverLog struct{ settings core.Settings }

// panicServing comes after "http: " or "http2: " and before the address.
const panicServing = "panic serving "

// Write implements io.Writer for log.Logger, which calls it once for each line.
func (l serverLog) Write(line []byte) (int, error) {
	said := strings.TrimSpace(string(line))
	if protocol, rest, ok := strings.Cut(said, panicServing); ok {
		address, _, _ := strings.Cut(rest, " ") // with a colon at its end
		said = protocol + panicServing + address + " outside the message handler, value not shown"
	}
	l.settings.Trace(context.Background(), obs.Event{
		Outcome: obs.OutcomeDiagnostic, Stage: obs.StageRead, Detail: obs.Unverified(said),
	})
	return len(line), nil
}

// Start starts the server without TLS. It needs a ServerConfig that allows
// plaintext. It returns when the server ends, with http.ErrServerClosed after
// Stop.
func (ns *NetworkServer) Start() error {
	if ns.plaintext == httpwire.PlaintextRefused {
		return errors.ErrConfigurationError.WithMessage("a server without TLS would refuse every message: use StartTLS or set Plaintext")
	}
	return ns.serve(":http", ns.httpServer.Serve)
}

// StartTLS is Start with the certificate and key in these PEM files.
func (ns *NetworkServer) StartTLS(certFile, keyFile string) error {
	return ns.serve(":https", func(l net.Listener) error { return ns.httpServer.ServeTLS(l, certFile, keyFile) })
}

func (ns *NetworkServer) serve(defaultAddr string, run func(net.Listener) error) error {
	addr := ns.httpServer.Addr
	if addr == "" {
		addr = defaultAddr
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }() // run has closed it, unless it failed early
	ns.mu.Lock()
	ns.bound = l.Addr().String()
	ns.mu.Unlock()
	return run(l)
}

// Stop ends the server. It waits for the messages that are being handled, until
// ctx ends.
func (ns *NetworkServer) Stop(ctx context.Context) error {
	return ns.httpServer.Shutdown(ctx)
}

// Addr returns the address that the server listens on, with the real port for
// port 0. Before Start it is ServerConfig.Addr.
func (ns *NetworkServer) Addr() string {
	ns.mu.Lock()
	defer ns.mu.Unlock()
	if ns.bound != "" {
		return ns.bound
	}
	return ns.httpServer.Addr
}
