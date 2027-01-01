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
	"io"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/sage-x-project/sage/core"
	"github.com/sage-x-project/sage/core/clock"
	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/obs"
	"github.com/sage-x-project/sage/core/wire"
)

// Defaults of Limits.
const (
	DefaultRequestsPerAddress = 20
	DefaultLookupsPerSecond   = 10
	DefaultConcurrentLookups  = 8
)

const (
	// serverAgents is how many agents a server keeps the registry record of,
	// and how many it remembers as peers. Within the minute for which a record
	// is used, the default limits allow 1200 lookups.
	serverAgents = 2_000

	// limitedAddresses bounds the memory for RequestsPerAddress.
	limitedAddresses = 10_000

	// quietTime is how long the log does not repeat that a limit is reached.
	quietTime = time.Minute
)

var (
	errRate  = stderrors.New("too many registry lookups in this second")
	errSlots = stderrors.New("too many registry lookups at the same time")
)

// Limits bounds what a server does for senders that nobody has verified yet. To
// check a signature it has to look up the sender in the registry, and anybody can
// name a sender. A zero field is its default. What is over a limit gets the same
// answer as every refused message.
type Limits struct {
	// RequestsPerAddress is how many requests each second a remote address may
	// make, or the /64 of an IPv6 address, with twice as many at once. One
	// address can stand for many senders: by default there is no limit for
	// requests from this machine and for those from a proxy
	// (httpwire.PlaintextBehindProxy), and a negative value is for a server
	// behind a proxy that connects with TLS. Such a proxy has to limit them.
	RequestsPerAddress int

	// LookupsPerSecond bounds the registry lookups, with twice as many at once.
	// It holds on its own for the agents that have sent a verified message since
	// the start, and for all others. So agents that nobody knows cannot take
	// the lookups of the peers, but they can keep a new peer waiting. An agent
	// is looked up at most once in the time that its record is used, which is
	// a minute, so a server with more than 600 active peers needs more.
	LookupsPerSecond int

	// ConcurrentLookups bounds, in the same way, how many lookups run at the
	// same time.
	ConcurrentLookups int
}

func (l Limits) withDefaults() (Limits, error) {
	if l.LookupsPerSecond < 0 || l.ConcurrentLookups < 0 {
		return Limits{}, stderrors.New("the limits of the registry lookups must not be negative")
	}
	if l.LookupsPerSecond == 0 {
		l.LookupsPerSecond = DefaultLookupsPerSecond
	}
	if l.ConcurrentLookups == 0 {
		l.ConcurrentLookups = DefaultConcurrentLookups
	}
	return l, nil
}

// bucket lets rate events happen each second, and twice as many at once.
type bucket struct {
	used float64
	at   time.Time
	told time.Time // when the log last said that it is full
}

func (b *bucket) take(now time.Time, rate int) bool {
	if passed := now.Sub(b.at); passed > 0 {
		b.used = max(0, b.used-passed.Seconds()*float64(rate))
	}
	b.at = now
	if b.used+1 > float64(2*rate) {
		return false
	}
	b.used++
	return true
}

// tell reports whether the log should say that the bucket is full.
func (b *bucket) tell(now time.Time) bool {
	if !b.told.IsZero() && now.Sub(b.told) < quietTime {
		return false
	}
	b.told = now
	return true
}

// lookupLimit is the resolver behind the cache of a server, so it sees only
// lookups of agents that are not in the cache. The ones that the adapter makes to
// send a message do not pass through it.
type lookupLimit struct {
	resolver did.KeyResolver
	clock    clock.Clock
	settings core.Settings
	limits   Limits

	mu    sync.Mutex
	peers map[string]struct{} // agents that sent a verified message
	known lookupPool          // for the lookups of peers
	other lookupPool          // for all others
}

type lookupPool struct {
	bucket
	running int
}

func newLookupLimit(agent httpwire.Config, limits Limits) *lookupLimit {
	return &lookupLimit{
		resolver: agent.Resolver, clock: agent.Clock, settings: agent.Settings, limits: limits, peers: map[string]struct{}{},
	}
}

