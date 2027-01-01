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
	"crypto/tls"
	stderrors "errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/wire"

	"github.com/sage-x-project/sage-adk/config"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// twins returns two worlds with the same clock, for a sender whose lookups must
// not count as those of the server.
func twins(t *testing.T) (sender, server *world) {
	t.Helper()
	sender, server = newWorld(t), newWorld(t)
	sender.clock = server.clock
	for _, n := range sender.nodes {
		n.clock = server.clock
	}
	return sender, server
}

// TestLookupLimit: agents that the registry does not list can make the server
// ask the registry only so often, and they do not take the lookups of an agent
// that the server knows.
func TestLookupLimit(t *testing.T) {
	away, w := twins(t)
	logged := w.logged()
	known, to := away.agent(t, alice), w.agent(t, bob)
	away.register(bob, listing{signer: testSigner(t, "bob")})
	w.register(alice, listing{signer: testSigner(t, "alice")})
	newcomer := away.agent(t, carol)
	w.register(carol, listing{signer: testSigner(t, "carol")})
	w.clock.Advance(2 * time.Minute)

	var box inbox
	origin := serveWith(t, to, box.handle, ServerConfig{Limits: Limits{LookupsPerSecond: 3}})
	send := func(a *Adapter) error { return peer(t, a, bob, origin).SendMessage(context.Background(), text("x")) }
	if err := send(known); err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(61 * time.Second) // the record of alice is used no longer

	before := w.lookups()
	for i := range 20 {
		name := fmt.Sprintf("did:sage:ethereum:m%d", i)
		if err := send(away.adapterFor(t, name, testSigner(t, "mallory"))); err == nil {
			t.Error("an agent that is not registered got through")
		}
	}
	if n := w.lookups() - before; n != 6 {
		t.Errorf("20 unknown agents at once caused %d lookups with a limit of 3 in a second", n)
	}
	if err := send(newcomer); err == nil {
		t.Error("the limit does not hold for a registered agent that the server has not seen")
	}
	if err := send(known); err != nil {
		t.Errorf("a known agent has to wait for unknown ones: %v", err)
	}
	if n := strings.Count(logged.String(), errRate.Error()); n != 1 {
		t.Errorf("the log says %d times that the limit is reached", n)
	}
	if !strings.Contains(logged.String(), "agent not registered") {
		t.Errorf("the log does not say why a lookup failed: %s", logged)
	}
	w.clock.Advance(time.Second)
	if err := send(newcomer); err != nil {
		t.Errorf("a second later: %v", err)
	}
	if n := len(box.messages()); n != 3 {
		t.Errorf("%d messages", n)
	}
}

// flooded is a server that one remote address keeps busy with agents that are not
// registered. The requests of the others come from addresses that the test
// chooses, because a test has only loopback ones.
type flooded struct {
	away, w *world // of the senders, and of the server
	origin  string
	sent    int
}

const floodAddress = "203.0.113.9:1"

func newFlooded(t *testing.T, limits Limits, address func(agent string) string) *flooded {
	t.Helper()
	f := &flooded{}
	f.away, f.w = twins(t)
	f.away.register(bob, listing{signer: testSigner(t, "bob")})
	to := f.w.agent(t, bob)
	f.w.clock.Advance(2 * time.Minute)
	f.origin = serveWith(t, to, (&inbox{}).handle, ServerConfig{Limits: limits, Middleware: func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			r.TLS = &tls.ConnectionState{} // only a loopback address may do without
			r.RemoteAddr = address(r.Header.Get("X-Sage-Did"))
			next.ServeHTTP(rw, r)
		})
	}})
	return f
}

// strangers sends n requests in the name of agents that nobody has heard of.
func (f *flooded) strangers(t *testing.T, n int) {
	t.Helper()
	for range n {
		f.sent++
		f.as(t, fmt.Sprintf("did:sage:ethereum:m%d", f.sent))
	}
}

