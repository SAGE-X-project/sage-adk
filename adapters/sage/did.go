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
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/sage-x-project/sage/adapters/registry/ethereum"
	"github.com/sage-x-project/sage/core"
	"github.com/sage-x-project/sage/core/clock"
	"github.com/sage-x-project/sage/core/crypto"
	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/obs"

	"github.com/sage-x-project/sage-adk/adapters/sage/configmodel"
)

// defaultCacheSize is the number of agents in the cache when the configuration
// does not say it.
const defaultCacheSize = 1000

// DIDResolver looks up agents in the one registry of the configured network.
// There is no other registry, network or earlier result to fall back to.
type DIDResolver struct {
	resolver did.KeyResolver
	policy   did.Policy
}

// NewDIDResolver returns the resolver for the network, the registry and the
// nodes of cfg. It contacts no node.
func NewDIDResolver(cfg *Config) (*DIDResolver, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	settings, err := newSettings(cfg, slog.Default())
	if err != nil {
		return nil, err
	}
	return newDIDResolver(cfg, clock.System(), settings)
}

// newSettings returns the settings of SAGE 0.9.0-draft.1.1 with the cache time
// of cfg, which may shorten the time that a record is used and not extend it.
func newSettings(cfg *Config, log *slog.Logger) (core.Settings, error) {
	limits := core.DefaultLimits()
	if ttl := cfg.DID.CacheTTL; ttl != 0 && ttl < limits.MaxResolutionAge {
		limits.MaxResolutionAge = ttl
	}
	settings, err := core.NewSettings(
		core.WithSpecVersion(string(core.V0_9_0_Draft1_1)),
		core.WithLimits(limits),
		core.WithTracer(obs.SlogTracer{Logger: log}),
	)
	if err != nil {
		return core.Settings{}, fmt.Errorf("invalid settings: %w", err)
	}
	return settings, nil
}

func newDIDResolver(cfg *Config, c clock.Clock, settings core.Settings) (*DIDResolver, error) {
	registry, err := registryConfig(cfg.DID, cfg.Blockchain)
	if err != nil {
		return nil, err
	}
	registry.Clock = c
	source, err := ethereum.NewResolver(registry)
	if err != nil {
		return nil, fmt.Errorf("failed to create the registry resolver: %w", err)
	}
	size := cfg.DID.CacheSize
	if size == 0 {
		size = defaultCacheSize
	}
	cached, err := did.NewCachingResolver(c, settings, source, size)
	if err != nil {
		return nil, fmt.Errorf("failed to create the resolver cache: %w", err)
	}
	return &DIDResolver{resolver: cached, policy: did.Policy{Clock: c, Settings: settings}}, nil
}

// registryConfig names the one network and the one registry. The configuration
// says both twice, and a contradiction is refused instead of picking one.
func registryConfig(id *configmodel.DIDConfig, chain *configmodel.BlockchainConfig) (ethereum.Config, error) {
	switch id.Network {
	case "ethereum", "mainnet", "sepolia", "goerli", "local", "localhost":
	default:
		return ethereum.Config{}, fmt.Errorf("unsupported network: %s", id.Network)
	}
	chainID := getChainIDFromNetwork(id.Network)
	if chainID == nil || chain.ChainID.Cmp(chainID) != 0 {
		return ethereum.Config{}, fmt.Errorf("chain ID %v is not the one of the network %s", chain.ChainID, id.Network)
	}
	if !strings.EqualFold(id.RegistryAddress, chain.ContractAddr) {
		return ethereum.Config{}, fmt.Errorf("the DID config and the blockchain config name two registries")
	}
	nodes := append([]string{chain.NetworkRPC}, chain.AdditionalRPCs...)
	c := ethereum.DefaultConfig(chainID.Uint64(), chain.ContractAddr, nodes...)
	c.SingleTrustedNode = chain.SingleTrustedNode
	if chain.RequestTimeout > 0 {
		c.Fetch.Timeout = chain.RequestTimeout
	}
	if id.Network == "local" || id.Network == "localhost" {
		// A development chain has no finalized block to read.
		c.Confirmations = 1
	}
	return c, nil
}

// Resolver returns the resolver for the constructors of SAGE, such as
// httpwire.Config. Its errors say why a lookup failed; those of the methods of
// DIDResolver say only that it did.
func (r *DIDResolver) Resolver() did.KeyResolver {
	return r.resolver
}

// Resolve returns the agent if the registry lists it as active with a key that
// may sign for it.
func (r *DIDResolver) Resolve(ctx context.Context, agentDID string) (did.Agent, error) {
	d, err := did.Parse(agentDID)
	if err != nil {
		return did.Agent{}, fmt.Errorf("invalid agent DID: %w", err)
	}
	agent, err := did.ResolveAgent(ctx, r.resolver, d, r.policy)
	if err != nil {
		return did.Agent{}, fmt.Errorf("failed to resolve the agent: %w", err)
	}
	return agent, nil
}

// ResolvePublicKey returns the key that verifies the messages of the agent.
func (r *DIDResolver) ResolvePublicKey(ctx context.Context, agentDID string) (crypto.PublicKey, error) {
	agent, err := r.Resolve(ctx, agentDID)
	if err != nil {
		return nil, err
	}
	return agent.SigningKey().PublicKey(), nil
}

// IsActive says whether the registry lists the agent as active. It returns an
// error when that is not known, which is not the same as false.
func (r *DIDResolver) IsActive(ctx context.Context, agentDID string) (bool, error) {
	_, err := r.Resolve(ctx, agentDID)
	var rejected *core.Rejection
	if stderrors.As(err, &rejected) && rejected.Reason() == obs.ReasonInactive {
		return false, nil
	}
	return err == nil, err
}

// GetAgentCapabilities returns the capabilities that the owner of the agent
// wrote into the registry. They are a claim of the owner.
func (r *DIDResolver) GetAgentCapabilities(ctx context.Context, agentDID string) (map[string]interface{}, error) {
	agent, err := r.Resolve(ctx, agentDID)
	if err != nil {
		return nil, err
	}
	raw := agent.Profile().Capabilities
	if len(raw) == 0 {
		return map[string]interface{}{}, nil
	}
	var capabilities map[string]interface{}
	if err := json.Unmarshal(raw, &capabilities); err != nil {
		return nil, fmt.Errorf("the capabilities of the agent are not a JSON object")
	}
	return capabilities, nil
}
