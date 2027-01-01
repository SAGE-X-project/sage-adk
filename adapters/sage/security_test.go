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
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sage-x-project/sage/core"
	"github.com/sage-x-project/sage/core/did"
	"github.com/sage-x-project/sage/core/httpwire"
	"github.com/sage-x-project/sage/core/wire"

	"github.com/sage-x-project/sage-adk/pkg/types"
)

// These two messages were signed by sage-adk fc427e9 with the key that the
// registry lists for alice, and verify there: the first has the signature over
// the BLAKE3 hash of its JSON, the second the "Message" format of the SAGE core.
const (
	legacyADK = `{"messageId":"legacy-1","role":"user","parts":[{"kind":"text","text":"old format"}],"kind":"message","security":{"mode":"sage","agentDid":"did:sage:ethereum:alice","nonce":"bGVnYWN5LW5vbmNlLTE","timestamp":"2027-01-01T09:02:00Z","sequence":0,"signature":{"algorithm":"EdDSA","keyId":"did:sage:ethereum:alice#key-1","signature":"CKAWN2gFDmjra70/eWXx9guOQ+NctcFa/gX4jeQ3O64v7tG+y49I6HdHdyqtqiXjDWMqc1DH5/s2yKWCVEKOBg==","signedFields":["message_id","role","parts","timestamp","nonce"]}}}`

	legacyMessage = `{"agent_did":"did:sage:ethereum:alice","message_id":"legacy-2","timestamp":"2027-01-01T09:02:00Z","nonce":"bGVnYWN5LW5vbmNlLTI","headers":{},"body":"b2xkIGZvcm1hdA==","algorithm":"EdDSA","key_id":"did:sage:ethereum:alice#key-1","signature":"u9Ep7y5JXPBGQotQjYZQUKtj8YnrpPyAQg5fdTBtXcxlzRjHqnCe0H/9S/nvIClWT4XuOJ4byCJms57xyd8IBQ==","signed_fields":["agent_did","message_id","timestamp","nonce","body"]}`
)

// TestOldFormatsRefused: a signature in another format than RFC 9421 is never
// accepted in place of one (E03-19), wherever it is put.
func TestOldFormatsRefused(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	var box inbox
	origin := serve(t, to, box.handle, nil)

	for name, old := range map[string]string{"adk": legacyADK, "core Message": legacyMessage} {
		t.Run(name+" over HTTP", func(t *testing.T) {
			resp, body := post(t, origin+"/messages", old)
			if resp.StatusCode != http.StatusOK || body != wire.FailureBody || resp.Header.Get("Signature") != "" {
				t.Errorf("answer %d %s", resp.StatusCode, body)
			}
			if resp, _ := post(t, origin+"/sage/message", old); resp.StatusCode != http.StatusNotFound {
				t.Errorf("the old path answers %d", resp.StatusCode)
			}
		})
		t.Run(name+" as the payload of a new envelope", func(t *testing.T) {
			id := "legacy-1"
			if name != "adk" {
				id = "legacy-2"
			}
			answer, err := peer(t, from, bob, origin).client.Send(context.Background(), origin, wire.Message{ID: id, Recipient: mustDID(t, bob), Role: "user", Payload: []byte(old)})
			if err != nil || answer.Outcome() != wire.Failure {
				t.Errorf("outcome %v, %v", answer.Outcome(), err)
			}
		})
	}
	t.Run("Verify", func(t *testing.T) {
		var m types.Message
		if err := json.Unmarshal([]byte(legacyADK), &m); err != nil {
			t.Fatal(err)
		}
		if err := to.Verify(context.Background(), &m); err == nil {
			t.Error("accepted")
		}
	})
	if got := box.messages(); len(got) != 0 {
		t.Errorf("the handler got %d messages", len(got))
	}
}

func post(t *testing.T, url, body string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b)
}

