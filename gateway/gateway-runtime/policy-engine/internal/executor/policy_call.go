/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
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

package executor

import (
	"fmt"
	"log/slog"
	"runtime/debug"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
)

// callPolicy runs one call into policy code and returns a panic as an error, so
// a broken policy fails its own request, through the same path as any other
// policy error, instead of stopping the engine for every API. The panic is
// recorded on span; ending the span stays with the caller.
func callPolicy[T any](span trace.Span, spec policy.PolicySpec, call func() T) (out T, err error) {
	defer func() {
		if r := recover(); r != nil {
			metrics.PanicRecoveriesTotal.WithLabelValues("policy").Inc()
			slog.Error("Policy panicked",
				"policy", spec.Name,
				"version", spec.Version,
				"panic", r,
				"stack", string(debug.Stack()),
			)
			err = fmt.Errorf("policy %s:%s panicked: %v", spec.Name, spec.Version, r)
			if span.IsRecording() {
				span.RecordError(err)
				span.SetStatus(codes.Error, "policy panicked")
			}
		}
	}()
	return call(), nil
}
