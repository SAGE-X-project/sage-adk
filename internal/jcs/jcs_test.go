// SPDX-License-Identifier: LGPL-3.0-or-later

package jcs

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestCanonicalize(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"whitespace":    {" { \"b\" : [ 1 , true , null ] , \"a\" : \"x\" } ", `{"a":"x","b":[1,true,null]}`},
		"utf16 order":   {`{"\ufb33":1,"\ud83d\ude00":2,"\u20ac":3,"a":4,"\r":5}`, "{\"\\r\":5,\"a\":4,\"\u20ac\":3,\"\U0001F600\":2,\"\ufb33\":1}"},
		"name prefix":   {`{"\u00e9a":1,"\u00e9":2}`, "{\"\u00e9\":2,\"\u00e9a\":1}"},
		"escapes":       {`"\u0008\f\n\r\t\"\\\u0001\u007f<&>\/"`, "\"\\b\\f\\n\\r\\t\\\"\\\\\\u0001\u007f<&>/\""},
		"minus zero":    {`-0`, `0`},
		"negative":      {`-1.5`, `-1.5`},
		"integer":       {`1e20`, `100000000000000000000`},
		"exponent":      {`1e21`, `1e+21`},
		"small":         {`0.000001`, `0.000001`},
		"smaller":       {`0.00000012`, `1.2e-7`},
		"max":           {`1.7976931348623157e308`, `1.7976931348623157e+308`},
		"double":        {`9007199254740993`, `9007199254740992`},
		"equal by case": {`{"a":1,"A":2}`, `{"A":2,"a":1}`},
		"deep":          {strings.Repeat("[", 60) + strings.Repeat("]", 60), strings.Repeat("[", 60) + strings.Repeat("]", 60)},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Canonicalize([]byte(c.in))
			if err != nil || string(got) != c.want {
				t.Fatalf("got %s, %v; want %s", got, err, c.want)
			}
			again, err := Canonicalize(got)
			if err != nil || string(again) != c.want {
				t.Fatalf("not stable: %s, %v", again, err)
			}
		})
	}
}

func TestCanonicalizeRejects(t *testing.T) {
	for name, in := range map[string]string{
		"empty": "", "cut off": `{"a":`, "trailing": `{"a":1} x`, "not UTF-8": "\"\xff\"", "too large": "1e400",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := Canonicalize([]byte(in)); err == nil {
				t.Fatalf("accepted as %s", got)
			}
		})
	}
}

func TestMarshal(t *testing.T) {
	got, err := Marshal(map[string]any{"b": "<a&b>", "a": []any{1.0, json.Number("2"), "x"}, "c": struct {
		Z int  `json:"z"`
		Y bool `json:"y"`
	}{Z: 3, Y: true}})
	if want := `{"a":[1,2,"x"],"b":"<a&b>","c":{"y":true,"z":3}}`; err != nil || string(got) != want {
		t.Fatalf("got %s, %v; want %s", got, err, want)
	}
	for name, v := range map[string]any{"function": func() {}, "NaN": math.NaN()} {
		if got, err := Marshal(v); err == nil {
			t.Errorf("%s accepted as %s", name, got)
		}
	}
}