// change returns a middleman that replaces the request.
func change(f func(r *http.Request, body []byte) (*http.Request, []byte)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "unreadable", http.StatusBadRequest)
				return
			}
			changed, body := f(r.Clone(r.Context()), body)
			changed.Body = io.NopCloser(bytes.NewReader(body))
			changed.ContentLength = int64(len(body))
			next.ServeHTTP(w, changed)
		})
	}
}

// member replaces one member of a JSON object and leaves the order as it is.
func member(t *testing.T, body []byte, name string, f func(string) string) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Error(err)
		return body
	}
	old, ok := m[name].(string)
	if !ok {
		t.Errorf("the envelope has no %s", name)
		return body
	}
	m[name] = f(old)
	out, err := json.Marshal(m)
	if err != nil {
		t.Error(err)
	}
	return out
}

func digest(body []byte) string {
	sum := sha256.Sum256(body)
	return "sha-256=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":"
}

// TestTamperingRefused changes every part that a signature covers on its way to
// the server. The digest of a changed body is corrected, as an attacker would.
func TestTamperingRefused(t *testing.T) {
	flip := func(s string) string {
		if s[0] == 'A' {
			return "B" + s[1:]
		}
		return "A" + s[1:]
	}
	type edit = func(*http.Request, []byte) (*http.Request, []byte)
	envelope := func(name string, f func(string) string) edit {
		return func(r *http.Request, body []byte) (*http.Request, []byte) {
			body = member(t, body, name, f)
			r.Header.Set("Content-Digest", digest(body))
			return r, body
		}
	}
	header := func(name string, f func(string) string) edit {
		return func(r *http.Request, body []byte) (*http.Request, []byte) {
			if r.Header.Get(name) == "" {
				t.Errorf("the request has no %s", name)
				return r, body
			}
			r.Header.Set(name, f(r.Header.Get(name)))
			return r, body
		}
	}
	without := func(name string) edit {
		return func(r *http.Request, body []byte) (*http.Request, []byte) { r.Header.Del(name); return r, body }
	}
	constant := func(v string) func(string) string { return func(string) string { return v } }
	cases := map[string]edit{
		"payload": envelope("payload", constant(base64.StdEncoding.EncodeToString(
			[]byte(`{"messageId":"m-1","contextId":"c-1","taskId":"t-1","role":"user","kind":"message","parts":[{"kind":"text","text":"evil"}]}`)))),
		"id":        envelope("id", constant("m-2")),
		"context":   envelope("context_id", constant("c-2")),
		"task":      envelope("task_id", constant("t-2")),
		"role":      envelope("role", constant("agent")),
		"recipient": envelope("recipient", constant(alice)),
		"sender":    envelope("did", constant(bob)),
		"created": envelope("created", func(s string) string {
			at, err := time.Parse(time.RFC3339, s)
			if err != nil {
				t.Error(err)
			}
			return at.Add(time.Second).Format(time.RFC3339)
		}),
		"nonce":         envelope("nonce", flip),
		"signature":     envelope("signature", flip),
		"digest":        header("Content-Digest", func(s string) string { return digest([]byte(s)) }),
		"signer header": header("X-Sage-Did", constant(bob)),
		"HTTP signature": header("Signature", func(s string) string {
			label, value, _ := strings.Cut(s, "=:")
			return label + "=:" + flip(value)
		}),
		"HTTP parameters": header("Signature-Input", func(s string) string { return strings.Replace(s, `nonce="`, `nonce="A`, 1) }),
		"no HTTP signature": func(r *http.Request, body []byte) (*http.Request, []byte) {
			r.Header.Del("Signature")
			r.Header.Del("Signature-Input")
			return r, body
		},
		"no digest":        without("Content-Digest"),
		"no signer header": without("X-Sage-Did"),
		"method":           func(r *http.Request, body []byte) (*http.Request, []byte) { r.Method = http.MethodPut; return r, body },
		"unsigned envelope": func(r *http.Request, body []byte) (*http.Request, []byte) {
			var m map[string]any
			if err := json.Unmarshal(body, &m); err != nil {
				t.Error(err)
			}
			delete(m, "signature")
			body, err := json.Marshal(m)
			if err != nil {
				t.Error(err)
			}
			r.Header.Set("Content-Digest", digest(body))
			return r, body
		},
	}
	cases["nothing"] = func(r *http.Request, body []byte) (*http.Request, []byte) { return r, body }
	w := newWorld(t)
	from, _ := w.pair(t)
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			to := w.adapterFor(t, bob, testSigner(t, "bob"))
			w.clock.Advance(2 * time.Minute)
			var box inbox
			toBob := peer(t, from, bob, serve(t, to, box.handle, change(f)))
			m := text("pay 10")
			m.MessageID = "m-1"
			m.ContextID, m.TaskID = ptr("c-1"), ptr("t-1")
			err := toBob.SendMessage(context.Background(), m)
			if name == "nothing" {
				if err != nil || len(box.messages()) != 1 {
					t.Fatalf("the unchanged message fails: %v", err)
				}
				return
			}
			if !stderrors.Is(err, core.ErrAuthentication) {
				t.Errorf("error %v", err)
			}
			if n := len(box.messages()); n != 0 {
				t.Errorf("the handler got %d messages", n)
			}
		})
	}
}

