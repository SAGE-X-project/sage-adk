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

package message

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/sage-x-project/sage-adk/core/protocol"
	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// checker is a SAGE adapter that knows one verified message.
type checker struct {
	*protocol.MockAdapter
	verified *types.Message
}

func (c checker) Verify(_ context.Context, m *types.Message) error {
	if m != c.verified {
		return errors.ErrSignatureInvalid
	}
	return nil
}

// TestRouteVerifiesSAGE: a message that says which agent signed it gets to the
// handler only when the SAGE adapter has verified that, in every mode.
func TestRouteVerifiesSAGE(t *testing.T) {
	message := func(s *types.SecurityMetadata) *types.Message {
		m := types.NewMessage(types.MessageRoleUser, []types.Part{types.NewTextPart("x")})
		m.Security = s
		return m
	}
	const did = "did:sage:ethereum:bob"
	for name, c := range map[string]struct {
		security *types.SecurityMetadata
		sage     bool // needs the SAGE adapter in the modes auto and A2A
	}{
		"nothing":            {nil, false},
		"empty":              {&types.SecurityMetadata{}, false},
		"A2A":                {&types.SecurityMetadata{Mode: types.ProtocolModeA2A}, false},
		"SAGE":               {&types.SecurityMetadata{Mode: types.ProtocolModeSAGE}, true},
		"SAGE with an agent": {&types.SecurityMetadata{Mode: types.ProtocolModeSAGE, AgentDID: did}, true},
		"A2A with an agent":  {&types.SecurityMetadata{Mode: types.ProtocolModeA2A, AgentDID: did}, true},
		"signature":          {&types.SecurityMetadata{Signature: &types.SignatureData{}}, true},
	} {
		for _, mode := range []protocol.ProtocolMode{protocol.ProtocolAuto, protocol.ProtocolA2A, protocol.ProtocolSAGE} {
			for _, verified := range []bool{false, true} {
				m := message(c.security)
				sage := checker{MockAdapter: protocol.NewMockAdapter("sage")}
				if verified {
					sage.verified = m
				}
				handled := false
				r := NewRouter(mode)
				for _, a := range []protocol.ProtocolAdapter{protocol.NewMockAdapter("a2a"), sage} {
					if err := r.RegisterAdapter(a); err != nil {
						t.Fatal(err)
					}
				}
				r.SetHandler(func(context.Context, *types.Message) (*types.Message, error) { handled = true; return nil, nil })
				_, err := r.Route(context.Background(), m)
				want := verified || !c.sage && mode != protocol.ProtocolSAGE
				if handled != want || (err == nil) != want {
					t.Errorf("%s, mode %v, verified %v: handled %v, error %v", name, mode, verified, handled, err)
				}
				if !want && !stderrors.Is(err, errors.ErrSignatureInvalid) {
					t.Errorf("%s, mode %v: %v", name, mode, err)
				}
				if err := r.Verify(context.Background(), m); (err == nil) != want {
					t.Errorf("%s, mode %v, verified %v: Verify %v", name, mode, verified, err)
				}
			}
		}
	}

	t.Run("no SAGE adapter", func(t *testing.T) {
		r := NewRouter(protocol.ProtocolA2A)
		if err := r.RegisterAdapter(protocol.NewMockAdapter("a2a")); err != nil {
			t.Fatal(err)
		}
		r.SetHandler(func(context.Context, *types.Message) (*types.Message, error) {
			t.Error("the handler got the message")
			return nil, nil
		})
		if _, err := r.Route(context.Background(), message(&types.SecurityMetadata{AgentDID: did})); !stderrors.Is(err, errors.ErrSignatureInvalid) {
			t.Errorf("error %v", err)
		}
	})
}
