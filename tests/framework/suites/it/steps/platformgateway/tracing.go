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

package platformgateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

// policyEngineRootSpan is the span the policy engine starts for each request.
const policyEngineRootSpan = "external_processing.process"

// receivedSpan is a span as the testbench OTLP receiver returns it.
type receivedSpan struct {
	Name       string            `json:"name"`
	Attributes map[string]string `json:"attributes"`
}

func (g *Gateway) registerTracingSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the policy engine span for API "([^"]*)" should have attributes:$`, g.policyEngineSpanHasAttributes)
	sc.Step(`^the policy engine span for API "([^"]*)" should not have attributes:$`, g.policyEngineSpanLacksAttributes)
}

// policyEngineSpan waits for the block's policy engine root span whose api_name is apiName.
func (g *Gateway) policyEngineSpan(ctx context.Context, apiName string) (*receivedSpan, error) {
	resolved, err := stepscommon.Expand(ctx, apiName)
	if err != nil {
		return nil, err
	}
	spansURL, err := g.serviceURL(ctx, "otlp-traces", "/test/spans?name="+url.QueryEscape(policyEngineRootSpan))
	if err != nil {
		return nil, err
	}
	accept := func(span *receivedSpan) bool { return span != nil }
	pollCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	span, err := retry.Until(pollCtx, retry.Options{Interval: time.Second},
		func(ctx context.Context) (*receivedSpan, error) {
			response, getErr := g.funnel.Client().Do(ctx, httpx.Request{
				Method: http.MethodGet, URL: spansURL, Headers: g.scenarioHeaders(ctx),
			}, 0, 0)
			if getErr != nil {
				return nil, retry.Transient(getErr)
			}
			if !response.Succeeded() {
				return nil, retry.Transient(fmt.Errorf("otlp-traces returned %s", response.Describe()))
			}
			var spans []receivedSpan
			if decodeErr := json.Unmarshal(response.Body, &spans); decodeErr != nil {
				return nil, decodeErr
			}
			for i := len(spans) - 1; i >= 0; i-- {
				if spans[i].Attributes["api_name"] == resolved {
					return &spans[i], nil
				}
			}
			return nil, nil
		}, accept)
	if err != nil {
		return nil, fmt.Errorf("reading the policy engine span for API %q: %w", resolved, err)
	}
	if span == nil {
		return nil, fmt.Errorf("no policy engine span received for API %q", resolved)
	}
	return span, nil
}

// policyEngineSpanHasAttributes checks each (attribute, value) row on the API's policy engine span.
func (g *Gateway) policyEngineSpanHasAttributes(ctx context.Context, apiName string, table *godog.Table) error {
	span, err := g.policyEngineSpan(ctx, apiName)
	if err != nil {
		return err
	}
	for _, row := range table.Rows {
		want, err := stepscommon.Expand(ctx, row.Cells[1].Value)
		if err != nil {
			return err
		}
		key := row.Cells[0].Value
		got, ok := span.Attributes[key]
		if !ok {
			return fmt.Errorf("policy engine span has no attribute %q; it has %v", key, span.Attributes)
		}
		if got != want {
			return fmt.Errorf("policy engine span attribute %q is %q, want %q", key, got, want)
		}
	}
	return nil
}

// policyEngineSpanLacksAttributes checks the API's policy engine span carries none of the listed attributes.
func (g *Gateway) policyEngineSpanLacksAttributes(ctx context.Context, apiName string, table *godog.Table) error {
	span, err := g.policyEngineSpan(ctx, apiName)
	if err != nil {
		return err
	}
	for _, row := range table.Rows {
		key := row.Cells[0].Value
		if value, ok := span.Attributes[key]; ok {
			return fmt.Errorf("policy engine span must not have attribute %q, but it is %q", key, value)
		}
	}
	return nil
}
