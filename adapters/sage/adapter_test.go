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
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sage-x-project/sage/adapters/keystore/file"
	"github.com/sage-x-project/sage/core"
	"github.com/sage-x-project/sage/core/fetch"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/secret"
	"github.com/sage-x-project/sage/core/wire"

	"github.com/sage-x-project/sage-adk/core/message"
	"github.com/sage-x-project/sage-adk/core/protocol"
	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// TestConfiguredAgents is the whole way: two agents from their configuration,
// with encrypted keys and a registry that both read, a signed message and a
// signed reply.
func TestConfiguredAgents(t *testing.T) {
	w := newWorld(t)
	from, to := w.configured(t, w.config(alice, keyDir(t))), w.configured(t, w.config(bob, keyDir(t)))
	w.clock.Advance(2 * time.Minute)

	box := inbox{reply: func(m *types.Message) (*types.Message, error) {
		reply := types.NewMessage(types.MessageRoleAgent, []types.Part{types.NewTextPart("re: " + textOf(t, m))})
		reply.ContextID, reply.TaskID = m.ContextID, m.TaskID
		return reply, nil
	}}
	toBob := peer(t, from, bob, serve(t, to, box.handle, nil))

	question := text("how much?")
	question.ContextID, question.TaskID = ptr("c-1"), ptr("t-1")
	question.Metadata = map[string]interface{}{"k": "v"}
	before, err := json.Marshal(question)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := toBob.Request(context.Background(), question)
	if err != nil {
		t.Fatal(err)
	}
	if got := textOf(t, reply); got != "re: how much?" || *reply.TaskID != "t-1" {
		t.Errorf("reply %q", got)
	}
	if reply.Security == nil || reply.Security.Mode != types.ProtocolModeSAGE || reply.Security.AgentDID != bob {
		t.Errorf("the reply does not name its signer: %+v", reply.Security)
	}
	got := box.messages()
	if len(got) != 1 {
		t.Fatalf("%d messages", len(got))
	}
	if s := got[0].Security; s == nil || s.Mode != types.ProtocolModeSAGE || s.AgentDID != alice || !s.Timestamp.Equal(testNow.Add(2*time.Minute)) {
		t.Errorf("the message does not name its signer: %+v", s)
	}
	got[0].Security = nil
	after, err := json.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("sent %s, got %s", before, after)
	}
	if question.Security != nil {
		t.Error("the message of the caller was changed")
	}
}

