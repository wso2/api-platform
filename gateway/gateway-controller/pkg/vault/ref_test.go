/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package vault

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRef_LocalHandles(t *testing.T) {
	// Every handle the management API accepts today must stay a local handle.
	for _, h := range []string{
		"openai-key",
		"platform-5f1c2e-3",
		"my.secret_v2",
		"kv:not-a-ref", // no "//", so still a plain handle
		"weird#name?x=1",
	} {
		ref, err := ParseRef(h)
		require.NoError(t, err, h)
		assert.False(t, ref.IsExternal(), h)
		assert.Equal(t, h, ref.Handle)
		assert.Equal(t, h, ref.String())
	}
}

func TestParseRef_EmptyHandle(t *testing.T) {
	_, err := ParseRef("  ")
	assert.Error(t, err)
}

func TestParseRef_External(t *testing.T) {
	tests := []struct {
		in   string
		want Ref
	}{
		{
			in:   "kv://shared-vault/gateways/gw1/openai#api_key",
			want: Ref{Resolver: "shared-vault", Identifier: "gateways/gw1/openai", Field: "api_key"},
		},
		{
			in:   "kv://customer/llm/openai",
			want: Ref{Resolver: "customer", Identifier: "llm/openai"},
		},
		{
			in:   "kv://shared-vault/creds/c1?version=3#token",
			want: Ref{Resolver: "shared-vault", Identifier: "creds/c1", Field: "token", Version: "3"},
		},
		{
			in:   "kv://r1/a?version=12",
			want: Ref{Resolver: "r1", Identifier: "a", Version: "12"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			ref, err := ParseRef(tt.in)
			require.NoError(t, err)
			assert.Equal(t, tt.want, ref)
			assert.True(t, ref.IsExternal())
			assert.True(t, IsExternalRef(tt.in))

			// The canonical form parses back to the same reference.
			again, err := ParseRef(ref.String())
			require.NoError(t, err)
			assert.Equal(t, ref, again)
		})
	}
}

func TestParseRef_ExternalInvalid(t *testing.T) {
	for _, in := range []string{
		"kv://",
		"kv://resolver",
		"kv://resolver/",
		"kv:///path",
		"kv://Upper/path",
		"kv://bad_name/path",
		"kv://r/a//b",
		"kv://r/../sys/seal",
		"kv://r/a/./b",
		"kv://r/a%2f..",
		"kv://r/a\\b",
		"kv://r/a#",
		"kv://r/a#f/x",
		"kv://r/a?version=0",
		"kv://r/a?version=-1",
		"kv://r/a?version=abc",
		"kv://r/a?ver=1",
		"kv://r/a?version=1&x=2",
		"kv://r/a\nb",
	} {
		t.Run(in, func(t *testing.T) {
			_, err := ParseRef(in)
			assert.Error(t, err)
		})
	}
}

func TestValidResolverName(t *testing.T) {
	assert.True(t, ValidResolverName("shared-vault"))
	assert.True(t, ValidResolverName("a"))
	assert.False(t, ValidResolverName(""))
	assert.False(t, ValidResolverName("-a"))
	assert.False(t, ValidResolverName("a-"))
	assert.False(t, ValidResolverName("A"))
	assert.False(t, ValidResolverName("a.b"))
}

func TestParseRef_ProviderNeutral(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  Ref
	}{
		{"vault://azure/azure-secret?version=0a9c1f", Ref{Resolver: "azure", Identifier: "azure-secret", Version: "0a9c1f"}},
		{"vault://production/arn:aws:secretsmanager:us-east-1:123456789012:secret:app/openai?field=api-key&version=abc-123", Ref{
			Resolver: "production", Identifier: "arn:aws:secretsmanager:us-east-1:123456789012:secret:app/openai", Field: "api-key", Version: "abc-123",
		}},
		{"vault://openbao/team%20one/openai?field=api%2Bkey", Ref{Resolver: "openbao", Identifier: "team one/openai", Field: "api+key"}},
		{"vault://openbao/team/openai", Ref{Resolver: "openbao", Identifier: "team/openai"}},
	} {
		t.Run(tc.input, func(t *testing.T) {
			assert.True(t, IsExternalRef(tc.input))
			ref, err := ParseRef(tc.input)
			require.NoError(t, err)
			assert.Equal(t, tc.want, ref)
			assert.Equal(t, tc.input, ref.String())
		})
	}
}

func TestParseRef_ProviderNeutralInvalid(t *testing.T) {
	for _, ref := range []string{
		"vault://",
		"vault://a/",
		"vault://a/a%",
		"vault://a/a%00",
		"vault://a/a#field",
		"vault://a/a?field=",
		"vault://a/a?version=",
		"vault://a/a?field=one&field=two",
		"vault://a/a?version=1&version=2",
		"vault://a/a?stage=AWSCURRENT",
	} {
		t.Run(ref, func(t *testing.T) {
			assert.True(t, IsExternalRef(ref))
			_, err := ParseRef(ref)
			assert.Error(t, err)
		})
	}
}