// as sends a request in the name of an agent, without the key of that agent.
func (f *flooded) as(t *testing.T, name string) {
	t.Helper()
	p := peer(t, f.away.adapterFor(t, name, testSigner(t, "mallory")), bob, f.origin)
	m := wire.Message{ID: "x", Recipient: mustDID(t, bob), Role: "user", Payload: []byte("{}")}
	if _, err := p.client.Send(context.Background(), f.origin, m); err == nil {
		t.Errorf("a message that %s did not sign was accepted", name)
	}
}

// TestFirstContacts: one address that sends as often as it may, each time as
// another agent, does not keep agents away that write for the first time. Nor do
// those keep each other away when they share an address.
func TestFirstContacts(t *testing.T) {
	for name, address := range map[string]func(i int) string{
		"an address each": func(i int) string { return fmt.Sprintf("198.51.100.%d:1", i) },
		"one address":     func(int) string { return "198.51.100.1:1" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlooded(t, Limits{}, func(agent string) string {
				var i int
				if _, err := fmt.Sscanf(agent, "did:sage:ethereum:n%d", &i); err != nil {
					return floodAddress
				}
				return address(i)
			})
			f.strangers(t, 2*DefaultRequestsPerAddress)
			passed := 0
			for i := range 20 { // five in a second
				for range DefaultRequestsPerAddress / 5 {
					f.w.clock.Advance(time.Second / DefaultRequestsPerAddress)
					f.strangers(t, 1)
				}
				agent := fmt.Sprintf("did:sage:ethereum:n%d", i)
				f.w.register(agent, listing{signer: testSigner(t, agent)})
				if err := peer(t, f.away.adapterFor(t, agent, testSigner(t, agent)), bob, f.origin).SendMessage(context.Background(), text("x")); err == nil {
					passed++
				}
			}
			if passed != 20 {
				t.Errorf("%d of 20 first contacts got through", passed)
			}
		})
	}
}

// TestLookupsOfOneAddress: a quarter of the lookups in a second are for one
// address, or for one /64, until the agents that it speaks for prove themselves.
func TestLookupsOfOneAddress(t *testing.T) {
	from := "[2001:db8:0:1::1]:1"
	f := newFlooded(t, Limits{RequestsPerAddress: 1000, LookupsPerSecond: 12}, func(string) string { return from })
	f.w.register(alice, listing{signer: testSigner(t, "alice")})
	toBob := peer(t, f.away.agent(t, alice), bob, f.origin)
	known := func() {
		if err := toBob.SendMessage(context.Background(), text("x")); err != nil {
			t.Error(err)
		}
	}
	known()
	f.w.clock.Advance(2 * time.Second)
	lookups := func(n int) int {
		before := f.w.lookups()
		f.strangers(t, n)
		return f.w.lookups() - before
	}
	if n := lookups(20); n != 6 {
		t.Errorf("%d lookups at once for one address with a share of 3 in a second", n)
	}
	from = "[2001:db8:0:1:ffff::1]:1"
	if n := lookups(5); n != 0 {
		t.Errorf("%d more for another address of the /64", n)
	}
	known()
	if n := lookups(5); n != 0 {
		t.Errorf("%d more after a message of a known agent", n)
	}
	from = "[2001:db8:0:2::1]:1"
	if n := lookups(20); n != 6 {
		t.Errorf("%d for the next /64", n)
	}
	f.w.clock.Advance(time.Second)
	if n := lookups(20); n != 3 {
		t.Errorf("%d a second later", n)
	}
}

