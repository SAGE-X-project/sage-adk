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

package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/sage-x-project/sage-adk/core/protocol"
	adkerrors "github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// TestSAGENotSentUnsigned: Client has no signing key, so what has to be signed is
// not sent at all.
func TestSAGENotSentUnsigned(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	plain := func() *types.Message {
		return types.NewMessage(types.MessageRoleUser, []types.Part{types.NewTextPart("x")})
	}
	claimed := func() *types.Message {
		m := plain()
		m.Security = &types.SecurityMetadata{Mode: types.ProtocolModeSAGE, AgentDID: "did:sage:ethereum:alice"}
		return m
	}
	for name, c := range map[string]struct {
		mode protocol.ProtocolMode
		msg  *types.Message
		want bool // the message is refused
	}{
		"SAGE mode":             {protocol.ProtocolSAGE, plain(), true},
		"SAGE message":          {protocol.ProtocolAuto, claimed(), true},
		"SAGE message over A2A": {protocol.ProtocolA2A, claimed(), true},
		"plain":                 {protocol.ProtocolAuto, plain(), false},
	} {
		t.Run(name, func(t *testing.T) {
			http, err := NewClient(server.URL, WithProtocol(c.mode), WithRetry(0, 0, 0))
			if err != nil {
				t.Fatal(err)
			}
			grpc, err := NewGRPCClient(server.Listener.Addr().String(), WithProtocol(c.mode), WithRetry(0, 0, 0))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := grpc.Close(); err != nil {
					t.Error(err)
				}
			}()
			for call, f := range map[string]func() error{
				"SendMessage":      func() error { _, err := http.SendMessage(context.Background(), c.msg); return err },
				"StreamMessage":    func() error { _, err := http.StreamMessage(context.Background(), c.msg); return err },
				"gRPC SendMessage": func() error { _, err := grpc.SendMessage(context.Background(), c.msg); return err },
				"gRPC Send": func() error {
					return (&grpcMessageStream{mode: c.mode}).Send(c.msg)
				},
			} {
				if !c.want && call == "gRPC Send" {
					continue // it has no stream to send to
				}
				before := requests.Load()
				err := f()
				if errors.Is(err, adkerrors.ErrNotImplemented) != c.want {
					t.Errorf("%s: %v", call, err)
				}
				if c.want && requests.Load() != before {
					t.Errorf("%s sent the message", call)
				}
			}
		})
	}
	if requests.Load() == 0 {
		t.Error("the plain message did not arrive")
	}
}
