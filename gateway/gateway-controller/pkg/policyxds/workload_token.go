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
	"time"

	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/logger"
	"google.golang.org/protobuf/types/known/structpb"
)

// WorkloadTokenTypeURL is the custom type URL for the controller's workload token.
const WorkloadTokenTypeURL = "api-platform.wso2.org/v1.WorkloadToken"

const workloadTokenName = "workload-token"

// WorkloadTokenSource gives the current workload token and signals when it changes.
type WorkloadTokenSource interface {
	Current() (string, time.Time)
	Subscribe() <-chan struct{}
}

// WorkloadTokenPublisher serves the workload token to the policy engine, in memory only.
type WorkloadTokenPublisher struct {
	cache  *cache.LinearCache
	logger *slog.Logger
	now    func() time.Time

	mu         sync.Mutex
	sent       string
	sentAt     time.Time
	sentExpiry time.Time
}

// NewWorkloadTokenPublisher returns a publisher that serves no token until Run sends one.
func NewWorkloadTokenPublisher(log *slog.Logger) *WorkloadTokenPublisher {
	if log == nil {
		log = slog.Default()
	}
	return &WorkloadTokenPublisher{
		cache:  cache.NewLinearCache(WorkloadTokenTypeURL, cache.WithLogger(logger.NewXDSLogger(log))),
		logger: log,
		now:    time.Now,
	}
}

// GetCache returns the cache the policy xDS server serves the token from.
func (p *WorkloadTokenPublisher) GetCache() cache.Cache {
	return p.cache
}

// Run sends the source's token now, and again once the sent token is past half its life, until ctx ends.
func (p *WorkloadTokenPublisher) Run(ctx context.Context, src WorkloadTokenSource) {
	changed := src.Subscribe()
	p.refresh(src)
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
			p.refresh(src)
		}
	}
}

// refresh sends the source's token when none was sent or the sent one is past half its life, and withdraws it when the source has none.
func (p *WorkloadTokenPublisher) refresh(src WorkloadTokenSource) {
	token, expiresAt := src.Current()
	now := p.now()

	p.mu.Lock()
	defer p.mu.Unlock()

	if token == "" {
		if p.sent != "" {
			// An empty token, not a deletion: SotW cannot tell the engine a resource is gone.
			if err := p.cache.UpdateResource(workloadTokenName, &structpb.Struct{}); err != nil {
				p.logger.Error("Failed to withdraw the workload token from the policy engine", slog.Any("error", err))
				return
			}
			p.sent, p.sentAt, p.sentExpiry = "", time.Time{}, time.Time{}
			p.logger.Info("Withdrew the workload token from the policy engine")
		}
		return
	}
	if token == p.sent {
		return
	}
	if p.sent != "" && now.Before(p.sentAt.Add(p.sentExpiry.Sub(p.sentAt)/2)) {
		return
	}

	res, err := workloadTokenResource(token, expiresAt)
	if err != nil {
		p.logger.Error("Failed to build the workload token resource", slog.Any("error", err))
		return
	}
	if err := p.cache.UpdateResource(workloadTokenName, res); err != nil {
		p.logger.Error("Failed to send the workload token to the policy engine", slog.Any("error", err))
		return
	}
	p.sent, p.sentAt, p.sentExpiry = token, now, expiresAt
	p.logger.Info("Sent the workload token to the policy engine", slog.Time("expires_at", expiresAt))
}

// String never reveals the token.
func (p *WorkloadTokenPublisher) String() string {
	return "policyxds.WorkloadTokenPublisher{token: [REDACTED]}"
}

// workloadTokenResource is a Struct; the xDS server wraps it in an Any of WorkloadTokenTypeURL.
func workloadTokenResource(token string, expiresAt time.Time) (types.Resource, error) {
	st, err := structpb.NewStruct(map[string]any{
		"token":     token,
		"expiresAt": expiresAt.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create struct: %w", err)
	}
	return st, nil
}

// workloadTokenRouter serves the workload token type from its own cache and every other type from rest.
// The token goes out only on state-of-the-world streams, whose peer OnStreamOpen checks.
type workloadTokenRouter struct {
	rest   cache.Cache
	tokens cache.Cache
}

var errWorkloadTokenSotWOnly = fmt.Errorf("%s is served only on state-of-the-world streams", WorkloadTokenTypeURL)

func (r workloadTokenRouter) CreateWatch(req *cache.Request, sub cache.Subscription, out chan cache.Response) (func(), error) {
	if req.GetTypeUrl() == WorkloadTokenTypeURL {
		return r.tokens.CreateWatch(req, sub, out)
	}
	return r.rest.CreateWatch(req, sub, out)
}

func (r workloadTokenRouter) CreateDeltaWatch(req *cache.DeltaRequest, sub cache.Subscription, out chan cache.DeltaResponse) (func(), error) {
	if req.GetTypeUrl() == WorkloadTokenTypeURL {
		return nil, errWorkloadTokenSotWOnly
	}
	return r.rest.CreateDeltaWatch(req, sub, out)
}

func (r workloadTokenRouter) Fetch(ctx context.Context, req *cache.Request) (cache.Response, error) {
	if req.GetTypeUrl() == WorkloadTokenTypeURL {
		return nil, errWorkloadTokenSotWOnly
	}
	return r.rest.Fetch(ctx, req)
}
