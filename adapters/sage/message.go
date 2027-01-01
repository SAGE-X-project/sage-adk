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
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/obs"
	"github.com/sage-x-project/sage/core/wire"

	"github.com/sage-x-project/sage-adk/pkg/errors"
	"github.com/sage-x-project/sage-adk/pkg/types"
)

// A types.Message travels as the JSON payload of a WireMessage. The envelope
// repeats its ID, context, task and role, and the signature covers all of it.

var (
	errEnvelope = stderrors.New("the message does not say the same as its envelope")
	errNoObject = stderrors.New("the message is not a JSON object")
	errPanic    = stderrors.New("the message handler panicked")
)

// encodeMessage returns the payload for msg, without its security metadata.
func encodeMessage(msg *types.Message) ([]byte, error) {
	sent := *msg
	sent.Security = nil
	if err := sent.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(&sent)
}

func envelope(msg *types.Message, to did.DID, payload []byte) wire.Message {
	return wire.Message{
		ID: msg.MessageID, ContextID: value(msg.ContextID), TaskID: value(msg.TaskID),
		Recipient: to, Role: string(msg.Role), Payload: payload,
	}
}

// decodeMessage reads a payload whose signature was verified, and names the
// signer in the security metadata. A message that brings its own is refused:
// nothing but the envelope says who signed it. The errors do not go to a log,
// because they can quote the payload.
func decodeMessage(payload []byte, from wire.Provenance) (*types.Message, error) {
	// encoding/json takes null for any type and leaves the value as it is.
	if !bytes.HasPrefix(bytes.TrimLeft(payload, " \t\r\n"), []byte("{")) {
		return nil, errNoObject
	}
	var msg types.Message
	if err := json.Unmarshal(payload, &msg); err != nil {
		return nil, err
	}
	if msg.Security != nil {
		return nil, errEnvelope
	}
	if err := msg.Validate(); err != nil {
		return nil, err
	}
	msg.Security = &types.SecurityMetadata{
		Mode: types.ProtocolModeSAGE, AgentDID: from.Signer().String(), Timestamp: from.Created(),
	}
	return &msg, nil
}

func openMessage(m wire.VerifiedMessage) (*types.Message, error) {
	msg, err := decodeMessage(m.Payload(), m.Provenance())
	if err != nil {
		return nil, err
	}
	if msg.MessageID != m.ID() || value(msg.ContextID) != m.ContextID() || value(msg.TaskID) != m.TaskID() || string(msg.Role) != m.Role() {
		return nil, errEnvelope
	}
	return msg, nil
}

// openReply returns the reply in an answer, or nil if there is none.
func openReply(answer wire.VerifiedResponse) (*types.Message, error) {
	if answer.Outcome() != wire.Success {
		return nil, errors.ErrOperationFailed.WithMessage("the remote agent did not accept the message")
	}
	if len(answer.Data()) == 0 {
		return nil, nil
	}
	reply, err := decodeMessage(answer.Data(), answer.Provenance())
	if err == nil && value(reply.TaskID) != answer.TaskID() {
		err = errEnvelope
	}
	if err != nil {
		return nil, errors.ErrOperationFailed.WithMessage("the reply of the remote agent is not a message")
	}
	return reply, nil
}

// delivered is in the context of a handler and says which message a server of by
// has verified for it, and which agent signed that.
type delivered struct {
	by     *Adapter
	msg    *types.Message
	signer string
}

type deliveredKey struct{}

// deliver hands the verified messages to h, which gets timeout for each. The peer
// learns whether h took the message, and nothing of an error. The log does not
// get the error either, since it can quote the message; h logs what the host
// needs to know.
func (a *Adapter) deliver(h MessageHandlerFunc, timeout time.Duration) wire.Handler {
	return func(ctx context.Context, m wire.VerifiedMessage) (wire.Response, error) {
		msg, err := openMessage(m)
		if err != nil {
			a.report(ctx, m, "the payload is not the message of its envelope")
			return wire.Response{Outcome: wire.Failure}, nil
		}
		handling, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		handling = context.WithValue(handling, deliveredKey{}, delivered{by: a, msg: msg, signer: msg.Security.AgentDID})
		reply, where, err := call(handling, h, msg)
		switch {
		case stderrors.Is(err, errPanic):
			a.report(ctx, m, "the message handler panicked at "+where)
			return wire.Response{Outcome: wire.InternalError}, nil
		case err != nil && handling.Err() != nil:
			a.report(ctx, m, "the message handler failed after its time was over or the peer was gone")
			return wire.Response{Outcome: wire.InternalError}, nil
		case err != nil:
			a.report(ctx, m, "the message handler failed")
			return wire.Response{Outcome: wire.InternalError}, nil
		case reply == nil:
			return wire.Response{Outcome: wire.Success}, nil
		}
		data, err := encodeMessage(reply)
		if err != nil {
			a.report(ctx, m, "the message handler returned an invalid reply")
			return wire.Response{Outcome: wire.InternalError}, nil
		}
		return wire.Response{Outcome: wire.Success, TaskID: value(reply.TaskID), Data: data}, nil
	}
}

// call runs h. net/http would print the value of a panic, which can quote the
// message, so call ends the panic and returns only where it was.
func call(ctx context.Context, h MessageHandlerFunc, msg *types.Message) (reply *types.Message, where string, err error) {
	defer func() {
		switch v := recover(); v {
		case nil:
		case http.ErrAbortHandler: // ends the connection without an answer
			panic(v)
		default:
			reply, where, err = nil, panicked(), errPanic
		}
	}()
	reply, err = h(ctx, msg)
	return reply, "", err
}

// panicked returns the function and the line that panicked, for a deferred
// function that recovered.
func panicked() string {
	callers := make([]uintptr, 32)
	frames := runtime.CallersFrames(callers[:runtime.Callers(1, callers)])
	for inPanic := false; ; {
		f, more := frames.Next()
		switch {
		case strings.HasPrefix(f.Function, "runtime."):
			inPanic = true
		case inPanic:
			return fmt.Sprintf("%s:%d", f.Function, f.Line)
		}
		if !more {
			return "an unknown place"
		}
	}
}

func (a *Adapter) report(ctx context.Context, m wire.VerifiedMessage, detail string) {
	a.agent.Settings.Trace(ctx, obs.Event{
		Outcome: obs.OutcomeDiagnostic, Stage: obs.StageDeliver,
		Subject: obs.Unverified(m.Provenance().Signer().String()), MessageID: obs.Unverified(m.ID()), Detail: obs.Known(detail),
	})
}

func value(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
