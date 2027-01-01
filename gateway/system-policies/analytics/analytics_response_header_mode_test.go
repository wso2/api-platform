/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package analytics

import (
	"context"
	"reflect"
	"testing"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

func TestAnalyticsPolicy_CanSkipResponseHeaders(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]interface{}
		want   bool
	}{
		{
			name: "RestApi with response capture disabled",
			params: map[string]interface{}{
				"api_kind":         "RestApi",
				"response_headers": false,
				"response_body":    false,
			},
			want: true,
		},
		{
			name: "RestApi with response_headers enabled",
			params: map[string]interface{}{
				"api_kind":         "RestApi",
				"response_headers": true,
				"response_body":    false,
			},
			want: false,
		},
		{
			name: "RestApi with response_body enabled",
			params: map[string]interface{}{
				"api_kind":         "RestApi",
				"response_headers": false,
				"response_body":    true,
			},
			want: false,
		},
		{
			name: "RestApi missing response_headers",
			params: map[string]interface{}{
				"api_kind":      "RestApi",
				"response_body": false,
			},
			want: false,
		},
		{
			name: "RestApi missing response_body",
			params: map[string]interface{}{
				"api_kind":         "RestApi",
				"response_headers": false,
			},
			want: false,
		},
		{
			name: "missing api_kind",
			params: map[string]interface{}{
				"response_headers": false,
				"response_body":    false,
			},
			want: false,
		},
		{
			name:   "nil params",
			params: nil,
			want:   false,
		},
	}

	for _, kind := range []string{"Mcp", "LlmProvider", "LlmProxy", "Agent", "GraphQLApi"} {
		tests = append(tests, struct {
			name   string
			params map[string]interface{}
			want   bool
		}{
			name: kind + " never skips",
			params: map[string]interface{}{
				"api_kind":         kind,
				"response_headers": false,
				"response_body":    false,
			},
			want: false,
		})
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := GetPolicy(policy.PolicyMetadata{}, tc.params)
			if err != nil {
				t.Fatalf("GetPolicy returned error: %v", err)
			}
			ap := p.(*AnalyticsPolicy)
			if got := ap.CanSkipResponseHeaders(); got != tc.want {
				t.Errorf("CanSkipResponseHeaders() = %v, want %v", got, tc.want)
			}
			// Mode().ResponseHeaderMode must remain HeaderModeProcess so mixed chains
			// still execute OnResponseHeaders normally.
			if got := ap.Mode().ResponseHeaderMode; got != policy.HeaderModeProcess {
				t.Errorf("Mode().ResponseHeaderMode = %v, want %v", got, policy.HeaderModeProcess)
			}
		})
	}

	t.Run("zero value fails closed", func(t *testing.T) {
		if (&AnalyticsPolicy{}).CanSkipResponseHeaders() {
			t.Error("zero-value AnalyticsPolicy must return false from CanSkipResponseHeaders()")
		}
	})
}

func TestAnalyticsPolicy_CollectPostRequestAnalytics_ParityWithOnResponseHeaders(t *testing.T) {
	p, err := GetPolicy(policy.PolicyMetadata{}, map[string]interface{}{
		"api_kind":         "RestApi",
		"response_headers": false,
		"response_body":    false,
		"request_body":     false,
	})
	if err != nil {
		t.Fatalf("GetPolicy returned error: %v", err)
	}
	ap := p.(*AnalyticsPolicy)

	shared := &policy.SharedContext{
		APIKind: policy.APIKindRestApi,
		AuthContext: &policy.AuthContext{
			Authenticated: true,
			Authorized:    true,
			Subject:       "alice",
			AuthType:      "jwt",
			Issuer:        "https://idp.example.com",
		},
		Metadata: map[string]interface{}{
			"tenant":                         "acme",
			analyticsStreamAccKey:            []byte("internal-should-be-filtered"),
			BillingCustomerIDMetadataKey:     "cus_1",
			BillingSubscriptionIDMetadataKey: "sub_1",
			SubscriptionStatusMetadataKey:    "active",
			SubscriptionPlanNameMetadataKey:  "gold",
			modelProviderTemplateKey:         "openai",
			modelHandleKey:                   "gpt-4o",
		},
	}

	gotPost := ap.CollectPostRequestAnalytics(shared)
	respAction := ap.OnResponseHeaders(context.Background(), &policy.ResponseHeaderContext{
		SharedContext: shared,
	}, map[string]interface{}{"response_headers": false})
	mods, ok := respAction.(policy.DownstreamResponseHeaderModifications)
	if !ok {
		t.Fatalf("expected DownstreamResponseHeaderModifications, got %T", respAction)
	}

	if !reflect.DeepEqual(gotPost, mods.AnalyticsMetadata) {
		t.Errorf("CollectPostRequestAnalytics mismatch:\n got: %#v\nwant: %#v", gotPost, mods.AnalyticsMetadata)
	}
}

func TestAnalyticsPolicy_CollectPostRequestAnalytics_EmptyZeroAllocs(t *testing.T) {
	ap := &AnalyticsPolicy{responseHeaderOptional: true}
	shared := &policy.SharedContext{APIKind: policy.APIKindRestApi}

	allocs := testing.AllocsPerRun(100, func() {
		if ap.CollectPostRequestAnalytics(shared) != nil {
			t.Fatal("expected nil for empty SharedContext")
		}
	})
	if allocs != 0 {
		t.Errorf("expected 0 allocs for empty SharedContext, got %v", allocs)
	}
	if ap.CollectPostRequestAnalytics(nil) != nil {
		t.Error("expected nil for nil SharedContext")
	}
}
