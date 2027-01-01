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
	"crypto/sha256"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sage-x-project/sage/core/clock"
	"github.com/sage-x-project/sage/core/crypto"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/replay"
	"github.com/sage-x-project/sage/core/secret"

	"github.com/sage-x-project/sage-adk/config"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

const (
	alice = "did:sage:ethereum:alice"
	bob   = "did:sage:ethereum:bob"
)

// world is a registry on two nodes, with a clock that stands still.
type world struct {
	clock *clock.Fixed
	nodes []*node
	log   *slog.Logger
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{clock: clock.NewFixed(testNow), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for range 2 {
		w.nodes = append(w.nodes, newNode(t, w.clock, map[string]listing{}))
	}
	return w
}

// register writes the entry of an agent into the registry.
func (w *world) register(name string, l listing) {
	for _, n := range w.nodes {
		n.mu.Lock()
		n.agents[name] = l
		n.mu.Unlock()
	}
}

func (w *world) unregister(name string) {
	for _, n := range w.nodes {
		n.mu.Lock()
		delete(n.agents, name)
		n.mu.Unlock()
	}
}

func (w *world) lookups() int { return w.nodes[0].lookups() }

// requests counts those to all nodes. One that fails can end the lookup before
// the other one is asked.
func (w *world) requests() int {
	sum := 0
	for _, n := range w.nodes {
		sum += n.requests()
	}
	return sum
}

func (w *world) config(name, dir string) *config.SAGEConfig {
	return &config.SAGEConfig{
		Enabled: true, Network: "local", DID: name, ContractAddress: testRegistry,
		RPCEndpoint: w.nodes[0].url, RPCEndpoints: []string{w.nodes[1].url}, PrivateKeyPath: dir,
		CacheEnabled: true,
	}
}

// configured registers the agent cfg.DID with a new key in the key store of cfg
// and returns its adapter.
func (w *world) configured(t *testing.T, cfg *config.SAGEConfig) *Adapter {
	t.Helper()
	pass := secret.From([]byte("correct horse"))
	km, err := NewKeyManager(cfg.PrivateKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := km.Generate(cfg.DID, pass); err != nil {
		t.Fatal(err)
	}
	signer, err := km.Signer(cfg.DID, pass)
	if err != nil {
		t.Fatal(err)
	}
	w.register(cfg.DID, listing{signer: signer})
	a, err := newAdapter(cfg, pass, w.clock, w.log)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func testSigner(t *testing.T, label string) crypto.Signer {
	t.Helper()
	seed := sha256.Sum256([]byte("sage-adk/test/" + label))
	s, err := crypto.NewEd25519Signer(secret.From(seed[:]))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// agent returns a registered agent whose key is in memory, so that a test does
// not pay for the key store. TestConfiguredAgents uses the key store.
func (w *world) agent(t *testing.T, name string) *Adapter {
	t.Helper()
	signer := testSigner(t, name[len("did:sage:ethereum:"):])
	w.register(name, listing{signer: signer})
	return w.adapterFor(t, name, signer)
}

func (w *world) adapterFor(t *testing.T, name string, signer crypto.Signer) *Adapter {
	t.Helper()
	cfg, err := FromADKConfig(w.config(name, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	settings, err := newSettings(cfg, w.log)
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := newDIDResolver(cfg, w.clock, settings)
	if err != nil {
		t.Fatal(err)
	}
	store, err := replay.NewMemStore(w.clock, replay.Capacity{PerOwner: 100, PerScope: 100, Total: 100})
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewAdapterFor(httpwire.Config{Clock: w.clock, Settings: settings, Store: store,
		Resolver: resolver.Resolver(), Self: mustDID(t, name), Signer: signer})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// peer returns the handle that a uses for the agent name at endpoint.
func peer(t *testing.T, a *Adapter, name, endpoint string) *Peer {
	t.Helper()
	p, err := a.Peer(name, PeerOptions{Endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// pair returns the agents alice and bob, two minutes after both started.
func (w *world) pair(t *testing.T) (from, to *Adapter) {
	t.Helper()
	from, to = w.agent(t, alice), w.agent(t, bob)
	w.clock.Advance(2 * time.Minute)
	return from, to
}

// serve starts a server of the agent a on a loopback address and returns its
// origin. wrap, if not nil, stands between the network and the server.
func serve(t *testing.T, a *Adapter, h MessageHandlerFunc, wrap func(http.Handler) http.Handler) string {
	t.Helper()
	return serveWith(t, a, h, ServerConfig{Middleware: wrap})
}

// serveWith is serve with more settings. Addr, Origin and Plaintext are set here.
func serveWith(t *testing.T, a *Adapter, h MessageHandlerFunc, cfg ServerConfig) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://" + l.Addr().String()
	cfg.Addr, cfg.Origin, cfg.Plaintext = l.Addr().String(), origin, httpwire.PlaintextLoopback
	ns, err := NewNetworkServer(a, cfg, h)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := ns.httpServer.Serve(l); err != http.ErrServerClosed {
			t.Error(err)
		}
	}()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := ns.Stop(ctx); err != nil {
			t.Error(err)
		}
		<-done
	})
	return origin
}

// inbox is a handler that keeps what it got.
type inbox struct {
	mu    sync.Mutex
	got   []*types.Message
	reply func(*types.Message) (*types.Message, error)
}

func (b *inbox) handle(_ context.Context, m *types.Message) (*types.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.got = append(b.got, m)
	if b.reply == nil {
		return nil, nil
	}
	return b.reply(m)
}

func (b *inbox) messages() []*types.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]*types.Message(nil), b.got...)
}

func text(s string) *types.Message {
	return types.NewMessage(types.MessageRoleUser, []types.Part{types.NewTextPart(s)})
}

func textOf(t *testing.T, m *types.Message) string {
	t.Helper()
	if m == nil || len(m.Parts) != 1 {
		t.Fatalf("not a message with one part: %v", m)
	}
	p, ok := m.Parts[0].(*types.TextPart)
	if !ok {
		t.Fatalf("not a text part: %T", m.Parts[0])
	}
	return p.Text
}

func keyDir(t *testing.T) string { return filepath.Join(t.TempDir(), "keys") }
