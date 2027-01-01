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
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/sha3"

	"github.com/sage-x-project/sage/core/clock"
	"github.com/sage-x-project/sage/core/crypto"
)

const (
	localChain   = 31337
	testRegistry = "0x5FbDB2315678afecb367f032d93F642f64180aa3"
)

var testNow = time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)

// listing is the entry of one agent in the fake registry.
type listing struct {
	endpoint string
	signer   crypto.Signer
	inactive bool
	chain    uint64
}

// node is a JSON-RPC server with the two calls of the AgentCardRegistry that a
// resolver makes. It answers for one registry address on one chain.
type node struct {
	url string

	mu     sync.Mutex
	clock  clock.Clock
	chain  uint64
	agents map[string]listing
	down   bool          // gives no answer
	age    time.Duration // of the newest block
	tags   []string      // the blocks that were asked for
	asked  int           // requests
	reads  int           // those for an agent
}

func newNode(t *testing.T, c clock.Clock, agents map[string]listing) *node {
	t.Helper()
	n := &node{clock: c, chain: localChain, agents: agents}
	server := httptest.NewServer(n)
	t.Cleanup(server.Close)
	n.url = server.URL
	return n
}

func (n *node) lookups() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.reads
}

// blocks returns the names of the blocks that were asked for.
func (n *node) blocks() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Join(n.tags, " ")
}

func (n *node) requests() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.asked
}

func (n *node) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.asked++
	if n.down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": n.answer(req.Method, req.Params)})
}

func (n *node) answer(method string, params []json.RawMessage) any {
	switch method {
	case "eth_chainId":
		return quantity(n.chain)
	case "eth_blockNumber":
		return quantity(100)
	case "eth_getBlockByNumber":
		now, err := n.clock.Now()
		if err != nil {
			return nil
		}
		number := quantity(100)
		tag := strings.Trim(string(params[0]), `"`)
		n.tags = append(n.tags, tag)
		if strings.HasPrefix(tag, "0x") {
			number = tag
		}
		return map[string]any{"number": number, "timestamp": quantity(uint64(now.Add(-n.age).Unix())), "hash": "0x" + hex.EncodeToString(word(7))}
	case "eth_getCode":
		return "0x"
	case "eth_call":
		return n.call(params[0])
	}
	return nil
}

// call answers like the contract: an unknown DID gives an empty entry. At
// another address there is no contract, so the answer is empty.
func (n *node) call(param json.RawMessage) any {
	var msg struct {
		To    string `json:"to"`
		Input string `json:"input"`
	}
	if json.Unmarshal(param, &msg) != nil || !equalHex(msg.To, testRegistry) {
		return "0x"
	}
	input, err := hex.DecodeString(msg.Input[2:])
	if err != nil {
		return "0x"
	}
	switch string(input[:4]) {
	case selector("getAgentByDID(string)"):
		n.reads++
		length := binary.BigEndian.Uint64(input[4+32+24 : 4+64])
		name := string(input[4+64 : 4+64+length])
		return "0x" + hex.EncodeToString(n.agentEntry(name))
	case selector("getKey(bytes32)"):
		for name, l := range n.agents {
			if string(keyHash(name)) == string(input[4:36]) {
				return "0x" + hex.EncodeToString(keyEntry(name, l.signer))
			}
		}
	}
	return "0x"
}

func (n *node) agentEntry(name string) []byte {
	l, ok := n.agents[name]
	if !ok {
		return tuple("", "", "", "", [][]byte{}, "", word(0), word(0), word(0), word(0), word(0), []byte{})
	}
	chain := l.chain
	if chain == 0 {
		chain = n.chain
	}
	active := word(1)
	if l.inactive {
		active = word(0)
	}
	registered := word(uint64(testNow.Add(-time.Hour).Unix()))
	return tuple(name, "agent", "", l.endpoint, [][]byte{keyHash(name)}, `{"skills":["sum"]}`,
		word(0xabcd), registered, registered, active, word(chain), []byte{})
}

func keyEntry(name string, s crypto.Signer) []byte {
	kind := uint64(1)
	if s.Public().Alg() == crypto.AlgES256K {
		kind = 0
	}
	data := s.Public().Bytes()
	proof, err := crypto.SignPoP(context.Background(), s, name, data)
	if err != nil {
		panic(err)
	}
	return tuple(word(kind), data, proof.Bytes(), word(1), word(uint64(testNow.Add(-time.Hour).Unix())))
}

func keyHash(name string) []byte { return keccak([]byte(name)) }

func keccak(b []byte) []byte {
	h := sha3.NewLegacyKeccak256()
	h.Write(b)
	return h.Sum(nil)
}

func selector(signature string) string { return string(keccak([]byte(signature))[:4]) }

// word is a uint256. tuple tells it from bytes by its type.
type wordValue []byte

func word(v uint64) wordValue { return binary.BigEndian.AppendUint64(make([]byte, 24, 32), v) }

// tuple is the ABI encoding of one struct with dynamic members.
func tuple(members ...any) []byte {
	var head, tail []byte
	dynamic := func(length int, content []byte) {
		head = append(head, word(uint64(32*len(members)+len(tail)))...)
		tail = append(append(tail, word(uint64(length))...), content...)
		tail = append(tail, make([]byte, (32-len(tail)%32)%32)...)
	}
	for _, m := range members {
		switch v := m.(type) {
		case wordValue:
			head = append(head, v...)
		case string:
			dynamic(len(v), []byte(v))
		case []byte:
			dynamic(len(v), v)
		case [][]byte:
			var all []byte
			for _, e := range v {
				all = append(all, e...)
			}
			dynamic(len(v), all)
		}
	}
	return append(append(word(32), head...), tail...)
}

func quantity(v uint64) string {
	b := binary.BigEndian.AppendUint64(nil, v)
	s := hex.EncodeToString(b)
	for len(s) > 1 && s[0] == '0' {
		s = s[1:]
	}
	return "0x" + s
}

func equalHex(a, b string) bool {
	x, errA := hex.DecodeString(a[2:])
	y, errB := hex.DecodeString(b[2:])
	return errA == nil && errB == nil && string(x) == string(y)
}
