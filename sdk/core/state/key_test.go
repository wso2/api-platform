/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package state

import (
	"errors"
	"strings"
	"testing"
)

func TestKeyValidate(t *testing.T) {
	maxPart := strings.Repeat("a", MaxKeyBytes)

	tests := []struct {
		name    string
		key     Key
		wantErr bool
	}{
		// Rejected.
		{name: "no parts", key: NewKey(), wantErr: true},
		{name: "zero value", key: Key{}, wantErr: true},
		{name: "empty relative key", key: NewKey(""), wantErr: true},
		{name: "several empty parts", key: NewKey("", "", ""), wantErr: true},
		{name: "one byte over the maximum in one part", key: NewKey(maxPart + "a"), wantErr: true},
		{name: "one byte over the maximum across parts", key: NewKey(maxPart[:200], maxPart[:57]), wantErr: true},
		{name: "newline", key: NewKey("api-x", "line\nbreak"), wantErr: true},
		{name: "carriage return", key: NewKey("a\rb"), wantErr: true},
		{name: "NUL", key: NewKey("a\x00b"), wantErr: true},
		{name: "tab", key: NewKey("a\tb"), wantErr: true},
		{name: "DEL", key: NewKey("a\x7fb"), wantErr: true},
		{name: "C1 control", key: NewKey("a\u0085b"), wantErr: true},
		{name: "control character in a later part", key: NewKey("ok", "ok", "bad\x1b"), wantErr: true},

		// Accepted.
		{name: "single part", key: NewKey("api-x")},
		{name: "colon", key: NewKey("a:b")},
		{name: "asterisk", key: NewKey("*")},
		{name: "pipe", key: NewKey("GET|/v1/{name}:generate|example.com:8443")},
		{name: "several parts", key: NewKey("api-x", "route-1", "user:42")},
		{name: "empty part next to a non-empty one", key: NewKey("api-x", "")},
		{name: "exactly the maximum", key: NewKey(maxPart)},
		{name: "exactly the maximum across parts", key: NewKey(maxPart[:128], maxPart[:128])},
		{name: "non-ASCII text", key: NewKey("café", "日本")},
		{name: "space", key: NewKey("a b")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.key.Validate()
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidKey) {
					t.Fatalf("Validate() = %v, want an error matching ErrInvalidKey", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

// An invalid key's error message never contains the key.
func TestKeyValidateErrorOmitsKey(t *testing.T) {
	secret := "token-ABCDEF0123456789"
	for _, k := range []Key{
		NewKey(secret + "\n"),
		NewKey(secret, strings.Repeat("x", MaxKeyBytes)),
	} {
		err := k.Validate()
		if err == nil {
			t.Fatal("Validate() = nil, want an error")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error message %q contains the key", err.Error())
		}
	}
}

// NewKey copies its arguments and Parts returns a copy, so neither the caller nor a
// reader can change a key after it is built.
func TestKeyIsImmutable(t *testing.T) {
	in := []string{"a", "b"}
	k := NewKey(in...)
	in[0] = "changed"
	if got := k.Parts(); got[0] != "a" {
		t.Fatalf("NewKey kept a reference to the caller's slice: Parts()[0] = %q", got[0])
	}

	out := k.Parts()
	out[1] = "changed"
	if got := k.Parts(); got[1] != "b" {
		t.Fatalf("Parts returned the key's own slice: Parts()[1] = %q", got[1])
	}
}
