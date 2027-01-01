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
	"crypto/ed25519"
	stderrors "errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sage-x-project/sage/adapters/keystore/file"
	"github.com/sage-x-project/sage/core/crypto"
	"github.com/sage-x-project/sage/core/secret"
)

func TestKeyManager(t *testing.T) {
	dir := keyDir(t)
	pass := secret.From([]byte("correct horse"))
	km, err := NewKeyManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	public, err := km.Generate(alice, pass)
	if err != nil {
		t.Fatal(err)
	}
	if public.Alg() != crypto.AlgEd25519 || len(public.Bytes()) != ed25519.PublicKeySize {
		t.Errorf("key %v of %d bytes", public.Alg(), len(public.Bytes()))
	}
	if _, err := km.Generate(alice, pass); !stderrors.Is(err, file.ErrExists) {
		t.Errorf("a key was replaced: %v", err)
	}

	// Another manager on the same directory finds the key, under any spelling
	// of the DID.
	again, err := NewKeyManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := again.Signer("did:sage:eth:alice", pass)
	if err != nil {
		t.Fatal(err)
	}
	if string(signer.Public().Bytes()) != string(public.Bytes()) {
		t.Error("another key came back")
	}
	if _, err := again.Signer(alice, secret.From([]byte("wrong"))); !stderrors.Is(err, file.ErrDecrypt) {
		t.Errorf("wrong passphrase: %v", err)
	}
	if _, err := again.Signer(bob, pass); !stderrors.Is(err, file.ErrNotFound) {
		t.Errorf("unknown agent: %v", err)
	}

	if err := km.Delete(alice); err != nil {
		t.Fatal(err)
	}
	if _, err := km.Signer(alice, pass); !stderrors.Is(err, file.ErrNotFound) {
		t.Errorf("deleted key: %v", err)
	}
}

func TestKeyManagerTypes(t *testing.T) {
	pass := secret.From([]byte("correct horse"))
	km, err := NewKeyManager(keyDir(t))
	if err != nil {
		t.Fatal(err)
	}
	public, err := km.GenerateWithType(alice, file.KeyTypeSecp256k1, pass)
	if err != nil || public.Alg() != crypto.AlgES256K {
		t.Errorf("secp256k1: %v, %v", public, err)
	}
	for _, k := range []file.KeyType{file.KeyTypeX25519, file.KeyTypeUnknown, 99} {
		if _, err := km.GenerateWithType(bob, k, pass); !stderrors.Is(err, file.ErrKeyType) {
			t.Errorf("%v: %v", k, err)
		}
	}
}

func TestKeyManagerRefuses(t *testing.T) {
	pass := secret.From([]byte("correct horse"))
	for _, dir := range []string{"", filepath.Join(t.TempDir(), "missing", "keys")} {
		if _, err := NewKeyManager(dir); err == nil {
			t.Errorf("directory %q accepted", dir)
		}
	}
	km, err := NewKeyManager(keyDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "alice", "did:sage:alice", "did:sage:sepolia:alice"} {
		if _, err := km.Generate(name, pass); err == nil {
			t.Errorf("Generate for %q", name)
		}
		if _, err := km.Signer(name, pass); err == nil {
			t.Errorf("Signer for %q", name)
		}
		if err := km.Delete(name); err == nil {
			t.Errorf("Delete for %q", name)
		}
	}
	if _, err := km.Generate(alice, secret.Bytes{}); !stderrors.Is(err, file.ErrPassphrase) {
		t.Errorf("no passphrase: %v", err)
	}
}

// TestKeysAreEncrypted: no file of the store holds the private key.
func TestKeysAreEncrypted(t *testing.T) {
	dir := keyDir(t)
	pass := secret.From([]byte("correct horse"))
	store, err := file.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	seed := strings.Repeat("k", ed25519.SeedSize)
	if err := store.Import(file.ID{DID: mustDID(t, alice), Role: file.RoleSigning}, file.KeyTypeEd25519, secret.From([]byte(seed)), pass, file.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	km, err := NewKeyManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A key that was imported with the tools of SAGE is the key of the agent.
	signer, err := km.Signer(alice, pass)
	if err != nil {
		t.Fatal(err)
	}
	want := ed25519.NewKeyFromSeed([]byte(seed)).Public().(ed25519.PublicKey)
	if string(signer.Public().Bytes()) != string(want) {
		t.Error("another key came back")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) == 0 {
		t.Fatalf("%d files, %v", len(files), err)
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), seed) {
			t.Errorf("%s holds the key", f.Name())
		}
		if info, err := f.Info(); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v, %v", f.Name(), info.Mode(), err)
		}
	}
}
