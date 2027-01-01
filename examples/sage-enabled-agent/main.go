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

//go:build examples
// +build examples

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sage-x-project/sage-adk/adapters/sage"
	"github.com/sage-x-project/sage-adk/config"
	"github.com/sage-x-project/sage-adk/pkg/types"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/secret"
)

// This example sends a signed message from one agent to another and prints the
// signed reply. Each agent is a process with its own key, and both look up the
// key of the other one in the registry.

func main() {
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch mode {
	case "sender":
		err = send(ctx)
	case "receiver":
		err = receive(ctx)
	default:
		err = fmt.Errorf("unknown mode %q: use sender or receiver", mode)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// openAgent reads the agent from the environment (see .env.example).
func openAgent() (*sage.Adapter, error) {
	cfg := config.DefaultConfig()
	if err := cfg.LoadEnv(); err != nil {
		return nil, err
	}
	passphrase := secret.From([]byte(os.Getenv("SAGE_KEY_PASSPHRASE")))
	defer passphrase.Destroy()
	return sage.NewAdapter(&cfg.SAGE, passphrase)
}

func send(ctx context.Context) error {
	adapter, err := openAgent()
	if err != nil {
		return err
	}
	if err := adapter.SetRemoteAgent(os.Getenv("REMOTE_DID")); err != nil {
		return err
	}
	// Without REMOTE_ENDPOINT the message goes to the endpoint that the
	// registry has for the remote agent.
	adapter.SetRemoteEndpoint(os.Getenv("REMOTE_ENDPOINT"))

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	reply, err := adapter.Request(ctx, types.NewMessage(types.MessageRoleUser, []types.Part{
		types.NewTextPart("Hello Bob, this is Alice."),
	}))
	if err != nil {
		return err
	}
	if reply == nil {
		log.Println("The message was accepted without a reply.")
		return nil
	}
	log.Printf("%s replied: %q", reply.Security.AgentDID, text(reply))
	return nil
}

func receive(ctx context.Context) error {
	adapter, err := openAgent()
	if err != nil {
		return err
	}
	// Without TLS, and so for peers on this machine only. An agent that others
	// reach has an https origin and uses StartTLS.
	server, err := sage.NewNetworkServer(adapter, sage.ServerConfig{
		Addr:      "127.0.0.1:18080",
		Origin:    "http://127.0.0.1:18080",
		Plaintext: httpwire.PlaintextLoopback,
	}, answer)
	if err != nil {
		return err
	}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Start() }()
	log.Printf("Listening on %s. Messages are refused in the first minute after the start.", server.Addr())

	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Stop(ctx); err != nil {
		return err
	}
	if err := <-stopped; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// answer gets only messages whose signature, recipient, age and nonce were
// checked. Security.AgentDID is the agent that signed the message.
func answer(_ context.Context, msg *types.Message) (*types.Message, error) {
	log.Printf("%s says: %q", msg.Security.AgentDID, text(msg))
	return types.NewMessage(types.MessageRoleAgent, []types.Part{
		types.NewTextPart("Hello " + msg.Security.AgentDID + ", message received."),
	}), nil
}

func text(msg *types.Message) string {
	for _, part := range msg.Parts {
		if t, ok := part.(*types.TextPart); ok {
			return t.Text
		}
	}
	return ""
}
