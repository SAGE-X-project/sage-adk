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

package types

import (
	"encoding/json"
	"testing"
)

// TestUnmarshalNull: null, or a value that is no object, in the place of a
// message or one of its parts must not panic, and must not give a valid value.
func TestUnmarshalNull(t *testing.T) {
	type validated interface{ Validate() error }
	for name, v := range map[string]func() validated{
		"Message":  func() validated { return new(Message) },
		"Artifact": func() validated { return new(Artifact) },
		"FilePart": func() validated { return new(FilePart) },
		"TextPart": func() validated { return new(TextPart) },
		"DataPart": func() validated { return new(DataPart) },
	} {
		for _, data := range []string{"null", " null ", "[]", "1", `"x"`, "{}", `{"parts":null}`, `{"parts":[null]}`, `{"parts":[{}]}`, `{"kind":"file","file":null}`} {
			into := v()
			if err := json.Unmarshal([]byte(data), into); err == nil && into.Validate() == nil {
				t.Errorf("%s from %s is valid", name, data)
			}
		}
	}
	// Inside another value.
	var task Task
	if err := json.Unmarshal([]byte(`{"history":[null],"artifacts":[null]}`), &task); err != nil {
		t.Fatal(err)
	}
	if task.History[0].Validate() == nil || task.Artifacts[0].Validate() == nil {
		t.Error("null is a valid message or artifact")
	}
}

func TestValidateNilPart(t *testing.T) {
	m := NewMessage(MessageRoleUser, []Part{nil})
	if m.Validate() == nil {
		t.Error("a message with a nil part is valid")
	}
	a := Artifact{ArtifactID: "a", Parts: []Part{nil}}
	if a.Validate() == nil {
		t.Error("an artifact with a nil part is valid")
	}
}
