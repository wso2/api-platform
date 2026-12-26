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
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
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
	base, maxDelay, n, window := deployRetryBaseDelay, deployRetryMaxDelay, deployRetryAttempts, deployRetryWindow
	deployRetryBaseDelay, deployRetryMaxDelay, deployRetryAttempts = time.Millisecond, 2*time.Millisecond, attempts
	deployRetryWindow = time.Minute
	t.Cleanup(func() {
		deployRetryBaseDelay, deployRetryMaxDelay, deployRetryAttempts, deployRetryWindow = base, maxDelay, n, window
	})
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
	handled := c.retryDeployOnOutage(errOutage, "a1", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) {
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
	require.True(t, c.retryDeployOnOutage(errOutage, "a1", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) {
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
	require.True(t, c.retryDeployOnOutage(errOutage, "a1", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) { return false, errOutage }, rec.ack, code))
	<-rec.done
	assert.Equal(t, []string{"failed:GATEWAY_PROCESSING_ERROR"}, rec.acks)

	rec2 := newAckRecorder()
	require.True(t, c.retryDeployOnOutage(errOutage, "a1", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) { return false, errors.New("bad spec") }, rec2.ack, code))
	<-rec2.done
	assert.Equal(t, []string{"failed:GATEWAY_PROCESSING_ERROR"}, rec2.acks)
}

func TestRetryDeployOnOutage_IgnoresOtherErrors(t *testing.T) {
	c := retryTestClient(t)
	assert.False(t, c.retryDeployOnOutage(errors.New("bad spec"), "a1", "dep-1", time.Now(), time.Time{}, nil, nil, code))
	rejected := fmt.Errorf("render: openbao authentication failed: %w", vault.ErrAccessDenied)
	assert.False(t, c.retryDeployOnOutage(rejected, "a1", "dep-1", time.Now(), time.Time{}, nil, nil, code),
		"rejected credentials fail the deployment at once")
}

func TestRetryDeployOnOutage_FailureDoesNotReplaceAnotherReplicasSuccess(t *testing.T) {
	fastDeployRetries(t, 3)
	performedAt := time.Now().Truncate(time.Millisecond)
	db := newMockStorageForDeletion()
	// Another replica committed this deployment while this one could not read
	// the secret store.
	db.configs["a1"] = &models.StoredConfig{UUID: "a1", DeployedAt: &performedAt}
	older := performedAt.Add(-time.Minute)
	db.configs["a2"] = &models.StoredConfig{UUID: "a2", DeployedAt: &older}
	c, rec := retryTestClient(t), newAckRecorder()
	c.db = db
	finished := make(chan struct{})
	attempts := 0
	require.True(t, c.retryDeployOnOutage(errOutage, "a1", "dep-1", performedAt, time.Time{}, func(context.Context) (bool, error) {
		attempts++
		if attempts == 3 {
			defer close(finished)
		}
		return false, errOutage
	}, rec.ack, code))

	<-finished
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, rec.acks, "a failure ack must not replace the committed deployment")

	// An older stored deployment still gets the failure ack.
	rec2 := newAckRecorder()
	require.True(t, c.retryDeployOnOutage(errOutage, "a2", "dep-1", performedAt, time.Time{}, func(context.Context) (bool, error) { return false, errOutage }, rec2.ack, code))
	<-rec2.done
	assert.Equal(t, []string{"failed:GATEWAY_PROCESSING_ERROR"}, rec2.acks)
}

func TestRetryDeployOnOutage_DeleteCancelsPendingRetry(t *testing.T) {
	fastDeployRetries(t, 50)
	c, rec := retryTestClient(t), newAckRecorder()
	var deploys atomic.Int32
	firstAttempt := make(chan struct{})
	require.True(t, c.retryDeployOnOutage(errOutage, "agent-1", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) {
		if deploys.Add(1) == 1 {
			close(firstAttempt)
		}
		return false, errOutage
	}, rec.ack, code))

	<-firstAttempt
	c.deployRetries.cancel("agent-1")
	n := deploys.Load()
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, n, deploys.Load(), "no deploy starts after cancel returns")
	assert.Empty(t, rec.acks, "a deleted artifact gets no ack from the dropped retry")

	c.deployRetries.mu.Lock()
	defer c.deployRetries.mu.Unlock()
	assert.Empty(t, c.deployRetries.pending, "finished retries are released")
}