func ptr(s string) *string { return &s }

// record is a middleman that keeps the request and the answer it saw last.
type record struct {
	server  http.Handler
	request *http.Request
	body    []byte
	answer  *httptest.ResponseRecorder
}

func (c *record) wrap(next http.Handler) http.Handler {
	c.server = next
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "unreadable", http.StatusBadRequest)
			return
		}
		c.request, c.body = r.Clone(context.WithoutCancel(r.Context())), body
		c.answer = c.send(next)
		copyAnswer(w, c.answer, c.answer.Body.Bytes())
	})
}

func (c *record) send(to http.Handler) *httptest.ResponseRecorder {
	r := c.request.Clone(c.request.Context())
	r.Body = io.NopCloser(bytes.NewReader(c.body))
	w := httptest.NewRecorder()
	to.ServeHTTP(w, r)
	return w
}

func copyAnswer(w http.ResponseWriter, from *httptest.ResponseRecorder, body []byte) {
	for k, v := range from.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(from.Code)
	_, _ = w.Write(body)
}

func TestReplayRefused(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	var box inbox
	var seen record
	origin := serve(t, to, box.handle, seen.wrap)
	if err := peer(t, from, bob, origin).SendMessage(context.Background(), text("once")); err != nil {
		t.Fatal(err)
	}
	// Another server of the same agent at the same address must know it too.
	second, err := NewNetworkServer(to, ServerConfig{Origin: origin, Plaintext: httpwire.PlaintextLoopback}, box.handle)
	if err != nil {
		t.Fatal(err)
	}
	for _, wait := range []time.Duration{0, 4 * time.Minute, 10 * time.Minute} {
		w.clock.Advance(wait)
		for name, h := range map[string]http.Handler{"same": seen.server, "second": second.httpServer.Handler} {
			if got := seen.send(h); got.Body.String() != wire.FailureBody {
				t.Errorf("%s server after %v: %s", name, wait, got.Body)
			}
		}
	}
	if n := len(box.messages()); n != 1 {
		t.Errorf("the handler got the message %d times", n)
	}
}

func TestReplayRefusedAfterRestart(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	var box inbox
	var seen record
	origin := serve(t, to, box.handle, seen.wrap)
	if err := peer(t, from, bob, origin).SendMessage(context.Background(), text("once")); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewNetworkServer(w.adapterFor(t, bob, testSigner(t, "bob")),
		ServerConfig{Origin: origin, Plaintext: httpwire.PlaintextLoopback}, box.handle)
	if err != nil {
		t.Fatal(err)
	}
	if got := seen.send(restarted.httpServer.Handler); got.Body.String() != wire.FailureBody {
		t.Errorf("answer %s", got.Body)
	}
	if n := len(box.messages()); n != 1 {
		t.Errorf("the handler got the message %d times", n)
	}
}

