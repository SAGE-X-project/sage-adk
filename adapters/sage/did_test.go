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
	"log/slog"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sage-x-project/sage/adapters/registry/ethereum"
	"github.com/sage-x-project/sage/core"

	"github.com/sage-x-project/sage-adk/config"
)

// resolver returns the resolver that an agent with this configuration has.
func (w *world) resolver(t *testing.T, edit func(*config.SAGEConfig)) (*DIDResolver, error) {
	t.Helper()
	c := w.config(alice, "keys")
	if edit != nil {
		edit(c)
	}
	cfg, err := FromADKConfig(c)
	if err != nil {
		return nil, err
	}
	settings, err := newSettings(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return nil, err
	}
	return newDIDResolver(cfg, w.clock, settings)
}

func TestDIDResolver(t *testing.T) {
	w := newWorld(t)
	w.register(bob, listing{signer: testSigner(t, "bob"), endpoint: "https://bob.example"})
	w.register("did:sage:ethereum:gone", listing{signer: testSigner(t, "gone"), inactive: true})
	r, err := w.resolver(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	agent, err := r.Resolve(ctx, "did:sage:eth:bob")
	if err != nil {
		t.Fatal(err)
	}
	if agent.DID().String() != bob || agent.Profile().Endpoint != "https://bob.example" {
		t.Errorf("agent %v at %q", agent.DID(), agent.Profile().Endpoint)
	}
	key, err := r.ResolvePublicKey(ctx, bob)
	if err != nil || string(key.Bytes()) != string(testSigner(t, "bob").Public().Bytes()) {
		t.Errorf("key %v, %v", key, err)
	}
	capabilities, err := r.GetAgentCapabilities(ctx, bob)
	if want := map[string]interface{}{"skills": []interface{}{"sum"}}; err != nil || !reflect.DeepEqual(capabilities, want) {
		t.Errorf("capabilities %v, %v", capabilities, err)
	}
	if active, err := r.IsActive(ctx, bob); err != nil || !active {
		t.Errorf("bob: active %v, %v", active, err)
	}
	if active, err := r.IsActive(ctx, "did:sage:ethereum:gone"); err != nil || active {
		t.Errorf("gone: active %v, %v", active, err)
	}
	if n := w.lookups(); n != 2 {
		t.Errorf("%d lookups for two agents", n)
	}

	for _, name := range []string{"did:sage:ethereum:nobody", "did:sage:ethereum:gone", "", "did:sage:bob", "did:sage:sepolia:bob", "did:sage:solana:bob"} {
		if _, err := r.Resolve(ctx, name); err == nil {
			t.Errorf("Resolve(%q) succeeds", name)
		}
		if key, err := r.ResolvePublicKey(ctx, name); err == nil || key != nil {
			t.Errorf("ResolvePublicKey(%q) = %v", name, key)
		}
		if c, err := r.GetAgentCapabilities(ctx, name); err == nil || c != nil {
			t.Errorf("GetAgentCapabilities(%q) = %v", name, c)
		}
	}
	if active, err := r.IsActive(ctx, "did:sage:ethereum:nobody"); err == nil || active {
		t.Errorf("nobody: active %v, %v", active, err)
	}
}

// TestRevocationIsSeen: a record is used for at most a minute, or for the
// shorter time of the configuration (E06-12).
func TestRevocationIsSeen(t *testing.T) {
	for name, c := range map[string]struct{ ttl, wait time.Duration }{
		"default":             {0, 61 * time.Second},
		"longer than allowed": {time.Hour, 61 * time.Second},
		"shorter":             {10 * time.Second, 11 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.register(bob, listing{signer: testSigner(t, "bob")})
			r, err := w.resolver(t, func(s *config.SAGEConfig) { s.CacheTTL = c.ttl })
			if err != nil {
				t.Fatal(err)
			}
			if active, err := r.IsActive(context.Background(), bob); err != nil || !active {
				t.Fatalf("active %v, %v", active, err)
			}
			w.register(bob, listing{signer: testSigner(t, "bob"), inactive: true})
			w.clock.Advance(c.wait)
			if active, err := r.IsActive(context.Background(), bob); err != nil || active {
				t.Errorf("active %v, %v after %v", active, err, c.wait)
			}
		})
	}
}