func TestNewAdapterRefuses(t *testing.T) {
	w := newWorld(t)
	pass := secret.From([]byte("correct horse"))
	dir := keyDir(t)
	km, err := NewKeyManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := km.Generate(alice, pass); err != nil {
		t.Fatal(err)
	}
	pem := filepath.Join(t.TempDir(), "agent.pem")
	if err := os.WriteFile(pem, []byte("-----BEGIN PRIVATE KEY-----\n-----END PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The registry is one of Ethereum and lists no agent of another chain.
	solana := "did:sage:solana:alice"
	if _, err := km.Generate(solana, pass); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAdapter(w.config(solana, dir), pass); err == nil {
		t.Error("an agent of Solana accepted")
	}

	good := w.config(alice, dir)
	if _, err := NewAdapter(good, pass); err != nil {
		t.Fatalf("the good configuration: %v", err)
	}
	if _, err := NewAdapter(nil, pass); err == nil {
		t.Error("no configuration accepted")
	}
	if _, err := NewAdapter(good, secret.From([]byte("wrong"))); !stderrors.Is(err, file.ErrDecrypt) {
		t.Errorf("wrong passphrase: %v", err)
	}
	if _, err := NewAdapter(good, secret.Bytes{}); !stderrors.Is(err, file.ErrPassphrase) {
		t.Errorf("no passphrase: %v", err)
	}
	for name, path := range map[string]string{"another agent's store": keyDir(t), "a plain key file": pem, "nothing": ""} {
		c := w.config(alice, path)
		if _, err := NewAdapter(c, pass); err == nil {
			t.Errorf("key store %s accepted", name)
		}
	}
	for _, name := range []string{"", "alice", "did:sage:alice", "did:sage:sepolia:alice", "did:sage:kaia:0x1", "did:web:alice.example", alice + "#key-1"} {
		c := w.config(name, dir)
		if _, err := NewAdapter(c, pass); err == nil {
			t.Errorf("DID %q accepted", name)
		}
	}
	if _, err := NewAdapterFor(httpwire.Config{}); err == nil {
		t.Error("an empty agent accepted")
	}
}

func TestSendNeedsAPeer(t *testing.T) {
	w := newWorld(t)
	from, _ := w.pair(t)
	toBob := peer(t, from, bob, "")
	t.Run("nil message", func(t *testing.T) {
		if err := toBob.SendMessage(context.Background(), nil); !stderrors.Is(err, errors.ErrInvalidInput) {
			t.Error(err)
		}
	})
	t.Run("invalid message", func(t *testing.T) {
		if err := toBob.SendMessage(context.Background(), &types.Message{MessageID: "m"}); !stderrors.Is(err, errors.ErrInvalidInput) {
			t.Error(err)
		}
	})
	t.Run("no endpoint in the registry", func(t *testing.T) {
		if err := toBob.SendMessage(context.Background(), text("x")); !stderrors.Is(err, errors.ErrConfigurationError) {
			t.Error(err)
		}
	})
	t.Run("endpoint with a path", func(t *testing.T) {
		if err := peer(t, from, bob, "http://127.0.0.1:1/sage/message").SendMessage(context.Background(), text("x")); err == nil {
			t.Error("accepted")
		}
	})
	t.Run("no peer", func(t *testing.T) {
		if err := from.SendMessage(context.Background(), text("x")); !stderrors.Is(err, errors.ErrNotImplemented) {
			t.Error(err)
		}
	})
	for _, name := range []string{"", "did:sage:bob", "did:sage:sepolia:bob"} {
		if _, err := from.Peer(name, PeerOptions{}); !stderrors.Is(err, errors.ErrInvalidInput) {
			t.Errorf("peer %q: %v", name, err)
		}
	}
	if _, err := from.Peer(bob, PeerOptions{Timeout: -time.Second}); !stderrors.Is(err, errors.ErrConfigurationError) {
		t.Errorf("negative timeout: %v", err)
	}
}

// TestRegistryEndpoint: whoever registered the peer chose its endpoint, so it
// must not reach this machine or its network. An endpoint that the operator
// sets may.
func TestRegistryEndpoint(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	var box inbox
	origin := serve(t, to, box.handle, nil)
	w.register(bob, listing{signer: testSigner(t, "bob"), endpoint: origin})
	if err := peer(t, from, bob, "").SendMessage(context.Background(), text("x")); !stderrors.Is(err, fetch.ErrAddress) && !stderrors.Is(err, fetch.ErrURL) || !stderrors.Is(err, errors.ErrConfigurationError) {
		t.Errorf("error %v", err)
	}
	if n := len(box.messages()); n != 0 {
		t.Fatalf("%d messages arrived", n)
	}
	if err := peer(t, from, bob, origin).SendMessage(context.Background(), text("x")); err != nil || len(box.messages()) != 1 {
		t.Errorf("error %v", err)
	}
}

// TestUnknownAgentsRefused: for the server, only an active agent of the one configured
// registry gets through, and no failed lookup falls back to anything.
func TestUnknownAgentsRefused(t *testing.T) {
	for name, edit := range map[string]func(w *world){
		"not registered": func(w *world) {
			for _, n := range w.nodes {
				n.mu.Lock()
				delete(n.agents, alice)
				n.mu.Unlock()
			}
		},
		"inactive": func(w *world) {
			w.register(alice, listing{signer: testSigner(t, "alice"), inactive: true})
		},
		"another key": func(w *world) { w.register(alice, listing{signer: testSigner(t, "mallory")}) },
		"registered on another chain": func(w *world) {
			w.register(alice, listing{signer: testSigner(t, "alice"), chain: 1})
		},
		"nothing but old blocks": func(w *world) {
			for _, n := range w.nodes {
				n.mu.Lock()
				n.age = 31 * time.Minute
				n.mu.Unlock()
			}
		},
		"nodes on another network": func(w *world) {
			for _, n := range w.nodes {
				n.mu.Lock()
				n.chain = 11155111
				n.mu.Unlock()
			}
		},
		"one node disagrees": func(w *world) {
			w.nodes[1].mu.Lock()
			w.nodes[1].agents[alice] = listing{signer: testSigner(t, "mallory")}
			w.nodes[1].mu.Unlock()
		},
	} {
		t.Run(name, func(t *testing.T) {
			// The sender reads a registry of its own, where nothing is wrong, so
			// that the message leaves and the server has to refuse it.
			away, w := twins(t)
			from, to := away.agent(t, alice), w.agent(t, bob)
			away.register(bob, listing{signer: testSigner(t, "bob")})
			w.register(alice, listing{signer: testSigner(t, "alice")})
			w.clock.Advance(2 * time.Minute)
			var box inbox
			var seen record
			toBob := peer(t, from, bob, serve(t, to, box.handle, seen.wrap))
			edit(w)
			if err := toBob.SendMessage(context.Background(), text("x")); !stderrors.Is(err, errors.ErrSignatureInvalid) {
				t.Errorf("error %v", err)
			}
			if seen.answer == nil || seen.answer.Body.String() != wire.FailureBody {
				t.Errorf("the server answered %v", seen.answer)
			}
			if n := len(box.messages()); n != 0 {
				t.Errorf("the handler got %d messages", n)
			}
			if w.requests() == 0 {
				t.Error("the server did not ask its registry")
			}
		})
	}
}

// TestNothingSentToUnknownPeer: a message does not leave for an agent that the
// registry does not list as active, also when the operator set its address.
func TestNothingSentToUnknownPeer(t *testing.T) {
	for name, l := range map[string]listing{
		"inactive":         {signer: testSigner(t, "bob"), inactive: true},
		"on another chain": {signer: testSigner(t, "bob"), chain: 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			from, to := w.pair(t)
			var box inbox
			toBob := peer(t, from, bob, serve(t, to, box.handle, nil))
			w.register(bob, l)
			if err := toBob.SendMessage(context.Background(), text("x")); !stderrors.Is(err, core.ErrAuthentication) {
				t.Errorf("error %v", err)
			}
			if n := len(box.messages()); n != 0 {
				t.Errorf("%d messages arrived", n)
			}
		})
	}
}

func TestPeerThatSaysNo(t *testing.T) {
	w := newWorld(t)
	var logged bytes.Buffer
	w.log = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	from, to := w.pair(t)
	secretText := "password 1234"
	box := inbox{reply: func(*types.Message) (*types.Message, error) { return nil, stderrors.New(secretText) }}
	var seen record
	toBob := peer(t, from, bob, serve(t, to, box.handle, seen.wrap))
	reply, err := toBob.Request(context.Background(), text("my payload"))
	if err == nil || reply != nil || stderrors.Is(err, core.ErrAuthentication) {
		t.Fatalf("reply %v, error %v", reply, err)
	}
	if strings.Contains(seen.answer.Body.String(), "cGFzc3dvcmQ") || strings.Contains(seen.answer.Body.String(), secretText) || strings.Contains(err.Error(), secretText) {
		t.Errorf("the error of the handler reached the peer: %s", seen.answer.Body)
	}
	if strings.Contains(logged.String(), secretText) || strings.Contains(logged.String(), "my payload") {
		t.Errorf("the log holds the message: %s", &logged)
	}
	if !strings.Contains(logged.String(), "handler failed") {
		t.Errorf("the failure is not in the log: %s", &logged)
	}

	t.Run("invalid reply", func(t *testing.T) {
		box.reply = func(*types.Message) (*types.Message, error) { return &types.Message{}, nil }
		if reply, err := toBob.Request(context.Background(), text("x")); err == nil || reply != nil {
			t.Errorf("reply %v, error %v", reply, err)
		}
	})
}

func TestNothingToVerifyInAMessage(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	var box inbox
	toBob := peer(t, from, bob, serve(t, to, box.handle, nil))
	claimed := text("x")
	claimed.Security = &types.SecurityMetadata{Mode: types.ProtocolModeA2A, AgentDID: "did:sage:ethereum:carol"}
	if err := toBob.SendMessage(context.Background(), claimed); err != nil {
		t.Fatalf("a message with security metadata of its own: %v", err)
	}
	if got := box.messages()[0].Security.AgentDID; got != alice {
		t.Errorf("the message names %s as its signer", got)
	}
	for name, m := range map[string]*types.Message{"nil": nil, "plain": text("x"), "delivered": box.messages()[0]} {
		if err := to.Verify(context.Background(), m); !stderrors.Is(err, errors.ErrSignatureInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestRouterAsHandler: a router takes the messages of a server, because the
// adapter vouches for the one that it delivers, where it delivers it, and for no
// other.
func TestRouterAsHandler(t *testing.T) {
	for _, mode := range []protocol.ProtocolMode{protocol.ProtocolAuto, protocol.ProtocolSAGE} {
		w := newWorld(t)
		from, to := w.pair(t)
		r := message.NewRouter(mode)
		if err := r.RegisterAdapter(to); err != nil {
			t.Fatal(err)
		}
		r.SetHandler(func(ctx context.Context, m *types.Message) (*types.Message, error) {
			if err := to.Verify(ctx, m); err != nil {
				t.Errorf("the delivered message: %v", err)
			}
			copied, renamed := *m, *m
			for name, c := range map[string]struct {
				ctx context.Context
				by  *Adapter
				msg *types.Message
			}{
				"no message":             {ctx, to, nil},
				"another message":        {ctx, to, text("x")},
				"a copy":                 {ctx, to, &copied},
				"outside of the handler": {context.Background(), to, m},
				"another adapter":        {ctx, from, m},
			} {
				if err := c.by.Verify(c.ctx, c.msg); !stderrors.Is(err, errors.ErrSignatureInvalid) {
					t.Errorf("%s: %v", name, err)
				}
			}
			m.Security = &types.SecurityMetadata{Mode: types.ProtocolModeSAGE, AgentDID: carol}
			if err := to.Verify(ctx, m); !stderrors.Is(err, errors.ErrSignatureInvalid) {
				t.Errorf("with another signer: %v", err)
			}
			m.Security = nil
			if err := to.Verify(ctx, m); !stderrors.Is(err, errors.ErrSignatureInvalid) {
				t.Errorf("without a signer: %v", err)
			}
			*m = renamed
			return text("re: " + textOf(t, m)), nil
		})
		reply, err := peer(t, from, bob, serve(t, to, r.Route, nil)).Request(context.Background(), text("x"))
		if err != nil {
			t.Fatal(err)
		}
		if got := textOf(t, reply); got != "re: x" {
			t.Errorf("reply %q", got)
		}
		forged := text("x")
		forged.Security = &types.SecurityMetadata{Mode: types.ProtocolModeSAGE, AgentDID: bob}
		if _, err := r.Route(context.Background(), forged); !stderrors.Is(err, errors.ErrSignatureInvalid) {
			t.Errorf("a message that nobody verified: %v", err)
		}
	}
}

func TestAdapterProtocol(t *testing.T) {
	w := newWorld(t)
	var a protocol.ProtocolAdapter = w.agent(t, alice)
	if a.Name() != "sage" || a.SupportsStreaming() {
		t.Errorf("name %s, streaming %v", a.Name(), a.SupportsStreaming())
	}
	if _, err := a.ReceiveMessage(context.Background()); !stderrors.Is(err, errors.ErrNotImplemented) {
		t.Errorf("ReceiveMessage: %v", err)
	}
	if err := a.Stream(context.Background(), func(string) error { return nil }); !stderrors.Is(err, errors.ErrNotImplemented) {
		t.Errorf("Stream: %v", err)
	}
}

func TestNetworkServer(t *testing.T) {
	w := newWorld(t)
	a := w.agent(t, alice)
	handle := (&inbox{}).handle
	for name, f := range map[string]func() (*NetworkServer, error){
		"no adapter": func() (*NetworkServer, error) {
			return NewNetworkServer(nil, ServerConfig{Origin: "https://a.example"}, handle)
		},
		"no handler": func() (*NetworkServer, error) {
			return NewNetworkServer(a, ServerConfig{Origin: "https://a.example"}, nil)
		},
		"no origin": func() (*NetworkServer, error) { return NewNetworkServer(a, ServerConfig{}, handle) },
		"path": func() (*NetworkServer, error) {
			return NewNetworkServer(a, ServerConfig{Origin: "https://a.example/sage"}, handle)
		},
		"plain HTTP": func() (*NetworkServer, error) {
			return NewNetworkServer(a, ServerConfig{Origin: "http://127.0.0.1:1"}, handle)
		},
		"plain HTTP on the network": func() (*NetworkServer, error) {
			return NewNetworkServer(a, ServerConfig{Origin: "http://a.example", Plaintext: httpwire.PlaintextLoopback}, handle)
		},
	} {
		if _, err := f(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	ns, err := NewNetworkServer(a, ServerConfig{Addr: "127.0.0.1:0", Origin: "https://a.example"}, handle)
	if err != nil {
		t.Fatal(err)
	}
	if ns.Addr() != "127.0.0.1:0" {
		t.Errorf("address %s", ns.Addr())
	}
	// Start serves without TLS, so it must not run when nothing allows that.
	started := make(chan error, 1)
	go func() { started <- ns.Start() }()
	select {
	case err := <-started:
		if !stderrors.Is(err, errors.ErrConfigurationError) {
			t.Errorf("Start: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("Start serves without TLS")
		_ = ns.Stop(context.Background())
	}
	if err := ns.StartTLS("missing.crt", "missing.key"); err == nil {
		t.Error("StartTLS without a certificate")
	}

	plain, err := NewNetworkServer(a, ServerConfig{Addr: "127.0.0.1:0", Origin: "http://127.0.0.1:1", Plaintext: httpwire.PlaintextLoopback}, handle)
	if err != nil {
		t.Fatal(err)
	}
	go func() { started <- plain.Start() }()
	if err := plain.Stop(context.Background()); err != nil {
		t.Error(err)
	}
	if err := <-started; !stderrors.Is(err, http.ErrServerClosed) {
		t.Errorf("Start after Stop: %v", err)
	}

	origin := serve(t, a, handle, nil)
	resp, err := http.Get(origin + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("health %d", resp.StatusCode)
	}
}
