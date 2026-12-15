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

package controlplane

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

// Older control planes send only performedAt. Keep a conservative retry window
// inside their default 60-second acknowledgement timeout. Newer control
// planes also publish their configured deadline.
var (
	deployRetryBaseDelay = 2 * time.Second
	deployRetryMaxDelay  = 8 * time.Second
	deployRetryAttempts  = 10
	deployRetryWindow    = 40 * time.Second
)

// retryDeployOnOutage takes over a failed deployment when err says a secret
// store was unavailable, and reports whether it did. The outage may be local to
// this replica while another one commits the same deployment, so no failure ack
// is sent for it. The deployment is retried in the background with capped
// backoff within deployRetryWindow, and the ack comes from the result that
// counts:
//   - success sends a success ack;
//   - a stale result means another replica applied it (or a newer deployment
//     superseded it), so this replica sends nothing, as for any stale event;
//   - a delete or undeploy event for artifactID ends the retry with no ack, so
//     an older deployment never recreates a deleted or undeployed artifact. The same holds when the
//     artifact existed as the retry began and is gone at a later attempt,
//     which also catches a delete made on another replica;
//   - any other error, or still unavailable when the window or the attempts
//     run out, sends the
//     failure ack this replica would have sent, unless the stored artifact
//     shows the deployment (or a newer one) committed by another replica. A
//     failure must not replace that replica's success for the same deployment.
func (c *Client) retryDeployOnOutage(
	err error,
	artifactID, deploymentID string,
	performedAt, acknowledgementDeadline time.Time,
	deploy func(context.Context) (stale bool, err error),
	ack func(status, code string),
	failureCode func(error) string,
) bool {
	if !errors.Is(err, vault.ErrUnavailable) {
		return false
	}
	c.logger.Warn("Secret store unavailable while deploying; retrying before sending an ack",
		slog.String("artifact_id", artifactID), slog.Any("error", err))
	existedAtStart := c.artifactExists(artifactID) == existsYes
	delay, maxDelay, attempts := deployRetryBaseDelay, deployRetryMaxDelay, deployRetryAttempts
	// The platform's timeout runs from when it performed the deployment, so
	// the window does too. A performedAt ahead of this clock counts from now.
	start := time.Now()
	if !performedAt.IsZero() && performedAt.Before(start) {
		start = performedAt
	}
	deadline := start.Add(deployRetryWindow)
	if !acknowledgementDeadline.IsZero() {
		// Reserve a second for persistence and the acknowledgement itself.
		if cutoff := acknowledgementDeadline.Add(-time.Second); cutoff.Before(deadline) {
			deadline = cutoff
		}
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	retry, release := c.deployRetries.track(artifactID, deploymentID, performedAt, cancel)
	go func() {
		defer release()
		defer cancel()
		fail := func(cause error) {
			if retry.canceled.Load() {
				return
			}
			if c.deploymentCommitted(artifactID, performedAt) {
				c.logger.Info("Deployment committed by another replica; not reporting this replica's failure",
					slog.String("artifact_id", artifactID), slog.Any("error", cause))
				return
			}
			ack("failed", failureCode(cause))
		}
		lastErr := err
	attemptsLoop:
		for attempt := 1; attempt <= attempts; attempt++ {
			if time.Now().Add(delay).After(deadline) {
				break
			}
			select {
			case <-c.stopChan:
				return
			case <-ctx.Done():
				break attemptsLoop
			case <-time.After(delay):
			}
			delay = min(delay*2, maxDelay)

			// Hold the retry's lock across the deploy, so a delete arriving
			// meanwhile waits for it and then removes whatever it wrote.
			retry.mu.Lock()
			if retry.canceled.Load() {
				retry.mu.Unlock()
				c.logger.Info("Artifact deleted while its deployment was waiting on the secret store; dropping the retry",
					slog.String("artifact_id", artifactID))
				return
			}
			if ctx.Err() != nil {
				retry.mu.Unlock()
				break
			}
			if existedAtStart && c.artifactExists(artifactID) == existsNo {
				retry.mu.Unlock()
				c.logger.Info("Artifact deleted while its deployment was waiting on the secret store; dropping the retry",
					slog.String("artifact_id", artifactID))
				return
			}
			stale, err := deploy(ctx)
			retry.mu.Unlock()

			switch {
			case err == nil && stale:
				return
			case err == nil:
				ack("success", "")
				return
			case !errors.Is(err, vault.ErrUnavailable):
				fail(err)
				return
			}
			lastErr = err
		}
		if retry.canceled.Load() {
			return
		}
		c.logger.Error("Secret store still unavailable; reporting the deployment as failed",
			slog.String("artifact_id", artifactID), slog.Any("error", lastErr))
		fail(lastErr)
	}()
	return true
}

type existence int

const (
	existsUnknown existence = iota
	existsYes
	existsNo
)

// artifactExists reports whether a stored artifact answers to artifactID. A
// storage error is existsUnknown, so it neither starts nor stops a retry.
func (c *Client) artifactExists(artifactID string) existence {
	if c.db == nil {
		return existsUnknown
	}
	_, err := c.findAPIConfig(artifactID)
	switch {
	case err == nil:
		return existsYes
	case storage.IsNotFoundError(err):
		return existsNo
	default:
		return existsUnknown
	}
}

// deploymentCommitted reports whether the stored artifact carries this
// deployment or a newer one.
func (c *Client) deploymentCommitted(artifactID string, performedAt time.Time) bool {
	if c.db == nil {
		return false
	}
	cfg, err := c.findAPIConfig(artifactID)
	if err != nil || cfg.DeployedAt == nil {
		return false
	}
	return !cfg.DeployedAt.Before(performedAt)
}

// deployRetryRegistry tracks pending deployment retries per control-plane
// artifact ID, so a delete event can cancel them. The zero value is ready.
type deployRetryRegistry struct {
	mu      sync.Mutex
	pending map[string]map[*deployRetry]struct{}
}

// deployRetry is one pending retry of deploymentID. mu is held while the
// retry deploys, so cancel waits for a deploy in progress instead of racing it.
type deployRetry struct {
	deploymentID string
	performedAt  time.Time
	cancel       context.CancelFunc
	mu           sync.Mutex
	canceled     atomic.Bool
}

// track registers a retry for artifactID; release unregisters it.
func (r *deployRetryRegistry) track(artifactID, deploymentID string, performedAt time.Time, cancel context.CancelFunc) (*deployRetry, func()) {
	retry := &deployRetry{deploymentID: deploymentID, performedAt: performedAt, cancel: cancel}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[string]map[*deployRetry]struct{}{}
	}
	if r.pending[artifactID] == nil {
		r.pending[artifactID] = map[*deployRetry]struct{}{}
	}
	r.pending[artifactID][retry] = struct{}{}
	return retry, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.pending[artifactID], retry)
		if len(r.pending[artifactID]) == 0 {
			delete(r.pending, artifactID)
		}
	}
}

