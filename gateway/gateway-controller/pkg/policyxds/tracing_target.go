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

package policyxds

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/logger"
)

// TracingTargetTypeURL is the custom type URL for where the policy engine sends its spans.
const TracingTargetTypeURL = "api-platform.wso2.org/v1.TracingTarget"

const tracingTargetName = "tracing-target"

// TracingTargetPublisher serves the policy engine the collector address and key the control
// plane sent, in memory only. Until the first Set it serves nothing, and the policy engine
// uses its own tracing settings.
type TracingTargetPublisher struct {
	cache  *cache.LinearCache
	logger *slog.Logger

	mu       sync.Mutex
	set      bool
	endpoint string
	token    string
}

// NewTracingTargetPublisher returns a publisher that serves nothing until Set.
func NewTracingTargetPublisher(log *slog.Logger) *TracingTargetPublisher {
	if log == nil {
		log = slog.Default()
	}
	return &TracingTargetPublisher{
		cache:  cache.NewLinearCache(TracingTargetTypeURL, cache.WithLogger(logger.NewXDSLogger(log))),
		logger: log,
	}
}

// GetCache returns the cache the policy xDS server serves the target from.
func (p *TracingTargetPublisher) GetCache() cache.Cache {
	return p.cache
}

// Set serves endpoint, an http(s)://host:port address, and token, the key the policy engine
// sends as a bearer token. An empty endpoint means tracing off. The token is never logged.
func (p *TracingTargetPublisher) Set(endpoint, token string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.set && p.endpoint == endpoint && p.token == token {
		return nil
	}
	res, err := structpb.NewStruct(map[string]any{"endpoint": endpoint, "token": token})
	if err != nil {
		return fmt.Errorf("failed to build the tracing target resource: %w", err)
	}
	if err := p.cache.UpdateResource(tracingTargetName, res); err != nil {
		return fmt.Errorf("failed to serve the tracing target: %w", err)
	}
	p.set, p.endpoint, p.token = true, endpoint, token
	if endpoint == "" {
		p.logger.Info("Told the policy engine that tracing is off")
	} else {
		p.logger.Info("Sent the policy engine where to send its spans", slog.String("endpoint", endpoint))
	}
	return nil
}

// String never reveals the token.
func (p *TracingTargetPublisher) String() string {
	return "policyxds.TracingTargetPublisher{token: [REDACTED]}"
}

// tracingTargetRouter serves the tracing target type from its own cache and every other type
// from rest, so a policy engine that asks for the type never has its stream refused.
type tracingTargetRouter struct {
	rest    cache.Cache
	targets cache.Cache
}

func (r tracingTargetRouter) CreateWatch(req *cache.Request, sub cache.Subscription, out chan cache.Response) (func(), error) {
	if req.GetTypeUrl() == TracingTargetTypeURL {
		return r.targets.CreateWatch(req, sub, out)
	}
	return r.rest.CreateWatch(req, sub, out)
}

func (r tracingTargetRouter) CreateDeltaWatch(req *cache.DeltaRequest, sub cache.Subscription, out chan cache.DeltaResponse) (func(), error) {
	if req.GetTypeUrl() == TracingTargetTypeURL {
		return r.targets.CreateDeltaWatch(req, sub, out)
	}
	return r.rest.CreateDeltaWatch(req, sub, out)
}

func (r tracingTargetRouter) Fetch(ctx context.Context, req *cache.Request) (cache.Response, error) {
	if req.GetTypeUrl() == TracingTargetTypeURL {
		return r.targets.Fetch(ctx, req)
	}
	return r.rest.Fetch(ctx, req)
}