// Resolve implements did.KeyResolver. The verifiers log only that it failed, so
// it logs why.
func (l *lookupLimit) Resolve(ctx context.Context, d did.DID) (did.Record, did.Observation, error) {
	pool, tell, err := l.begin(d.String())
	if err != nil {
		if tell {
			l.report(ctx, d, err)
		}
		return did.Record{}, did.Observation{}, err
	}
	defer l.end(pool)
	record, seen, err := l.resolver.Resolve(ctx, d)
	if err != nil {
		l.report(ctx, d, err)
	}
	return record, seen, err
}

func (l *lookupLimit) begin(agent string) (pool *lookupPool, tell bool, err error) {
	now, err := clock.Read(l.clock)
	if err != nil {
		return nil, true, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	pool = &l.other
	if _, ok := l.peers[agent]; ok {
		pool = &l.known
	}
	if pool.running >= l.limits.ConcurrentLookups {
		return nil, pool.tell(now), errSlots
	}
	if !pool.take(now, l.limits.LookupsPerSecond) {
		return nil, pool.tell(now), errRate
	}
	pool.running++
	return pool, false, nil
}

func (l *lookupLimit) end(pool *lookupPool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	pool.running--
}

// remember makes the signer of a verified message a peer.
func (l *lookupLimit) remember(signer did.DID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.peers) >= serverAgents {
		clear(l.peers) // who sends again is a peer again
	}
	l.peers[signer.String()] = struct{}{}
}

func (l *lookupLimit) report(ctx context.Context, d did.DID, err error) {
	l.settings.Trace(ctx, obs.Event{
		Outcome: obs.OutcomeDiagnostic, Stage: obs.StageResolve,
		Subject: obs.Unverified(d.String()), Detail: obs.Unverified("registry lookup: " + explain(err).Error()),
	})
}

// addressLimit bounds the requests of each remote address before anything of
// them is read.
type addressLimit struct {
	next     http.Handler
	clock    clock.Clock
	settings core.Settings
	rate     int
	all      bool // also requests from this machine

	mu      sync.Mutex
	senders map[netip.Prefix]*bucket
}

// limitAddresses returns next behind the limit, or next if there is none.
func limitAddresses(next http.Handler, agent httpwire.Config, limits Limits, plaintext httpwire.Plaintext) http.Handler {
	rate := limits.RequestsPerAddress
	if rate < 0 || rate == 0 && plaintext == httpwire.PlaintextBehindProxy {
		return next
	}
	l := &addressLimit{next: next, clock: agent.Clock, settings: agent.Settings, rate: rate, all: rate > 0, senders: map[netip.Prefix]*bucket{}}
	if rate == 0 {
		l.rate = DefaultRequestsPerAddress
	}
	return l
}

func (l *addressLimit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ok, tell := l.allow(r.RemoteAddr)
	if ok {
		l.next.ServeHTTP(w, r)
		return
	}
	if tell {
		l.settings.Trace(r.Context(), obs.Event{
			Outcome: obs.OutcomeDiagnostic, Stage: obs.StageRead,
			Subject: obs.Unverified(r.RemoteAddr), Detail: obs.Known("too many requests from this address"),
		})
	}
	// The answer of httpwire.Server to every refused message (08 §2).
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("Connection", "close")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, wire.FailureBody) // an error means that the sender is gone
}

func (l *addressLimit) allow(remote string) (ok, tell bool) {
	// Requests without an address, which only a handler of the host can make,
	// share the limit of the zero prefix.
	var sender netip.Prefix
	if a, err := netip.ParseAddrPort(remote); err == nil {
		addr := a.Addr().Unmap().WithZone("")
		if addr.IsLoopback() && !l.all {
			return true, false
		}
		bits := addr.BitLen()
		if addr.Is6() {
			bits = 64
		}
		sender = netip.PrefixFrom(addr, bits).Masked()
	}
	now, err := clock.Read(l.clock)
	if err != nil {
		return false, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.senders[sender]
	if b == nil {
		if len(l.senders) >= limitedAddresses {
			clear(l.senders) // the limits of the lookups hold without it
		}
		b = &bucket{}
		l.senders[sender] = b
	}
	if b.take(now, l.rate) {
		return true, false
	}
	return false, b.tell(now)
}
