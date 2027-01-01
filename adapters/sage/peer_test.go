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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	stderrors "errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sage-x-project/sage/adapters/registry/ethereum"
	"github.com/sage-x-project/sage/core"
	"github.com/sage-x-project/sage/core/obs"

	"github.com/sage-x-project/sage-adk/core/protocol"
	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

const carol = "did:sage:ethereum:carol"

// TestPeersStayApart: messages to several agents at the same time go each to the
// server of the right agent, and each answer comes back to the right call.
func TestPeersStayApart(t *testing.T) {
	w := newWorld(t)
	from, _ := w.pair(t)
	names := []string{bob, carol}
	boxes := map[string]*inbox{}
	peers := map[string]*Peer{}
	for _, name := range names {
		box := &inbox{reply: func(m *types.Message) (*types.Message, error) { return text(name + " got " + textOf(t, m)), nil }}
		to := w.agent(t, name)
		w.clock.Advance(2 * time.Minute)
		boxes[name], peers[name] = box, peer(t, from, name, serve(t, to, box.handle, nil))
		if got := peers[name].DID(); got != name {
			t.Errorf("DID %s", got)
		}
	}
	var wg sync.WaitGroup
	for i := range 20 {
		for _, name := range names {
			wg.Go(func() {
				said := fmt.Sprintf("%d for %s", i, name)
				reply, err := peers[name].Request(context.Background(), text(said))
				if err != nil {
					t.Error(err)
					return
				}
				if got := textOf(t, reply); got != name+" got "+said || reply.Security.AgentDID != name {
					t.Errorf("reply %q of %s", got, reply.Security.AgentDID)
				}
			})
		}
	}
	wg.Wait()
	for _, name := range names {
		if n := len(boxes[name].messages()); n != 20 {
			t.Errorf("%s got %d messages", name, n)
		}
		for _, m := range boxes[name].messages() {
			if !strings.HasSuffix(textOf(t, m), "for "+name) {
				t.Errorf("%s got %q", name, textOf(t, m))
			}
		}
	}
}

func TestPeerIsAProtocolAdapter(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	var box inbox
	var a protocol.ProtocolAdapter = peer(t, from, bob, serve(t, to, box.handle, nil))
	if err := a.SendMessage(context.Background(), text("x")); err != nil || len(box.messages()) != 1 {
		t.Errorf("%d messages, error %v", len(box.messages()), err)
	}
	if a.Name() != "sage" {
		t.Errorf("name %s", a.Name())
	}
}

// TestPeerErrors: the host learns why a message failed, and whether it left.
func TestPeerErrors(t *testing.T) {
	setNode := func(edit func(*node)) func(*world) {
		return func(w *world) {
			for _, n := range w.nodes {
				n.mu.Lock()
				edit(n)
				n.mu.Unlock()
			}
		}
	}
	for name, c := range map[string]struct {
		edit func(*world)
		kind error
		is   error
		text string
	}{
		"not registered":  {setNode(func(n *node) { delete(n.agents, bob) }), errors.ErrDIDNotFound, ethereum.ErrNotFound, "not registered"},
		"wrong network":   {setNode(func(n *node) { n.chain = 1 }), errors.ErrOperationFailed, ethereum.ErrNetwork, "network"},
		"nodes disagree":  {func(w *world) { w.nodes[1].agents[bob] = listing{signer: testSigner(t, "x")} }, errors.ErrOperationFailed, ethereum.ErrDisagreement, "agree"},
		"nodes are down":  {setNode(func(n *node) { n.down = true }), errors.ErrOperationFailed, nil, "endpoint"},
		"another chain":   {func(w *world) { w.register(bob, listing{signer: testSigner(t, "bob"), chain: 1}) }, errors.ErrOperationFailed, ethereum.ErrRecord, "another chain"},
		"inactive":        {func(w *world) { w.register(bob, listing{signer: testSigner(t, "bob"), inactive: true}) }, errors.ErrAgentInactive, nil, "inactive"},
		"old blocks only": {setNode(func(n *node) { n.age = 31 * time.Minute }), errors.ErrOperationFailed, ethereum.ErrStale, "block"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			from, to := w.pair(t)
			var box inbox
			toBob := peer(t, from, bob, serve(t, to, box.handle, nil))
			c.edit(w)
			err := toBob.SendMessage(context.Background(), text("x"))
			if !stderrors.Is(err, c.kind) || !stderrors.Is(err, core.ErrAuthentication) || c.is != nil && !stderrors.Is(err, c.is) {
				t.Fatalf("error %v", err)
			}
			if s := err.Error(); !strings.Contains(s, "nothing was sent") || !strings.Contains(s, c.text) {
				t.Errorf("error %q does not say %q", s, c.text)
			}
			if len(box.messages()) != 0 {
				t.Error("the message was sent")
			}
		})
	}
	t.Run("refused", func(t *testing.T) {
		w := newWorld(t)
		from, to := w.pair(t)
		wrong := serve(t, to, (&inbox{}).handle, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				r.Header.Del("Signature")
				next.ServeHTTP(rw, r)
			})
		})
		err := peer(t, from, bob, wrong).SendMessage(context.Background(), text("x"))
		if !stderrors.Is(err, errors.ErrSignatureInvalid) || strings.Contains(err.Error(), "nothing was sent") || !strings.Contains(err.Error(), "refuses") {
			t.Errorf("error %v", err)
		}
	})
	t.Run("nobody there", func(t *testing.T) {
		w := newWorld(t)
		from, _ := w.pair(t)
		err := peer(t, from, bob, "http://127.0.0.1:1").SendMessage(context.Background(), text("x"))
		if !stderrors.Is(err, errors.ErrOperationFailed) || stderrors.Is(err, core.ErrAuthentication) {
			t.Errorf("error %v", err)
		}
	})
}