// TestForgedAnswerRefused: the sender acts only on an answer that the peer
// signed for this request.
func TestForgedAnswerRefused(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	box := inbox{reply: func(m *types.Message) (*types.Message, error) { return text("re: " + m.MessageID), nil }}
	var earlier record
	if _, err := peer(t, from, bob, serve(t, to, box.handle, earlier.wrap)).Request(context.Background(), text("first")); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func(http.ResponseWriter, *httptest.ResponseRecorder){
		"answer to an earlier message": func(w http.ResponseWriter, _ *httptest.ResponseRecorder) {
			copyAnswer(w, earlier.answer, earlier.answer.Body.Bytes())
		},
		"no signature": func(w http.ResponseWriter, a *httptest.ResponseRecorder) {
			a.Header().Del("Signature")
			a.Header().Del("Signature-Input")
			copyAnswer(w, a, a.Body.Bytes())
		},
		"other data": func(w http.ResponseWriter, a *httptest.ResponseRecorder) {
			body := member(t, a.Body.Bytes(), "data", func(string) string { return base64.StdEncoding.EncodeToString([]byte(`{}`)) })
			a.Header().Set("Content-Digest", digest(body))
			a.Header().Del("Content-Length")
			copyAnswer(w, a, body)
		},
		"unsigned success": func(w http.ResponseWriter, _ *httptest.ResponseRecorder) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"success":true}`)
		},
		"refusal": func(w http.ResponseWriter, _ *httptest.ResponseRecorder) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, wire.FailureBody)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var c record
			toBob := peer(t, from, bob, serve(t, to, box.handle, func(next http.Handler) http.Handler {
				inner := c.wrap(next)
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					inner.ServeHTTP(httptest.NewRecorder(), r)
					f(w, c.answer)
				})
			}))
			reply, err := toBob.Request(context.Background(), text("second"))
			if reply != nil || !stderrors.Is(err, core.ErrAuthentication) {
				t.Errorf("reply %v, error %v", reply, err)
			}
		})
	}
}

// TestPayloadMustAgree: the message in the payload repeats what the envelope
// says. A message that says something else there is not delivered.
func TestPayloadMustAgree(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	var box inbox
	origin := serve(t, to, box.handle, nil)
	good := `{"messageId":"m-1","contextId":"c-1","taskId":"t-1","role":"user","kind":"message","parts":[{"kind":"text","text":"x"}]}`
	replace := func(old, new string) string {
		if !strings.Contains(good, old) {
			t.Fatalf("%s is not in the message", old)
		}
		return strings.Replace(good, old, new, 1)
	}
	for name, payload := range map[string]string{
		"other id":        replace("m-1", "m-2"),
		"other context":   replace("c-1", "c-2"),
		"no context":      replace(`"contextId":"c-1",`, ""),
		"other task":      replace("t-1", "t-2"),
		"other role":      replace(`"user"`, `"agent"`),
		"own security":    replace(`{"messageId"`, `{"security":{"mode":"sage","agentDid":"did:sage:ethereum:carol"},"messageId"`),
		"folded security": replace(`{"messageId"`, `{"SECURITY":{"mode":"sage","agentDid":"did:sage:ethereum:carol"},"messageId"`),
		"no parts":        replace(`{"kind":"text","text":"x"}`, ""),
		"no JSON":         "hello",
		"trailing data":   good + "{}",
		"empty":           "",
		"null":            "null",
		"null in spaces":  " null\n",
		"array":           "[" + good + "]",
		"null part":       replace(`{"kind":"text","text":"x"}`, "null"),
		"null file":       replace(`{"kind":"text","text":"x"}`, `{"kind":"file","file":null}`),
	} {
		t.Run(name, func(t *testing.T) {
			before := len(box.messages())
			answer, err := peer(t, from, bob, origin).client.Send(context.Background(), origin, wire.Message{
				ID: "m-1", ContextID: "c-1", TaskID: "t-1", Role: "user", Recipient: mustDID(t, bob), Payload: []byte(payload)})
			if err != nil || answer.Outcome() != wire.Failure || len(answer.Data()) != 0 {
				t.Errorf("outcome %v, data %q, error %v", answer.Outcome(), answer.Data(), err)
			}
			if len(box.messages()) != before {
				t.Error("the handler got it")
			}
		})
	}
	answer, err := peer(t, from, bob, origin).client.Send(context.Background(), origin, wire.Message{
		ID: "m-1", ContextID: "c-1", TaskID: "t-1", Role: "user", Recipient: mustDID(t, bob), Payload: []byte(good)})
	if err != nil || answer.Outcome() != wire.Success || len(box.messages()) != 1 {
		t.Errorf("the unchanged message: outcome %v, error %v", answer.Outcome(), err)
	}
}

func TestPayloadMustBeAnObject(t *testing.T) {
	for _, payload := range []string{"", "null", "\t null", "[]", "1", `"{}"`} {
		if _, err := decodeMessage([]byte(payload), wire.Provenance{}); !stderrors.Is(err, errNoObject) {
			t.Errorf("payload %q: %v", payload, err)
		}
	}
}

// TestReplyMustBeAMessage: the answer is signed by the right agent, but what it
// carries is not a reply that the caller may act on.
func TestReplyMustBeAMessage(t *testing.T) {
	w := newWorld(t)
	from, to := w.pair(t)
	var answer wire.Response
	good := `{"messageId":"r-1","taskId":"t-1","role":"agent","kind":"message","parts":[{"kind":"text","text":"x"}]}`
	toBob := peer(t, from, bob, serve(t, to, (&inbox{}).handle, func(http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			s, err := httpwire.NewServer(to.agent, httpwire.ServerOptions{
				Origin: "http://" + r.Host, Plaintext: httpwire.PlaintextLoopback,
				Handler: func(context.Context, wire.VerifiedMessage) (wire.Response, error) { return answer, nil },
			})
			if err != nil {
				t.Error(err)
				return
			}
			s.ServeHTTP(rw, r)
		})
	}))
	answer = wire.Response{Outcome: wire.Success, TaskID: "t-1", Data: []byte(good)}
	if reply, err := toBob.Request(context.Background(), text("x")); err != nil || reply.MessageID != "r-1" || reply.Security.AgentDID != bob {
		t.Fatalf("the good reply: %v, %v", reply, err)
	}
	for name, a := range map[string]wire.Response{
		"failure":        {Outcome: wire.Failure, TaskID: "t-1", Data: []byte(good)},
		"internal error": {Outcome: wire.InternalError},
		"other task":     {Outcome: wire.Success, TaskID: "t-2", Data: []byte(good)},
		"no task":        {Outcome: wire.Success, Data: []byte(good)},
		"no message":     {Outcome: wire.Success, Data: []byte("yes")},
		"null":           {Outcome: wire.Success, Data: []byte("null")},
		"null part":      {Outcome: wire.Success, TaskID: "t-1", Data: []byte(strings.Replace(good, `{"kind":"text","text":"x"}`, "null", 1))},
		"own security":   {Outcome: wire.Success, TaskID: "t-1", Data: []byte(strings.Replace(good, "{", `{"security":{"mode":"sage","agentDid":"did:sage:ethereum:carol"},`, 1))},
		"no parts":       {Outcome: wire.Success, TaskID: "t-1", Data: []byte(strings.Replace(good, `{"kind":"text","text":"x"}`, "", 1))},
	} {
		answer = a
		if reply, err := toBob.Request(context.Background(), text("x")); err == nil || reply != nil {
			t.Errorf("%s: reply %v, error %v", name, reply, err)
		}
	}
}

func mustDID(t *testing.T, s string) did.DID {
	t.Helper()
	d, err := did.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