// A delete that arrives while a retry is writing must wait for that write and
// then remove it: the retry must not recreate the artifact after the delete.
func TestRetryDeployOnOutage_DeleteDuringDeployDoesNotRecreate(t *testing.T) {
	fastDeployRetries(t, 50)
	c, rec := retryTestClient(t), newAckRecorder()

	var mu sync.Mutex
	rows := map[string]bool{}
	writing := make(chan struct{})
	resume := make(chan struct{})
	var deploys atomic.Int32
	require.True(t, c.retryDeployOnOutage(errOutage, "agent-1", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) {
		if deploys.Add(1) == 1 {
			close(writing)
			<-resume // paused just before its database write
		}
		mu.Lock()
		rows["agent-1"] = true
		mu.Unlock()
		return false, errOutage
	}, rec.ack, code))

	<-writing
	// The control-plane delete handler: cancel retries, then delete the row.
	deleted := make(chan struct{})
	go func() {
		c.deployRetries.cancel("agent-1")
		mu.Lock()
		delete(rows, "agent-1")
		mu.Unlock()
		close(deleted)
	}()

	select {
	case <-deleted:
		t.Fatal("the delete ran while the retry was still writing")
	case <-time.After(30 * time.Millisecond):
	}
	close(resume)
	<-deleted

	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	assert.False(t, rows["agent-1"], "the retry recreated the deleted artifact")
	assert.Equal(t, int32(1), deploys.Load(), "no retry attempt runs after the delete")
	assert.Empty(t, rec.acks)
}

// lockedStorage guards the deletion mock, which retry goroutines read while the
// test deletes from it.
type lockedStorage struct {
	*mockStorageForDeletion
	mu sync.Mutex
}

func (l *lockedStorage) GetConfig(id string) (*models.StoredConfig, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mockStorageForDeletion.GetConfig(id)
}

func (l *lockedStorage) GetConfigByCPArtifactID(id string) (*models.StoredConfig, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mockStorageForDeletion.GetConfigByCPArtifactID(id)
}

func (l *lockedStorage) remove(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.configs, id)
}

// A delete on another replica sends this replica no delete event. A retry for
// an artifact that existed when the retry began stops once its row is gone.
func TestRetryDeployOnOutage_StopsWhenExistingArtifactIsDeletedElsewhere(t *testing.T) {
	fastDeployRetries(t, 50)
	db := &lockedStorage{mockStorageForDeletion: newMockStorageForDeletion()}
	db.configs["agent-1"] = &models.StoredConfig{UUID: "agent-1"}
	c, rec := retryTestClient(t), newAckRecorder()
	c.db = db

	var deploys atomic.Int32
	firstAttempt := make(chan struct{})
	require.True(t, c.retryDeployOnOutage(errOutage, "agent-1", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) {
		if deploys.Add(1) == 1 {
			close(firstAttempt)
		}
		return false, errOutage
	}, rec.ack, code))

	<-firstAttempt
	db.remove("agent-1") // deleted through another replica's management API
	time.Sleep(50 * time.Millisecond)
	n := deploys.Load()
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, n, deploys.Load(), "the retry stops once the artifact is gone")
	assert.LessOrEqual(t, n, int32(2), "at most the attempt already past its check runs")
	assert.Empty(t, rec.acks)
}

// A first deployment has no row yet, so a missing row must not stop it.
func TestRetryDeployOnOutage_FirstDeploymentStillRetries(t *testing.T) {
	fastDeployRetries(t, 5)
	db := &lockedStorage{mockStorageForDeletion: newMockStorageForDeletion()}
	c, rec := retryTestClient(t), newAckRecorder()
	c.db = db
	calls := 0
	require.True(t, c.retryDeployOnOutage(errOutage, "agent-new", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) {
		calls++
		if calls < 3 {
			return false, errOutage
		}
		return false, nil
	}, rec.ack, code))
	<-rec.done
	assert.Equal(t, []string{"success:"}, rec.acks)
}

// An undeploy accepted while the deployment is still retrying must stop the
// retry, even when nothing is stored yet: otherwise the older deployment goes
// live after the platform has recorded the undeploy.
func TestRetryDeployOnOutage_UndeployCancelsPendingRetry(t *testing.T) {
	fastDeployRetries(t, 50)
	client, _, _, _ := createDeletionTestClient()
	rec := newAckRecorder()
	var deploys atomic.Int32
	firstAttempt := make(chan struct{})
	require.True(t, client.retryDeployOnOutage(errOutage, "api-retry", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) {
		if deploys.Add(1) == 1 {
			close(firstAttempt)
		}
		return false, errOutage
	}, rec.ack, code))

	<-firstAttempt
	client.handleAPIUndeployedEvent(map[string]interface{}{
		"type": "api.undeployed",
		"payload": map[string]interface{}{
			"apiId":        "api-retry",
			"deploymentId": "dep-1",
			"performedAt":  time.Now().Format(time.RFC3339Nano),
		},
		"correlationId": "corr-undeploy-retry",
	})
	n := deploys.Load()
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, n, deploys.Load(), "no deploy starts after the undeploy")
	assert.Empty(t, rec.acks, "the dropped retry sends no ack")
}