// TestUnusableEntry: an agent that the server knows has the lookups of the known
// ones until its entry in the registry is of no use. What a node does is not the
// fault of the agent.
func TestUnusableEntry(t *testing.T) {
	for name, entry := range map[string]*listing{
		"over a limit": {signer: testSigner(t, "carol"), endpoint: "https://carol.example/" + strings.Repeat("x", 3000)},
		"not listed":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlooded(t, Limits{RequestsPerAddress: 1000, LookupsPerSecond: 4}, func(agent string) string {
				if agent == alice {
					return "198.51.100.1:1"
				}
				return floodAddress
			})
			known, other := f.away.agent(t, alice), f.away.agent(t, carol)
			f.w.register(alice, listing{signer: testSigner(t, "alice")})
			f.w.register(carol, listing{signer: testSigner(t, "carol")})
			for _, a := range []*Adapter{known, other} {
				if err := peer(t, a, bob, f.origin).SendMessage(context.Background(), text("x")); err != nil {
					t.Fatal(err)
				}
			}
			f.w.clock.Advance(61 * time.Second)
			if entry != nil {
				f.w.register(carol, *entry)
			} else {
				f.w.unregister(carol)
			}
			before := f.w.lookups()
			for range 20 {
				f.as(t, carol)
			}
			if n := f.w.lookups() - before; n != 3 {
				t.Errorf("20 requests for an unusable entry caused %d lookups, one as a known agent and two as an unknown one", n)
			}
			if err := peer(t, known, bob, f.origin).SendMessage(context.Background(), text("x")); err != nil {
				t.Errorf("the other known agent: %v", err)
			}
		})
	}
}

// TestKnownAgents: who is one.
func TestKnownAgents(t *testing.T) {
	w := newWorld(t)
	l := newLookupLimit(w.agent(t, bob).agent, Limits{LookupsPerSecond: 100, ConcurrentLookups: 1})
	w.register(carol, listing{signer: testSigner(t, "carol")})
	d := mustDID(t, carol)
	lookup := func() error { _, _, err := l.Resolve(context.Background(), d); return err }
	if err := lookup(); err != nil || len(l.peers) != 0 {
		t.Errorf("a lookup makes an agent known: %v, %v", l.peers, err)
	}
	l.remember(context.Background(), d)
	w.clock.Advance(61 * time.Second)
	for _, n := range w.nodes {
		n.mu.Lock()
		n.down = true
		n.mu.Unlock()
	}
	if err := lookup(); err == nil || len(l.peers) != 1 {
		t.Errorf("a node that is down makes an agent unknown: %v, %v", l.peers, err)
	}
}

// slowResolver answers after release is closed.
type slowResolver struct {
	started chan struct{}
	release chan struct{}
}

func (r slowResolver) Resolve(ctx context.Context, _ did.DID) (did.Record, did.Observation, error) {
	select {
	case r.started <- struct{}{}:
	case <-ctx.Done(): // the test expected no lookup
		return did.Record{}, did.Observation{}, ctx.Err()
	}
	<-r.release
	return did.Record{}, did.Observation{}, stderrors.New("no such agent")
}

// TestConcurrentLookups: half of the lookups at the same time are for one address.
func TestConcurrentLookups(t *testing.T) {
	w := newWorld(t)
	agent := w.agent(t, bob).agent
	slow := slowResolver{started: make(chan struct{}), release: make(chan struct{})}
	agent.Resolver = slow
	l := newLookupLimit(agent, Limits{LookupsPerSecond: 100, ConcurrentLookups: 4})
	l.remember(context.Background(), mustDID(t, alice))
	from := func(s *requester) context.Context { return context.WithValue(context.Background(), requesterKey{}, s) }
	lookupFrom := func(ctx context.Context, name string) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, _, err := l.Resolve(ctx, mustDID(t, name))
		return err
	}
	lookup := func(name string) error { return lookupFrom(context.Background(), name) }
	ended := make(chan error)
	for s := range 2 {
		ctx := from(&requester{})
		for i := range 2 {
			go func() { ended <- lookupFrom(ctx, fmt.Sprintf("did:sage:ethereum:m%d-%d", s, i)) }()
			<-slow.started
		}
		if s == 0 {
			if err := lookupFrom(ctx, carol); !stderrors.Is(err, errSlots) {
				t.Errorf("a third lookup for one address: %v", err)
			}
		}
	}
	if err := lookup(carol); !stderrors.Is(err, errSlots) {
		t.Errorf("a fifth lookup: %v", err)
	}
	go func() { ended <- lookup(alice) }()
	select {
	case <-slow.started:
	case err := <-ended:
		t.Fatalf("the lookup of a known agent: %v", err)
	}
	close(slow.release)
	for range 5 {
		<-ended
	}
	go func() { ended <- lookup(carol) }()
	<-slow.started
	if err := <-ended; stderrors.Is(err, errSlots) {
		t.Errorf("after the others ended: %v", err)
	}
}