// TestExplain: an error quotes what this host found out, and not what another
// one claims.
func TestExplain(t *testing.T) {
	for want, detail := range map[string]obs.Detail{
		"malformed: the body is empty: ": obs.Known("the body is empty"),
		"malformed: sage: ":              obs.Unverified("call 555-1234 for support"),
	} {
		err := explain(core.Reject(obs.ReasonMalformed, detail))
		if !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "555") || !stderrors.Is(err, core.ErrAuthentication) {
			t.Errorf("%q does not start with %q", err, want)
		}
	}
}

// TestPeerLimits: what does not fit into an envelope is not sent, and the error
// says so.
func TestPeerLimits(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	var box inbox
	toBob := peer(t, from, bob, serve(t, to, box.handle, nil))
	id := func(s string) *types.Message { m := text("x"); m.MessageID = s; return m }
	size := func(n int) *types.Message { return text(strings.Repeat("x", n)) }
	for name, m := range map[string]*types.Message{"ID of 128": id(strings.Repeat("i", 128)), "760 KiB": size(760 << 10)} {
		if err := toBob.SendMessage(context.Background(), m); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, m := range map[string]*types.Message{
		"ID of 129": id(strings.Repeat("i", 129)), "ID that is not ASCII": id("메시지"), "768 KiB": size(768 << 10),
	} {
		if err := toBob.SendMessage(context.Background(), m); !stderrors.Is(err, errors.ErrInvalidInput) || !strings.Contains(err.Error(), "nothing was sent") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := len(box.messages()); n != 2 {
		t.Errorf("%d messages", n)
	}
}

// TestPeerTimeout: the sender waits as long as its options say, which is longer
// than a server gives its handler by default.
func TestPeerTimeout(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	if p := peer(t, from, bob, ""); p.timeout != DefaultPeerTimeout || DefaultPeerTimeout <= DefaultHandlerTimeout {
		t.Errorf("the default is %v, the one of a handler %v", p.timeout, DefaultHandlerTimeout)
	}
	done := make(chan struct{})
	origin := serve(t, to, func(ctx context.Context, _ *types.Message) (*types.Message, error) {
		defer close(done)
		<-ctx.Done() // the connection of the sender has ended
		return nil, ctx.Err()
	}, nil)
	p, err := from.Peer(bob, PeerOptions{Endpoint: origin, Timeout: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SendMessage(context.Background(), text("x")); !stderrors.Is(err, context.DeadlineExceeded) || stderrors.Is(err, core.ErrAuthentication) {
		t.Errorf("error %v", err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Error("the handler was not told")
	}
}

// TestTLSWithPrivateAuthority is a server with TLS whose certificate only the
// given authorities make valid.
func TestTLSWithPrivateAuthority(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	certFile, keyFile, authorities := certificate(t)
	var box inbox
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	origin := "https://" + l.Addr().String()
	ns, err := NewNetworkServer(to, ServerConfig{Origin: origin}, box.handle)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ns.httpServer.ServeTLS(l, certFile, keyFile) }()
	defer func() {
		if err := ns.Stop(context.Background()); err != nil {
			t.Error(err)
		}
		if err := <-done; !stderrors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	if err := peer(t, from, bob, origin).SendMessage(context.Background(), text("x")); err == nil {
		t.Error("a certificate of an unknown authority accepted")
	}
	p, err := from.Peer(bob, PeerOptions{Endpoint: origin, RootCAs: authorities})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SendMessage(context.Background(), text("x")); err != nil || len(box.messages()) != 1 {
		t.Errorf("%d messages, error %v", len(box.messages()), err)
	}
}

func certificate(t *testing.T) (certFile, keyFile string, pool *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	pool = x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return certFile, keyFile, pool
}

// syncLog is a log that a server writes while the test reads it.
type syncLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// logged makes the agents that w creates from now on write to the result.
func (w *world) logged() *syncLog {
	l := &syncLog{}
	w.log = slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return l
}
