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
	"net/http"
	"time"

	"github.com/sage-x-project/sage/core/httpwire"

	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// MessageHandlerFunc handles a message that passed every check of SAGE.
// Security.AgentDID of the message is the agent that signed it, and the other
// parts are what that agent says. A reply is signed and sent back; nil means
// that the message was accepted without one. After an error the peer learns only
// that there was one.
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
}

// NetworkServer receives the SAGE messages for one agent at POST /messages.
type NetworkServer struct {
	httpServer *http.Server
	plaintext  httpwire.Plaintext
}

// NewNetworkServer creates a server for the agent of the adapter. The handler
// gets only messages that were signed for this agent and for the origin of cfg,
// by an active agent of the registry, and each of them once. Every other request
// gets the same answer, and the log says why it was refused.
func NewNetworkServer(adapter *Adapter, cfg ServerConfig, handler MessageHandlerFunc) (*NetworkServer, error) {
	if adapter == nil || handler == nil {
		return nil, errors.ErrInvalidInput.WithMessage("a SAGE server needs an adapter and a handler")
	}
	messages, err := httpwire.NewServer(adapter.agent, httpwire.ServerOptions{
		Origin: cfg.Origin, Plaintext: cfg.Plaintext, Handler: adapter.deliver(handler),
	})
	if err != nil {
		return nil, errors.ErrConfigurationError.WithMessage("invalid SAGE server").Wrap(err)
	}

	mux := http.NewServeMux()
	mux.Handle(httpwire.Path, messages)
	mux.HandleFunc("/health", handleHealth)

	return &NetworkServer{
		plaintext: cfg.Plaintext,
		httpServer: &http.Server{
			Addr:              cfg.Addr,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    1 << 20, // 1 MB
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

// Start starts the server without TLS. It needs a ServerConfig that allows
// plaintext.
func (ns *NetworkServer) Start() error {
	if ns.plaintext == httpwire.PlaintextRefused {
		return errors.ErrConfigurationError.WithMessage("a server without TLS would refuse every message: use StartTLS or set Plaintext")
	}
	return ns.httpServer.ListenAndServe()
}

// StartTLS starts the server with the certificate and key in these PEM files.
func (ns *NetworkServer) StartTLS(certFile, keyFile string) error {
	return ns.httpServer.ListenAndServeTLS(certFile, keyFile)
}

// Stop gracefully stops the HTTP server.
func (ns *NetworkServer) Stop(ctx context.Context) error {
	return ns.httpServer.Shutdown(ctx)
}

// Addr returns the server address.
func (ns *NetworkServer) Addr() string {
	return ns.httpServer.Addr
}