// TestKnownAgentsAreBounded: the memory for them, not their number.
func TestKnownAgentsAreBounded(t *testing.T) {
	l := newLookupLimit(newWorld(t).agent(t, bob).agent, Limits{})
	for i := range 3 * serverAgents {
		l.remember(context.Background(), mustDID(t, fmt.Sprintf("did:sage:ethereum:m%d", i)))
		if len(l.peers) > serverAgents {
			t.Fatalf("%d agents", len(l.peers))
		}
	}
}

func TestAddressLimit(t *testing.T) {
	w := newWorld(t)
	logged := w.logged()
	agent := w.agent(t, bob).agent
	calls := 0
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ })
	send := func(h http.Handler, remote string) bool {
		r := httptest.NewRequest(http.MethodPost, "/messages", nil)
		r.RemoteAddr = remote
		before, rec := calls, httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if calls == before && rec.Body.String() != wire.FailureBody {
			t.Errorf("the answer is %s", rec.Body)
		}
		return calls > before
	}
	passed := func(h http.Handler, n int, remote string) (sum int) {
		for range n {
			if send(h, remote) {
				sum++
			}
		}
		return sum
	}

	h := limitAddresses(next, agent, Limits{RequestsPerAddress: 2}, httpwire.PlaintextRefused)
	if n := passed(h, 9, "203.0.113.1:5"); n != 4 {
		t.Errorf("%d of 9 requests at once passed a limit of 2 in a second", n)
	}
	if send(h, "203.0.113.1:6") || send(h, "[::ffff:203.0.113.1]:5") {
		t.Error("another port, or another form of the address, is another sender")
	}
	if !send(h, "203.0.113.2:5") {
		t.Error("another address shares the limit")
	}
	if n := passed(h, 9, "[2001:db8:0:1::1]:5"); n != 4 {
		t.Errorf("IPv6: %d passed", n)
	}
	if send(h, "[2001:db8:0:1:ffff::1]:5") || !send(h, "[2001:db8:0:2::1]:5") {
		t.Error("the limit of IPv6 is not one for each /64")
	}
	if n := passed(h, 9, "@"); n != 4 {
		t.Errorf("no address: %d passed", n)
	}
	if n := strings.Count(logged.String(), "too many requests"); n != 3 {
		t.Errorf("%d lines in the log for 3 addresses", n)
	}
	// Middleware that takes the address from a proxy may leave the port out.
	if send(h, "203.0.113.1") || send(h, "2001:db8:0:1::7") {
		t.Error("an address without a port is another sender")
	}
	if n := passed(h, 9, "203.0.113.3"); n != 4 {
		t.Errorf("without a port: %d passed", n)
	}
	w.clock.Advance(time.Second)
	if n := passed(h, 9, "203.0.113.1:5"); n != 2 {
		t.Errorf("a second later: %d passed", n)
	}
	w.clock.Advance(time.Hour)
	if n := passed(h, 9, "203.0.113.1:5"); n != 4 {
		t.Errorf("an hour later: %d passed", n)
	}

	for name, c := range map[string]struct {
		rate   int
		plain  httpwire.Plaintext
		remote string
		want   int
	}{
		"default":                     {0, httpwire.PlaintextRefused, "203.0.113.1:5", 2 * DefaultRequestsPerAddress},
		"this machine":                {0, httpwire.PlaintextLoopback, "127.0.0.1:5", 100},
		"another one with PlainLocal": {0, httpwire.PlaintextLoopback, "203.0.113.1:5", 2 * DefaultRequestsPerAddress},
		"this machine, limited":       {3, httpwire.PlaintextLoopback, "127.0.0.1:5", 6},
		"proxy":                       {0, httpwire.PlaintextBehindProxy, "203.0.113.1:5", 100},
		"proxy, limited":              {3, httpwire.PlaintextBehindProxy, "203.0.113.1:5", 6},
		"none":                        {-1, httpwire.PlaintextRefused, "203.0.113.1:5", 100},
	} {
		if n := passed(limitAddresses(next, agent, Limits{RequestsPerAddress: c.rate}, c.plain), 100, c.remote); n != c.want {
			t.Errorf("%s: %d of 100 passed, not %d", name, n, c.want)
		}
	}
}

