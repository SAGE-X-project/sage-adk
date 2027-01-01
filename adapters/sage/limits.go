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
	"net/netip"
	"sync"
	"time"

	"github.com/sage-x-project/sage/adapters/registry/ethereum"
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

	// limitedAddresses bounds the memory for the limits of remote addresses. A
	// server keeps at most twice as many.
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
	// It holds on its own for the agents that the server knows, which have sent
	// a verified message since the start, and for all others. So agents that
	// nobody knows cannot take the lookups of the peers. An agent is looked up at
	// most once in the time that its record is used, which is a minute, so a
	// server with more than 600 active peers needs more.
	//
	// Of the lookups for agents that it does not know, a remote address may use a
	// quarter. A lookup does not count for the address any more when the agent
	// has sent a verified message. Requests without a limit in
	// RequestsPerAddress do not have this one either.
	LookupsPerSecond int

	// ConcurrentLookups bounds, in the same way, how many lookups run at the
	// same time. A remote address may use half of them.
	ConcurrentLookups int
}

// ofAddress returns the part of LookupsPerSecond and ConcurrentLookups that one
// remote address may use for agents that the server does not know.
func (l Limits) ofAddress() (rate, slots int) {
	return max(1, l.LookupsPerSecond/4), max(1, l.ConcurrentLookups/2)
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

// bucket counts events. It is full when more of them happen than a rate allows
// each second, and twice as many at once.
type bucket struct {
	used float64
	at   time.Time
	told time.Time // when the log last said that it is full
}

func (b *bucket) full(now time.Time, rate int) bool {
	if passed := now.Sub(b.at); passed > 0 {
		b.used = max(0, b.used-passed.Seconds()*float64(rate))
	}
	b.at = now
	return b.used+1 > float64(2*rate)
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

// refuse returns why there is no room for one more lookup, or nil.
func (p *lookupPool) refuse(now time.Time, rate, slots int) error {
	switch {
	case p.running >= slots:
		return errSlots
	case p.full(now, rate):
		return errRate
	}
	return nil
}

func newLookupLimit(agent httpwire.Config, limits Limits) *lookupLimit {
	return &lookupLimit{
		resolver: agent.Resolver, clock: agent.Clock, settings: agent.Settings, limits: limits, peers: map[string]struct{}{},
	}
}

// Resolve implements did.KeyResolver. The verifiers log only that it failed, so
// it logs why.
func (l *lookupLimit) Resolve(ctx context.Context, d did.DID) (did.Record, did.Observation, error) {
	pools, tell, err := l.begin(requesterOf(ctx), d.String())
	if err != nil {
		if tell {
			l.report(ctx, d, err)
		}
		return did.Record{}, did.Observation{}, err
	}
	defer l.end(pools)
	record, seen, err := l.resolver.Resolve(ctx, d)
	if err != nil {
		l.report(ctx, d, err)
	}
	if stderrors.Is(err, ethereum.ErrNotFound) || stderrors.Is(err, ethereum.ErrRecord) {
		l.forget(d)
	}
	return record, seen, err
}

// begin takes a lookup out of every pool that has to pay for it. from can be nil.
func (l *lookupLimit) begin(from *requester, agent string) (pools []*lookupPool, tell bool, err error) {
	now, err := clock.Read(l.clock)
	if err != nil {
		return nil, true, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.peers[agent]; ok {
		pools = []*lookupPool{&l.known}
	} else {
		pools = []*lookupPool{&l.other}
		if from != nil {
			rate, slots := l.limits.ofAddress()
			if err := from.lookups.refuse(now, rate, slots); err != nil {
				return nil, from.lookups.tell(now), fmt.Errorf("%w, from %s", err, from.network)
			}
			pools = append(pools, &from.lookups)
		}
	}
	if err := pools[0].refuse(now, l.limits.LookupsPerSecond, l.limits.ConcurrentLookups); err != nil {
		return nil, pools[0].tell(now), err
	}
	for _, p := range pools {
		p.used++
		p.running++
	}
	return pools, false, nil
}

func (l *lookupLimit) end(pools []*lookupPool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range pools {
		p.running--
	}
}

// remember makes the signer of a verified message a peer. ctx is that of the
// request. Its address gets the lookup of a new peer back, so that many agents
// can share an address.
func (l *lookupLimit) remember(ctx context.Context, signer did.DID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.peers[signer.String()]; ok {
		return
	}
	if from := requesterOf(ctx); from != nil {
		from.lookups.used = max(0, from.lookups.used-1)
	}
	if len(l.peers) >= serverAgents {
		clear(l.peers) // who sends again is a peer again
	}
	l.peers[signer.String()] = struct{}{}
}

// forget ends that d is a peer. Nothing keeps a failed lookup, so anybody could
// repeat that of an agent without a usable entry, at the cost of the peers.
func (l *lookupLimit) forget(d did.DID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.peers, d.String())
}

func (l *lookupLimit) report(ctx context.Context, d did.DID, err error) {
	l.settings.Trace(ctx, obs.Event{
		Outcome: obs.OutcomeDiagnostic, Stage: obs.StageResolve,
		Subject: obs.Unverified(d.String()), Detail: obs.Unverified("registry lookup: " + explain(err).Error()),
	})
}

// requester is what a server keeps about a remote address, or about the /64 of an
// IPv6 address.
type requester struct {
	network  netip.Prefix
	requests bucket     // guarded by addressLimit.mu
	lookups  lookupPool // for agents that are no peers, guarded by lookupLimit.mu
}

// requesterKey is the key for the *requester of a request in its context.
type requesterKey struct{}

// requesterOf returns nil for a request from an address without a limit.
func requesterOf(ctx context.Context) *requester {
	s, _ := ctx.Value(requesterKey{}).(*requester)
	return s
}

// addressLimit bounds the requests of each remote address before anything of
// them is read.
type addressLimit struct {
	next     http.Handler
	clock    clock.Clock
	settings core.Settings
	rate     int
	all      bool // also requests from this machine

	// Who sends stays in now, or moves there from before. When now is full, it
	// takes the place of before. So an address is forgotten only when at least
	// limitedAddresses others have come since its last request.
	mu          sync.Mutex
	now, before map[netip.Prefix]*requester
}

// limitAddresses returns next behind the limit, or next if there is none.
func limitAddresses(next http.Handler, agent httpwire.Config, limits Limits, plaintext httpwire.Plaintext) http.Handler {
	rate := limits.RequestsPerAddress
	if rate < 0 || rate == 0 && plaintext == httpwire.PlaintextBehindProxy {
		return next
	}
	l := &addressLimit{next: next, clock: agent.Clock, settings: agent.Settings, rate: rate, all: rate > 0, now: map[netip.Prefix]*requester{}}
	if rate == 0 {
		l.rate = DefaultRequestsPerAddress
	}
	return l
}

func (l *addressLimit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	from, ok, tell := l.allow(r.RemoteAddr)
	if ok {
		if from != nil {
			r = r.WithContext(context.WithValue(r.Context(), requesterKey{}, from))
		}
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

// allow counts a request. from is nil if there is no limit for the address.
func (l *addressLimit) allow(remote string) (from *requester, ok, tell bool) {
	// Requests without an address, which only the host can make, share the limit
	// of the zero prefix.
	var network netip.Prefix
	if addr, err := parseAddress(remote); err == nil {
		if addr.IsLoopback() && !l.all {
			return nil, true, false
		}
		bits := addr.BitLen()
		if addr.Is6() {
			bits = 64
		}
		network = netip.PrefixFrom(addr, bits).Masked()
	}
	now, err := clock.Read(l.clock)
	if err != nil {
		return nil, false, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	from = l.find(network)
	if from.requests.full(now, l.rate) {
		return from, false, from.requests.tell(now)
	}
	from.requests.used++
	return from, true, false
}

// parseAddress takes an address with a port, as net/http writes it, and one
// without, as middleware does that reads it from a header of a proxy.
func parseAddress(remote string) (netip.Addr, error) {
	a, err := netip.ParseAddr(remote)
	if with, e := netip.ParseAddrPort(remote); e == nil {
		a, err = with.Addr(), nil
	}
	return a.Unmap().WithZone(""), err
}

// find needs l.mu.
func (l *addressLimit) find(network netip.Prefix) *requester {
	if s := l.now[network]; s != nil {
		return s
	}
	s := l.before[network]
	if s == nil {
		s = &requester{network: network}
	}
	if len(l.now) >= limitedAddresses {
		l.before, l.now = l.now, map[netip.Prefix]*requester{}
	}
	l.now[network] = s
	return s
}
