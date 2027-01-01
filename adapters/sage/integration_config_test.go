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
	"testing"

	adkconfig "github.com/sage-x-project/sage-adk/config"
)

// TestIntegration_ConfigValidation tests config validation with various scenarios.
func TestIntegration_ConfigValidation(t *testing.T) {
	keyPath := t.TempDir()

	tests := []struct {
		name    string
		config  *adkconfig.SAGEConfig
		wantErr bool
	}{
		{
			name: "valid ethereum config",
			config: &adkconfig.SAGEConfig{
				Enabled:         true,
				Network:         "ethereum",
				DID:             "did:sage:ethereum:0x123",
				RPCEndpoint:     "https://eth.example.com",
				ContractAddress: "0xABC",
				PrivateKeyPath:  keyPath,
				CacheEnabled:    true,
			},
			wantErr: false,
		},
		{
			name: "valid sepolia config",
			config: &adkconfig.SAGEConfig{
				Enabled:         true,
				Network:         "sepolia",
				DID:             "did:sage:ethereum:0x456",
				RPCEndpoint:     "https://sepolia.example.com",
				ContractAddress: "0xDEF",
				PrivateKeyPath:  keyPath,
				CacheEnabled:    true,
			},
			wantErr: false,
		},
		{
			name: "valid kaia config",
			config: &adkconfig.SAGEConfig{
				Enabled:         true,
				Network:         "kaia",
				DID:             "did:sage:ethereum:0x789",
				RPCEndpoint:     "https://kaia.example.com",
				ContractAddress: "0xGHI",
				PrivateKeyPath:  keyPath,
				CacheEnabled:    true,
			},
			wantErr: false,
		},
		{
			name: "missing DID",
			config: &adkconfig.SAGEConfig{
				Enabled:         true,
				Network:         "ethereum",
				DID:             "",
				RPCEndpoint:     "https://eth.example.com",
				ContractAddress: "0xABC",
				PrivateKeyPath:  keyPath,
				CacheEnabled:    true,
			},
			wantErr: true,
		},
		{
			name: "missing network",
			config: &adkconfig.SAGEConfig{
				Enabled:         true,
				Network:         "",
				DID:             "did:sage:ethereum:0x123",
				RPCEndpoint:     "https://eth.example.com",
				ContractAddress: "0xABC",
				PrivateKeyPath:  keyPath,
				CacheEnabled:    true,
			},
			wantErr: true,
		},
		{
			name: "missing RPC endpoint",
			config: &adkconfig.SAGEConfig{
				Enabled:         true,
				Network:         "ethereum",
				DID:             "did:sage:ethereum:0x123",
				RPCEndpoint:     "",
				ContractAddress: "0xABC",
				PrivateKeyPath:  keyPath,
				CacheEnabled:    true,
			},
			wantErr: true,
		},
		{
			name: "missing private key path",
			config: &adkconfig.SAGEConfig{
				Enabled:         true,
				Network:         "ethereum",
				DID:             "did:sage:ethereum:0x123",
				RPCEndpoint:     "https://eth.example.com",
				ContractAddress: "0xABC",
				PrivateKeyPath:  "",
				CacheEnabled:    true,
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := FromADKConfig(tt.config)

			if tt.wantErr {
				if err == nil {
					t.Error("FromADKConfig() should have failed")
				}
				return
			}

			if err != nil {
				t.Fatalf("FromADKConfig() failed: %v", err)
			}

			if err := cfg.Validate(); err != nil {
				t.Errorf("Validate() failed: %v", err)
			}
		})
	}
}

// TestIntegration_NetworkChainIDMapping tests network to chain ID mapping.
func TestIntegration_NetworkChainIDMapping(t *testing.T) {
	keyPath := t.TempDir()

	tests := []struct {
		network         string
		expectedChainID int64
	}{
		{"ethereum", 1},
		{"mainnet", 1},
		{"sepolia", 11155111},
		{"goerli", 5},
		{"kaia", 8217},
		{"cypress", 8217},
		{"kairos", 1001},
		{"kaia-testnet", 1001},
		{"local", 31337},
		{"localhost", 31337},
	}

	for _, tt := range tests {
		t.Run(tt.network, func(t *testing.T) {
			adkCfg := &adkconfig.SAGEConfig{
				Enabled:         true,
				Network:         tt.network,
				DID:             "did:sage:ethereum:0x123",
				RPCEndpoint:     "https://" + tt.network + ".example.com",
				ContractAddress: "0xABC",
				PrivateKeyPath:  keyPath,
				CacheEnabled:    true,
			}

			cfg, err := FromADKConfig(adkCfg)
			if err != nil {
				t.Fatalf("FromADKConfig() failed: %v", err)
			}

			if cfg.Blockchain.ChainID.Int64() != tt.expectedChainID {
				t.Errorf("ChainID = %d, want %d", cfg.Blockchain.ChainID.Int64(), tt.expectedChainID)
			}
		})
	}
}

// TestIntegration_EnvironmentDetection tests environment detection from network.
func TestIntegration_EnvironmentDetection(t *testing.T) {
	keyPath := t.TempDir()

	tests := []struct {
		network     string
		expectedEnv string
	}{
		{"ethereum", "production"},
		{"mainnet", "production"},
		{"kaia", "production"},
		{"cypress", "production"},
		{"sepolia", "testnet"},
		{"goerli", "testnet"},
		{"kairos", "testnet"},
		{"kaia-testnet", "testnet"},
		{"local", "development"},
		{"localhost", "development"},
	}

	for _, tt := range tests {
		t.Run(tt.network, func(t *testing.T) {
			adkCfg := &adkconfig.SAGEConfig{
				Enabled:         true,
				Network:         tt.network,
				DID:             "did:sage:ethereum:0x123",
				RPCEndpoint:     "https://" + tt.network + ".example.com",
				ContractAddress: "0xABC",
				PrivateKeyPath:  keyPath,
				CacheEnabled:    true,
			}

			cfg, err := FromADKConfig(adkCfg)
			if err != nil {
				t.Fatalf("FromADKConfig() failed: %v", err)
			}

			if cfg.Environment != tt.expectedEnv {
				t.Errorf("Environment = %s, want %s", cfg.Environment, tt.expectedEnv)
			}
		})
	}
}
