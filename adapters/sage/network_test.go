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
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sage-x-project/sage/core/httpwire"

	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// TestServerTimeouts: a sender cannot keep a connection open by being slow, and
// a handler that uses its whole time still gets its answer out.
func TestServerTimeouts(t *testing.T) {
	a := newWorld(t).agent(t, bob)
	for set, want := range map[time.Duration]time.Duration{0: DefaultHandlerTimeout, 10 * time.Minute: 10 * time.Minute} {
		ns, err := NewNetworkServer(a, ServerConfig{Origin: "https://a.example", HandlerTimeout: set}, (&inbox{}).handle)
		if err != nil {
			t.Fatal(err)
		}
		s := ns.httpServer
		if s.ReadHeaderTimeout != 5*time.Second || s.ReadTimeout != 30*time.Second || s.IdleTimeout != 2*time.Minute {
			t.Errorf("header %v, request %v, idle %v", s.ReadHeaderTimeout, s.ReadTimeout, s.IdleTimeout)
		}
		if least := s.ReadTimeout + 30*time.Second + want; s.WriteTimeout <= least || s.WriteTimeout > least+time.Minute {
			t.Errorf("handler %v: the answer has to be written after %v", want, s.WriteTimeout)
		}
	}
}

func TestServerConfigRefused(t *testing.T) {
	a := newWorld(t).agent(t, bob)
	for name, c := range map[string]ServerConfig{
		"handler timeout":  {HandlerTimeout: -1},
		"lookups":          {Limits: Limits{LookupsPerSecond: -1}},
		"at the same time": {Limits: Limits{ConcurrentLookups: -1}},
		"no handler left":  {Middleware: func(http.Handler) http.Handler { return nil }},
	} {
		c.Origin = "https://a.example"
		if _, err := NewNetworkServer(a, c, (&inbox{}).handle); !stderrors.Is(err, errors.ErrConfigurationError) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestPanicDoesNotQuoteTheMessage: a panic can have anything as its value. The
// log says where it was, the sender gets a signed answer without it, and the
// server goes on.
func TestPanicDoesNotQuoteTheMessage(t *testing.T) {
	w := newWorld(t)
	logged := w.logged()
	from, to := w.pair(t)
	panicValue := func(m *types.Message) any { return textOf(t, m) }
	origin := serve(t, to, func(_ context.Context, m *types.Message) (*types.Message, error) { panic(panicValue(m)) }, nil)
	toBob := peer(t, from, bob, origin)
	err := toBob.SendMessage(context.Background(), text("password 1234"))
	if err == nil || !strings.Contains(err.Error(), "did not accept") || strings.Contains(err.Error(), "1234") {
		t.Errorf("error %v", err)
	}
	if s := logged.String(); strings.Contains(s, "1234") || !strings.Contains(s, "panicked at github.com/sage-x-project/sage-adk/adapters/sage.TestPanicDoesNotQuoteTheMessage") {
		t.Errorf("log %s", s)
	}
	panicValue = func(*types.Message) any { return strings.Split("x", ",")[1] } // a panic of the runtime
	if err := toBob.SendMessage(context.Background(), text("x")); err == nil || !strings.Contains(err.Error(), "did not accept") {
		t.Errorf("error %v", err)
	}
	panicValue = func(*types.Message) any { return http.ErrAbortHandler }
	if err := toBob.SendMessage(context.Background(), text("x")); err == nil || strings.Contains(err.Error(), "did not accept") {
		t.Errorf("ErrAbortHandler: %v", err)
	}
}

func TestPanicOutsideTheHandler(t *testing.T) {
	w := newWorld(t)
	logged := w.logged()
	_, to := w.pair(t)
	origin := serve(t, to, (&inbox{}).handle, func(http.Handler) http.Handler {
		return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("password 1234: goroutine 1") })
	})
	if resp, err := http.Get(origin + "/health"); err == nil {
		_ = resp.Body.Close()
		t.Error("an answer after a panic")
	}
	for range 100 { // the log comes after the connection has ended
		if strings.Contains(logged.String(), "panic serving") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s := logged.String(); strings.Contains(s, "1234") || !strings.Contains(s, "panic serving 127.0.0.1:") {
		t.Errorf("log %s", s)
	}
}

// TestBoundAddress: with port 0 the host learns the port after Start.
func TestBoundAddress(t *testing.T) {
	w := newWorld(t)
	ns, err := NewNetworkServer(w.agent(t, bob), ServerConfig{Addr: "127.0.0.1:0", Origin: "http://127.0.0.1:1", Plaintext: httpwire.PlaintextLoopback}, (&inbox{}).handle)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan error, 1)
	go func() { started <- ns.Start() }()
	for range 500 {
		if ns.Addr() != "127.0.0.1:0" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	resp, err := http.Get("http://" + ns.Addr() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("health %d, %v", resp.StatusCode, err)
	}
	if err := ns.Stop(context.Background()); err != nil {
		t.Error(err)
	}
	if err := <-started; !stderrors.Is(err, http.ErrServerClosed) {
		t.Errorf("Start: %v", err)
	}
}
