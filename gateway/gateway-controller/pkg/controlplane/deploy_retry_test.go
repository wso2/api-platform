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
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

type ackRecorder struct {
	mu   sync.Mutex
	acks []string
	done chan struct{}
}

func newAckRecorder() *ackRecorder { return &ackRecorder{done: make(chan struct{}, 4)} }

func (a *ackRecorder) ack(status, code string) {
	a.mu.Lock()
	a.acks = append(a.acks, status+":"+code)
	a.mu.Unlock()
	a.done <- struct{}{}
}

func fastDeployRetries(t *testing.T, attempts int) {
	t.Helper()
	base, maxDelay, n := deployRetryBaseDelay, deployRetryMaxDelay, deployRetryAttempts
	deployRetryBaseDelay, deployRetryMaxDelay, deployRetryAttempts = time.Millisecond, 2*time.Millisecond, attempts
	t.Cleanup(func() { deployRetryBaseDelay, deployRetryMaxDelay, deployRetryAttempts = base, maxDelay, n })
}

func retryTestClient(t *testing.T) *Client {
	t.Helper()
	c := &Client{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), stopChan: make(chan struct{})}
	t.Cleanup(func() { close(c.stopChan) })
	return c
}

var errOutage = fmt.Errorf("render: %w", vault.ErrUnavailable)

func code(error) string { return "GATEWAY_PROCESSING_ERROR" }

func TestRetryDeployOnOutage_SuccessAfterRecoveryAcksSuccessOnly(t *testing.T) {
	fastDeployRetries(t, 5)
	c, rec := retryTestClient(t), newAckRecorder()
	calls := 0
	handled := c.retryDeployOnOutage(errOutage, func() (bool, error) {
		calls++
		if calls < 3 {
			return false, errOutage
		}
		return false, nil
	}, rec.ack, code)

	require.True(t, handled, "an outage sends no immediate failure ack")
	<-rec.done
	assert.Equal(t, []string{"success:"}, rec.acks)
}

func TestRetryDeployOnOutage_StaleMeansAnotherReplicaAppliedIt(t *testing.T) {
	fastDeployRetries(t, 5)
	c, rec := retryTestClient(t), newAckRecorder()
	finished := make(chan struct{})
	require.True(t, c.retryDeployOnOutage(errOutage, func() (bool, error) {
		defer close(finished)
		return true, nil
	}, rec.ack, code))

	<-finished
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, rec.acks, "no ack may overwrite the replica that committed")
}

func TestRetryDeployOnOutage_FailsAfterBudgetOrOnRealError(t *testing.T) {
	fastDeployRetries(t, 3)
	c, rec := retryTestClient(t), newAckRecorder()
	require.True(t, c.retryDeployOnOutage(errOutage, func() (bool, error) { return false, errOutage }, rec.ack, code))
	<-rec.done
	assert.Equal(t, []string{"failed:GATEWAY_PROCESSING_ERROR"}, rec.acks)

	rec2 := newAckRecorder()
	require.True(t, c.retryDeployOnOutage(errOutage, func() (bool, error) { return false, errors.New("bad spec") }, rec2.ack, code))
	<-rec2.done
	assert.Equal(t, []string{"failed:GATEWAY_PROCESSING_ERROR"}, rec2.acks)
}

func TestRetryDeployOnOutage_IgnoresOtherErrors(t *testing.T) {
	c := retryTestClient(t)
	assert.False(t, c.retryDeployOnOutage(errors.New("bad spec"), nil, nil, code))
}