// cancel marks every pending retry for artifactID as deleted. It returns only
// after any deploy those retries have in progress has finished, so a delete
// that follows removes what that deploy wrote, and no later attempt runs.
func (r *deployRetryRegistry) cancel(artifactID string) {
	r.cancelMatching(artifactID, func(*deployRetry) bool { return true })
}

// cancelDeployment cancels, as cancel does, only the retries of deploymentID:
// an undeploy stops the deployment it targets, not a newer one. An empty ID on
// either side cannot be told apart, so it matches.
func (r *deployRetryRegistry) cancelDeployment(artifactID, deploymentID string) {
	r.cancelMatching(artifactID, func(retry *deployRetry) bool {
		return deploymentID == "" || retry.deploymentID == "" || retry.deploymentID == deploymentID
	})
}

// cancelSuperseded stops retries older than the newly received deployment.
func (r *deployRetryRegistry) cancelSuperseded(artifactID string, performedAt time.Time) {
	r.cancelMatching(artifactID, func(retry *deployRetry) bool {
		return retry.performedAt.Before(performedAt)
	})
}

func deploymentAcknowledgementDeadline(event map[string]any) time.Time {
	raw, _ := event["ackDeadline"].(string)
	deadline, _ := time.Parse(time.RFC3339Nano, raw)
	return deadline
}

func (r *deployRetryRegistry) cancelMatching(artifactID string, match func(*deployRetry) bool) {
	r.mu.Lock()
	retries := make([]*deployRetry, 0, len(r.pending[artifactID]))
	for retry := range r.pending[artifactID] {
		if match(retry) {
			retries = append(retries, retry)
		}
	}
	r.mu.Unlock()
	for _, retry := range retries {
		retry.canceled.Store(true)
		retry.cancel()
		retry.mu.Lock()
		retry.mu.Unlock()
	}
}
