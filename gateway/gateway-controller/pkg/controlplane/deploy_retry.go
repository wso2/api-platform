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
	"errors"
	"log/slog"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

// Retry budget for a deployment whose secrets could not be read because a
// secret store was unavailable: about four minutes in all.
var (
	deployRetryBaseDelay = 2 * time.Second
	deployRetryMaxDelay  = 30 * time.Second
	deployRetryAttempts  = 10
)

// retryDeployOnOutage takes over a failed deployment when err says a secret
// store was unavailable, and reports whether it did. The outage may be local to
// this replica while another one commits the same deployment, so no failure ack
// is sent for it. The deployment is retried in the background with capped
// backoff, and the ack comes from the result that counts:
//   - success sends a success ack;
//   - a stale result means another replica applied it (or a newer deployment
//     superseded it), so this replica sends nothing, as for any stale event;
//   - any other error, or still unavailable when the budget runs out, sends the
//     failure ack this replica would have sent.
func (c *Client) retryDeployOnOutage(
	err error,
	deploy func() (stale bool, err error),
	ack func(status, code string),
	failureCode func(error) string,
) bool {
	if !errors.Is(err, vault.ErrUnavailable) {
		return false
	}
	c.logger.Warn("Secret store unavailable while deploying; retrying before sending an ack", slog.Any("error", err))
	go func() {
		delay := deployRetryBaseDelay
		lastErr := err
		for attempt := 1; attempt <= deployRetryAttempts; attempt++ {
			select {
			case <-c.stopChan:
				return
			case <-time.After(delay):
			}
			delay = min(delay*2, deployRetryMaxDelay)

			stale, err := deploy()
			switch {
			case err == nil && stale:
				return
			case err == nil:
				ack("success", "")
				return
			case !errors.Is(err, vault.ErrUnavailable):
				ack("failed", failureCode(err))
				return
			}
			lastErr = err
		}
		c.logger.Error("Secret store still unavailable; reporting the deployment as failed", slog.Any("error", lastErr))
		ack("failed", failureCode(lastErr))
	}()
	return true
}
