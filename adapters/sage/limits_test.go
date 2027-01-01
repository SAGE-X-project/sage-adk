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

// slowResolver answers after release is closed.
type slowResolver struct {
	started chan struct{}
	release chan struct{}
}

func (r slowResolver) Resolve(context.Context, did.DID) (did.Record, did.Observation, error) {
	r.started <- struct{}{}
	<-r.release
	return did.Record{}, did.Observation{}, stderrors.New("no such agent")
}

func TestConcurrentLookups(t *testing.T) {
	w := newWorld(t)
	agent := w.agent(t, bob).agent
	slow := slowResolver{started: make(chan struct{}), release: make(chan struct{})}
	agent.Resolver = slow
	l := newLookupLimit(agent, Limits{LookupsPerSecond: 100, ConcurrentLookups: 2})
	l.remember(mustDID(t, alice))
	lookup := func(name string) error { _, _, err := l.Resolve(context.Background(), mustDID(t, name)); return err }
	ended := make(chan error)
	for i := range 2 {
		go func() { ended <- lookup(fmt.Sprintf("did:sage:ethereum:m%d", i)) }()
		<-slow.started
	}
	if err := lookup(carol); !stderrors.Is(err, errSlots) {
		t.Errorf("a third lookup: %v", err)
	}
	go func() { ended <- lookup(alice) }()
	select {
	case <-slow.started:
	case err := <-ended:
		t.Fatalf("the lookup of a known agent: %v", err)
	}
	close(slow.release)
	for range 3 {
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
		l.remember(mustDID(t, fmt.Sprintf("did:sage:ethereum:m%d", i)))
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

func TestAddressesAreBounded(t *testing.T) {
	agent := newWorld(t).agent(t, bob).agent
	l, ok := limitAddresses(nil, agent, Limits{}, httpwire.PlaintextRefused).(*addressLimit)
	if !ok {
		t.Fatal("no limit by default")
	}
	for i := range 2*limitedAddresses + 1 {
		l.allow(fmt.Sprintf("10.%d.%d.%d:5", i>>16, i>>8&255, i&255))
		if len(l.senders) > limitedAddresses {
			t.Fatalf("%d addresses", len(l.senders))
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