// TestOneNetwork: one network, one registry, and nodes that agree (E06-07,
// E06-12). Everything else is refused before a message is sent.
func TestOneNetwork(t *testing.T) {
	w := newWorld(t)
	for name, edit := range map[string]func(*config.SAGEConfig){
		"one node":                  func(c *config.SAGEConfig) { c.RPCEndpoints = nil },
		"one node twice":            func(c *config.SAGEConfig) { c.RPCEndpoints = []string{c.RPCEndpoint} },
		"trusted node of several":   func(c *config.SAGEConfig) { c.SingleTrustedNode = true },
		"plain HTTP on the network": func(c *config.SAGEConfig) { c.RPCEndpoint = "http://node.example" },
		"unknown network":           func(c *config.SAGEConfig) { c.Network = "sepolla" },
		"Kaia":                      func(c *config.SAGEConfig) { c.Network = "kaia" },
		"Kairos":                    func(c *config.SAGEConfig) { c.Network = "kairos" },
		"no registry":               func(c *config.SAGEConfig) { c.ContractAddress = "" },
		"registry is no address":    func(c *config.SAGEConfig) { c.ContractAddress = "0xABC" },
		"wrong checksum":            func(c *config.SAGEConfig) { c.ContractAddress = strings.Replace(testRegistry, "5Fb", "5fb", 1) },
		"superseded registry":       func(c *config.SAGEConfig) { c.ContractAddress = "0xc7ecf7ad6ee71cb0d94f0eb00f46f1ddf432a808" },
	} {
		if _, err := w.resolver(t, edit); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := w.resolver(t, func(c *config.SAGEConfig) { c.RPCEndpoints, c.SingleTrustedNode = nil, true }); err != nil {
		t.Errorf("a declared trusted node: %v", err)
	}

	w.register(bob, listing{signer: testSigner(t, "bob")})
	for name, edit := range map[string]func(*config.SAGEConfig){
		"nodes of another network": func(c *config.SAGEConfig) { c.Network = "sepolia" },
		"another contract":         func(c *config.SAGEConfig) { c.ContractAddress = "0x0123456789012345678901234567890123456789" },
	} {
		r, err := w.resolver(t, edit)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if _, _, err := r.Resolver().Resolve(context.Background(), mustDID(t, bob)); !stderrors.Is(err, ethereum.ErrNetwork) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := r.Resolve(context.Background(), bob); !stderrors.Is(err, core.ErrAuthentication) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestConfigNamesOneNetwork: a Config that a host fills in itself has the
// network and the registry in two places each.
func TestConfigNamesOneNetwork(t *testing.T) {
	w := newWorld(t)
	for name, edit := range map[string]func(*Config){
		"chain of another network": func(c *Config) { c.Blockchain.ChainID = big.NewInt(1) },
		"chain out of range":       func(c *Config) { c.Blockchain.ChainID = new(big.Int).Lsh(big.NewInt(1), 64) },
		"another registry":         func(c *Config) { c.DID.RegistryAddress = "0x0123456789012345678901234567890123456789" },
		"no registry for the DID":  func(c *Config) { c.DID.RegistryAddress = "" },
		"nothing":                  func(c *Config) { c.Config = nil },
	} {
		cfg, err := FromADKConfig(w.config(alice, "keys"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := NewDIDResolver(cfg); err != nil {
			t.Fatalf("the unchanged configuration: %v", err)
		}
		edit(cfg)
		if _, err := NewDIDResolver(cfg); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := NewDIDResolver(nil); err == nil {
		t.Error("no configuration accepted")
	}
}

// TestFinalizedBlocks: only a local development chain, which has no finalized
// block, is read at a block that the network could still drop.
func TestFinalizedBlocks(t *testing.T) {
	w := newWorld(t)
	for network, confirmations := range map[string]uint64{"ethereum": 0, "mainnet": 0, "sepolia": 0, "goerli": 0, "local": 1, "localhost": 1} {
		cfg := w.config(alice, "keys")
		cfg.Network = network
		c, err := FromADKConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		registry, err := registryConfig(c.DID, c.Blockchain)
		if err != nil {
			t.Fatal(err)
		}
		if registry.Confirmations != confirmations || registry.MaxBlockAge != 30*time.Minute {
			t.Errorf("%s: %d confirmations, blocks up to %v", network, registry.Confirmations, registry.MaxBlockAge)
		}
	}

	w.register(bob, listing{signer: testSigner(t, "bob")})
	for _, n := range w.nodes {
		n.chain = 11155111
	}
	r, err := w.resolver(t, func(c *config.SAGEConfig) { c.Network = "sepolia" })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(context.Background(), bob); err != nil {
		t.Fatal(err)
	}
	for _, n := range w.nodes {
		if got := n.blocks(); got != "finalized" {
			t.Errorf("the blocks read on a public network: %s", got)
		}
	}
}