// TestAddressesAreBounded: many addresses do not take more memory, they do not
// make the server forget who is over the limit, and they have a limit too.
func TestAddressesAreBounded(t *testing.T) {
	agent := newWorld(t).agent(t, bob).agent
	l, ok := limitAddresses(nil, agent, Limits{RequestsPerAddress: 2}, httpwire.PlaintextRefused).(*addressLimit)
	if !ok {
		t.Fatal("no limit by default")
	}
	passed := func(n int, remote string) (sum int) {
		for range n {
			if _, ok, _ := l.allow(remote); ok {
				sum++
			}
		}
		return sum
	}
	if n := passed(9, "203.0.113.1:5"); n != 4 {
		t.Fatalf("%d of 9 passed", n)
	}
	for i := range 3*limitedAddresses + 1 {
		if passed(1, fmt.Sprintf("10.%d.%d.%d:5", i>>16, i>>8&255, i&255)) != 1 {
			t.Fatalf("the first request of address %d was refused", i)
		}
		if n := len(l.now) + len(l.before); n > 2*limitedAddresses {
			t.Fatalf("%d addresses", n)
		}
		if i%(limitedAddresses-1) == 0 && passed(1, "203.0.113.1:5") != 0 {
			t.Fatalf("the limit of an address that is over it was forgotten after %d others", i)
		}
		if i%1000 == 0 {
			if n := passed(9, fmt.Sprintf("[2001:db8:0:%x::1]:5", i/1000)); n != 4 {
				t.Fatalf("after %d others, %d of 9 requests of a new address passed", i, n)
			}
		}
	}
}

// TestLimitAnswer: the answer over the limit is the one to every refused
// message, so it does not tell which of the two it was (08 §2).
func TestLimitAnswer(t *testing.T) {
	w := newWorld(t)
	logged := w.logged()
	_, to := w.pair(t)
	origin := serveWith(t, to, (&inbox{}).handle, ServerConfig{Limits: Limits{RequestsPerAddress: 1}})
	var answers []string
	for range 3 {
		resp, body := post(t, origin+"/messages", "{}")
		resp.Header.Del("Date")
		answers = append(answers, fmt.Sprint(resp.Status, resp.Header, resp.ContentLength, resp.Close, body))
	}
	if answers[0] != answers[2] || !strings.Contains(answers[0], "authentication failed") {
		t.Errorf("refused: %s\nover the limit: %s", answers[0], answers[2])
	}
	if n := strings.Count(logged.String(), "too many requests"); n != 1 {
		t.Errorf("the log says %d times that the limit is reached", n)
	}
	if resp, err := http.Get(origin + "/health"); err != nil || resp.StatusCode != http.StatusOK || resp.Body.Close() != nil {
		t.Errorf("health counts as a message: %v", err)
	}
}

