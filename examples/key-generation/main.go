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

//go:build examples
// +build examples

package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/sage-x-project/sage-adk/adapters/sage"
	"github.com/sage-x-project/sage/core/secret"
)

// This tool makes the signing key of a SAGE agent, stores it encrypted and
// prints the public key, which the owner lists in the registry.

func main() {
	dir := flag.String("dir", "./keys", "Directory of the encrypted key store")
	agentDID := flag.String("did", "", "DID of the agent, such as did:sage:ethereum:my-agent")
	flag.Parse()

	passphrase := secret.From([]byte(os.Getenv("SAGE_KEY_PASSPHRASE")))
	defer passphrase.Destroy()
	if err := generate(*dir, *agentDID, passphrase); err != nil {
		log.Fatal(err)
	}
}

func generate(dir, agentDID string, passphrase secret.Bytes) error {
	keys, err := sage.NewKeyManager(dir)
	if err != nil {
		return err
	}
	public, err := keys.Generate(agentDID, passphrase)
	if err != nil {
		return err
	}
	fmt.Printf("agent:      %s\n", agentDID)
	fmt.Printf("key store:  %s\n", dir)
	fmt.Printf("public key: %x (Ed25519)\n", public.Bytes())
	fmt.Println()
	fmt.Println("Next: register the DID with this public key. Without the passphrase")
	fmt.Println("nobody can open the key, and there is no way to recover it.")
	return nil
}
