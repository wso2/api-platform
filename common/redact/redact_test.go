/*
 * Copyright (c) 2026-2027, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package redact

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedact_SingleValue(t *testing.T) {
	input := `{"apiKey": "sk-super-secret-123", "name": "test"}`
	result := Redact(input, []string{"sk-super-secret-123"})

	assert.Contains(t, result, RedactedPlaceholder)
	assert.NotContains(t, result, "sk-super-secret-123")
	assert.Contains(t, result, "test")
}

func TestRedact_MultipleValues(t *testing.T) {
	input := `{"apiKey": "sk-secret-1", "token": "Bearer eyJhbGciOiJSUzI1NiJ9"}`
	result := Redact(input, []string{"sk-secret-1", "eyJhbGciOiJSUzI1NiJ9"})

	assert.NotContains(t, result, "sk-secret-1")
	assert.NotContains(t, result, "eyJhbGciOiJSUzI1NiJ9")
	assert.Contains(t, result, "Bearer")
}

func TestRedact_MultipleOccurrences(t *testing.T) {
	input := `{"field1": "secret-val", "field2": "prefix-secret-val-suffix"}`
	result := Redact(input, []string{"secret-val"})

	assert.NotContains(t, result, "secret-val")
}

func TestRedact_NoSensitiveValues(t *testing.T) {
	input := `{"name": "test"}`
	result := Redact(input, nil)

	assert.Equal(t, input, result)
}

func TestRedact_EmptyInput(t *testing.T) {
	result := Redact("", []string{"secret"})
	assert.Equal(t, "", result)
}

func TestRedact_EmptyValueInList(t *testing.T) {
	input := `{"key": "value"}`
	result := Redact(input, []string{"", "value"})

	assert.NotContains(t, result, "value")
	assert.Contains(t, result, RedactedPlaceholder)
}

func TestRedact_NoMatch(t *testing.T) {
	input := `{"key": "value"}`
	result := Redact(input, []string{"not-present"})

	assert.Equal(t, input, result)
}

func TestRedactJSON_EscapedSecrets(t *testing.T) {
	secrets := map[string]string{
		"double quote": `sk-"quoted"-123`,
		"backslash":    `sk-back\slash`,
		"ampersand":    `sk-a&b`,
		"angle":        `sk-<tag>`,
		"mixed":        `p"a\s&s<w>d`,
	}
	for name, secret := range secrets {
		t.Run(name, func(t *testing.T) {
			out, err := json.Marshal(map[string]string{
				"apiKey": secret,
				"header": "Bearer " + secret,
				"name":   "test",
			})
			assert.NoError(t, err)
			escaped, err := json.Marshal(secret)
			assert.NoError(t, err)
			inner := string(escaped[1 : len(escaped)-1])
			assert.Contains(t, string(out), inner, "precondition: secret is present in escaped form")

			result := RedactJSON(string(out), []string{secret})

			assert.NotContains(t, result, inner)
			assert.NotContains(t, result, secret)
			assert.Contains(t, result, RedactedPlaceholder)
			assert.Contains(t, result, "test")

			var decoded map[string]string
			assert.NoError(t, json.Unmarshal([]byte(result), &decoded), "redacted output must stay valid JSON")
			assert.Equal(t, RedactedPlaceholder, decoded["apiKey"])
			assert.Equal(t, "Bearer "+RedactedPlaceholder, decoded["header"])
		})
	}
}

func TestRedactJSON_PlainSecretAndEmpty(t *testing.T) {
	input := `{"apiKey": "sk-plain-123", "name": "test"}`
	result := RedactJSON(input, []string{"", "sk-plain-123"})

	assert.NotContains(t, result, "sk-plain-123")
	assert.Contains(t, result, RedactedPlaceholder)
	assert.Equal(t, input, RedactJSON(input, nil))
}

func TestURL(t *testing.T) {
	tests := map[string]string{
		"":                                 "",
		"https://api.example.com":          "https://api.example.com",
		"http://10.0.0.1:8080/v1/orders":   "http://10.0.0.1:8080/v1/orders",
		"https://user:pw@example.com/a":    "https://example.com/a",
		"https://example.com/a?key=s3cret": "https://example.com/a?***",
		"https://example.com/a#s3cret":     "https://example.com/a",
		"user:s3cret@example.com":          "***", // parses as the scheme "user", without a host
		"/only/a/path?key=s3cret":          "***",
		"https://exa mple.com/%zz":         "***",
	}
	for raw, want := range tests {
		assert.Equal(t, want, URL(raw), raw)
	}
}