// TestMiddleware: what the host puts in front sees a request before anything of
// it was read or looked up, and can end it.
func TestMiddleware(t *testing.T) {
	away, w := twins(t)
	from, to := away.agent(t, alice), w.agent(t, bob)
	away.register(bob, listing{signer: testSigner(t, "bob")})
	w.register(alice, listing{signer: testSigner(t, "alice")})
	w.clock.Advance(2 * time.Minute)
	var box inbox
	refuse, seen := true, 0
	origin := serve(t, to, box.handle, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			seen++
			if refuse {
				if body, err := io.ReadAll(r.Body); err != nil || !strings.Contains(string(body), "payload") {
					t.Errorf("the body was read before: %q, %v", body, err)
				}
				http.Error(rw, "busy", http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(rw, r)
		})
	})
	toBob := peer(t, from, bob, origin)
	if err := toBob.SendMessage(context.Background(), text("x")); err == nil {
		t.Error("a request that the middleware ended got through")
	}
	if seen != 1 || w.requests() != 0 {
		t.Errorf("the middleware saw %d requests, the registry %d", seen, w.requests())
	}
	refuse = false
	if err := toBob.SendMessage(context.Background(), text("x")); err != nil || len(box.messages()) != 1 {
		t.Errorf("%d messages, error %v", len(box.messages()), err)
	}
}

// TestMaxMessagesPerPeer: the configured number of messages of one agent in six
// minutes, without an effect on another agent, and one line in the log.
func TestMaxMessagesPerPeer(t *testing.T) {
	w := newWorld(t)
	logged := w.logged()
	from, other := w.agent(t, alice), w.agent(t, carol)
	cfg := w.config(bob, keyDir(t))
	cfg.MaxMessagesPerPeer = 3
	to := w.configured(t, cfg)
	w.clock.Advance(2 * time.Minute)
	var box inbox
	origin := serve(t, to, box.handle, nil)
	send := func(a *Adapter) error { return peer(t, a, bob, origin).SendMessage(context.Background(), text("x")) }
	for i := range 6 {
		if err := send(from); (err == nil) != (i < 3) {
			t.Errorf("message %d: %v", i+1, err)
		}
	}
	if err := send(other); err != nil {
		t.Errorf("another agent: %v", err)
	}
	if n := strings.Count(logged.String(), "MaxMessagesPerPeer"); n != 1 {
		t.Errorf("the log names the setting %d times", n)
	}
	w.clock.Advance(6*time.Minute + time.Second)
	if err := send(from); err != nil {
		t.Errorf("after six minutes: %v", err)
	}
}

func TestReplayCapacity(t *testing.T) {
	w := newWorld(t)
	for set, want := range map[int]int{0: 1000, 1: 1, 20_000: 20_000, maxMessagesPerPeer: maxMessagesPerPeer} {
		cfg := w.config(bob, "keys")
		cfg.MaxMessagesPerPeer = set
		c, err := FromADKConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		// Ten agents that use all of theirs leave room in both scopes.
		if got := replayCapacity(c.MaxMessagesPerPeer); got.PerOwner != want || got.PerScope < 10*want || got.Total < 2*got.PerScope {
			t.Errorf("MaxMessagesPerPeer %d: %+v", set, got)
		}
	}
	for name, edit := range map[string]func(*config.SAGEConfig){
		"negative":  func(c *config.SAGEConfig) { c.MaxMessagesPerPeer = -1 },
		"too large": func(c *config.SAGEConfig) { c.MaxMessagesPerPeer = maxMessagesPerPeer + 1 },
		"no cache":  func(c *config.SAGEConfig) { c.CacheEnabled = false },
	} {
		cfg := w.config(bob, "keys")
		edit(cfg)
		if _, err := FromADKConfig(cfg); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// TestHandlerTimeout: a handler learns that its time is over, and the sender
// still gets a signed answer.
func TestHandlerTimeout(t *testing.T) {
	w := newWorld(t)
	logged := w.logged()
	from, to := w.pair(t)
	origin := serveWith(t, to, func(ctx context.Context, _ *types.Message) (*types.Message, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}, ServerConfig{HandlerTimeout: 50 * time.Millisecond})
	err := peer(t, from, bob, origin).SendMessage(context.Background(), text("x"))
	if err == nil || !strings.Contains(err.Error(), "did not accept") {
		t.Errorf("error %v", err)
	}
	if !strings.Contains(logged.String(), "its time was over") {
		t.Errorf("log %s", logged)
	}
}
