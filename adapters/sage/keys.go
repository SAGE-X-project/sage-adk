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
	"fmt"

	"github.com/sage-x-project/sage/adapters/keystore/file"
	"github.com/sage-x-project/sage/core/crypto"
	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/secret"
)

// KeyManager keeps the signing keys of agents in the encrypted key store of
// SAGE, one directory with one file for each agent. It gives out handles that
// sign, and no private key.
//
// A DID does not name its network, so the agents of two networks need two
// directories.
type KeyManager struct {
	store *file.Store
}

// NewKeyManager opens the key store in dir. If dir does not exist, it is made;
// its parent must exist. A file, or a directory that other users can open, is
// refused.
func NewKeyManager(dir string) (*KeyManager, error) {
	if dir == "" {
		return nil, fmt.Errorf("the directory of the key store is required")
	}
	store, err := file.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to open the key store: %w", err)
	}
	return &KeyManager{store: store}, nil
}

// Generate makes an Ed25519 key for the agent, stores it encrypted under the
// passphrase and returns the public key, which the owner lists in the registry.
// It does not replace a key that the agent has.
func (km *KeyManager) Generate(agentDID string, passphrase secret.Bytes) (crypto.PublicKey, error) {
	return km.GenerateWithType(agentDID, file.KeyTypeEd25519, passphrase)
}

// GenerateWithType is Generate for an Ed25519 or a secp256k1 key.
func (km *KeyManager) GenerateWithType(agentDID string, keyType file.KeyType, passphrase secret.Bytes) (crypto.PublicKey, error) {
	id, err := signingKey(agentDID)
	if err != nil {
		return nil, err
	}
	if err := km.store.Create(id, keyType, passphrase, file.WriteOptions{}); err != nil {
		return nil, fmt.Errorf("failed to generate a key: %w", err)
	}
	// The public key comes from the decrypted entry, which also shows that
	// the key can be opened again.
	signer, err := km.store.Signer(id, passphrase)
	if err != nil {
		return nil, fmt.Errorf("failed to open the new key: %w", err)
	}
	return signer.Public(), nil
}

// Signer returns a handle that signs with the key of the agent.
func (km *KeyManager) Signer(agentDID string, passphrase secret.Bytes) (crypto.Signer, error) {
	id, err := signingKey(agentDID)
	if err != nil {
		return nil, err
	}
	signer, err := km.store.Signer(id, passphrase)
	if err != nil {
		return nil, fmt.Errorf("failed to open the signing key: %w", err)
	}
	return signer, nil
}

// Delete removes the key of the agent from the store.
func (km *KeyManager) Delete(agentDID string) error {
	id, err := signingKey(agentDID)
	if err != nil {
		return err
	}
	if err := km.store.Delete(id); err != nil {
		return fmt.Errorf("failed to delete the signing key: %w", err)
	}
	return nil
}

func signingKey(agentDID string) (file.ID, error) {
	d, err := did.Parse(agentDID)
	if err != nil {
		return file.ID{}, fmt.Errorf("invalid agent DID: %w", err)
	}
	return file.ID{DID: d, Role: file.RoleSigning}, nil
}