// The platform gives up on a deployment after its timeout and does not accept
// a later success, so the retry must stop within its window and report the
// failure instead of deploying after the platform has reported it failed.
func TestRetryDeployOnOutage_StopsAtTheRetryWindow(t *testing.T) {
	fastDeployRetries(t, 1_000_000)
	deployRetryWindow = 30 * time.Millisecond
	c, rec := retryTestClient(t), newAckRecorder()
	start := time.Now()
	require.True(t, c.retryDeployOnOutage(errOutage, "a1", "dep-1", time.Now(), time.Time{}, func(context.Context) (bool, error) {
		return false, errOutage
	}, rec.ack, code))

	select {
	case <-rec.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the retry ran past its window")
	}
	assert.Less(t, time.Since(start), time.Second)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, []string{"failed:GATEWAY_PROCESSING_ERROR"}, rec.acks)
}

// The default window must end before the platform's default deployment
// timeout, with room for the last attempt.
func TestDeployRetryWindow_EndsBeforePlatformTimeout(t *testing.T) {
	const platformDefaultTimeout = 60 * time.Second
	const lastAttemptBudget = 10 * time.Second // OpenBao's default request timeout
	assert.LessOrEqual(t, deployRetryWindow+lastAttemptBudget, platformDefaultTimeout)
}

// An undeploy for an older deployment is stale and is rejected, so it must not
// stop the retry of a newer deployment of the same API.
func TestRetryDeployOnOutage_StaleUndeployKeepsNewerRetry(t *testing.T) {
	fastDeployRetries(t, 50)
	client, _, _, _ := createDeletionTestClient()
	rec := newAckRecorder()
	var deploys atomic.Int32
	firstAttempt := make(chan struct{})
	require.True(t, client.retryDeployOnOutage(errOutage, "api-retry", "dep-2", time.Now(), time.Time{}, func(context.Context) (bool, error) {
		if deploys.Add(1) == 1 {
			close(firstAttempt)
			return false, errOutage
		}
		return false, nil
	}, rec.ack, code))

	<-firstAttempt
	client.handleAPIUndeployedEvent(map[string]interface{}{
		"type": "api.undeployed",
		"payload": map[string]interface{}{
			"apiId":        "api-retry",
			"deploymentId": "dep-1",
			"performedAt":  time.Now().Format(time.RFC3339Nano),
		},
		"correlationId": "corr-stale-undeploy",
	})

	select {
	case <-rec.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the newer deployment's retry was stopped by a stale undeploy")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, []string{"success:"}, rec.acks)
}

// The platform's timeout runs from when it performed the deployment, so time
// spent before the retry began counts against the window.
func TestRetryDeployOnOutage_WindowRunsFromPerformedAt(t *testing.T) {
	fastDeployRetries(t, 50)
	deployRetryWindow = time.Second
	c, rec := retryTestClient(t), newAckRecorder()
	var deploys atomic.Int32
	require.True(t, c.retryDeployOnOutage(errOutage, "a1", "dep-1", time.Now().Add(-time.Minute), time.Time{}, func(context.Context) (bool, error) {
		deploys.Add(1)
		return false, nil
	}, rec.ack, code))

	select {
	case <-rec.done:
	case <-time.After(2 * time.Second):
		t.Fatal("no ack once the window had passed")
	}
	assert.Zero(t, deploys.Load(), "no attempt starts after the platform's window")
	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, []string{"failed:GATEWAY_PROCESSING_ERROR"}, rec.acks)
}

func TestRetryDeployOnOutage_UsesPlatformAcknowledgementDeadline(t *testing.T) {
	fastDeployRetries(t, 50)
	client, rec := retryTestClient(t), newAckRecorder()
	var attempts atomic.Int32
	start := time.Now()
	event := map[string]any{"ackDeadline": start.Add(100 * time.Millisecond).Format(time.RFC3339Nano)}
	require.True(t, client.retryDeployOnOutage(errOutage, "a1", "dep-1", start,
		deploymentAcknowledgementDeadline(event), func(context.Context) (bool, error) {
			attempts.Add(1)
			return false, nil
		}, rec.ack, code))

	select {
	case <-rec.done:
	case <-time.After(2 * time.Second):
		t.Fatal("no acknowledgement after the platform deadline exhausted the retry budget")
	}
	assert.Zero(t, attempts.Load())
	assert.Equal(t, []string{"failed:GATEWAY_PROCESSING_ERROR"}, rec.acks)
}

func TestRetryDeployOnOutage_SupersedingDeploymentCancelsActiveAttempt(t *testing.T) {
	fastDeployRetries(t, 50)
	client, rec := retryTestClient(t), newAckRecorder()
	started, canceled := make(chan struct{}), make(chan struct{})
	start := time.Now()
	require.True(t, client.retryDeployOnOutage(errOutage, "a1", "dep-1", start, time.Time{},
		func(ctx context.Context) (bool, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			return false, ctx.Err()
		}, rec.ack, code))

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("retry did not start")
	}
	client.deployRetries.cancelSuperseded("a1", start.Add(time.Millisecond))
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("newer deployment did not cancel the older attempt")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Empty(t, rec.acks)
}
