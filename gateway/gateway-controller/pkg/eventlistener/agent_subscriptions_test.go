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

package eventlistener

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// Deploying an Agent refreshes the subscription snapshot, so a subscription that arrived before the
// Agent was known here takes effect without waiting for another refresh.
func TestHandleEvent_AgentCreate_RefreshesSubscriptions(t *testing.T) {
	db := setupSQLiteDBForEventListenerTests(t)
	cfg := testAgentStoredConfig("agent-subs-refresh", "weather-agent", "Weather Agent", "v1.0", models.StateDeployed)
	require.NoError(t, db.SaveConfig(cfg))
	replica := newAgentReplica(t, db)
	snapshots := &mockSubscriptionSnapshotUpdater{}
	replica.listener.subscriptionManager = snapshots

	replica.listener.handleEvent(agentEvent("CREATE", cfg.UUID, "corr-agent-subs-refresh"))

	_, err := replica.store.Get(cfg.UUID)
	require.NoError(t, err, "precondition: the Agent converged")
	assert.Equal(t, 1, snapshots.callCount)
}

// Deleting an Agent removes only its subscriptions, including one keyed by its control-plane ID, and
// refreshes the subscription snapshot.
func TestHandleEvent_AgentDelete_RemovesSubscriptions(t *testing.T) {
	db := setupSQLiteDBForEventListenerTests(t)
	cfg := testAgentStoredConfig("agent-subs-delete", "weather-agent", "Weather Agent", "v1.0", models.StateDeployed)
	cfg.CPArtifactID = "agent-cp-id"
	require.NoError(t, db.SaveConfig(cfg))
	for _, sub := range []*models.Subscription{
		{ID: "sub-agent", APIID: cfg.UUID, SubscriptionToken: "agent-token", Status: models.SubscriptionStatusActive},
		{ID: "sub-agent-cp", APIID: "agent-cp-id", SubscriptionToken: "agent-cp-token", Status: models.SubscriptionStatusActive},
		{ID: "sub-other", APIID: "other-api", SubscriptionToken: "other-token", Status: models.SubscriptionStatusActive},
	} {
		require.NoError(t, db.SaveSubscription(sub))
	}
	replica := newAgentReplica(t, db)
	replica.listener.handleEvent(agentEvent("CREATE", cfg.UUID, "corr-agent-subs-create"))
	snapshots := &mockSubscriptionSnapshotUpdater{}
	replica.listener.subscriptionManager = snapshots

	require.NoError(t, db.DeleteConfig(cfg.UUID))
	replica.listener.handleEvent(agentEvent("DELETE", cfg.UUID, "corr-agent-subs-delete"))

	left, err := db.ListSubscriptionsByAPI(cfg.UUID, "", nil, nil)
	require.NoError(t, err)
	assert.Empty(t, left)
	leftByCP, err := db.ListSubscriptionsByAPI("agent-cp-id", "", nil, nil)
	require.NoError(t, err)
	assert.Empty(t, leftByCP)
	other, err := db.ListSubscriptionsByAPI("other-api", "", nil, nil)
	require.NoError(t, err)
	assert.Len(t, other, 1, "positive control: another artifact's subscription stays")
	assert.Equal(t, 1, snapshots.callCount)
}

// A delete event that arrives after the Agent was redeployed with the same ID (the row is back) keeps
// the redeployed Agent's subscriptions, and still refreshes the subscription snapshot.
func TestHandleEvent_AgentDelete_AfterRedeployKeepsSubscriptions(t *testing.T) {
	db := setupSQLiteDBForEventListenerTests(t)
	cfg := testAgentStoredConfig("agent-redeploy-id", "redeploy-agent", "Redeploy Agent", "v1.0", models.StateDeployed)
	require.NoError(t, db.SaveConfig(cfg))
	require.NoError(t, db.SaveSubscription(&models.Subscription{
		ID: "sub-new", APIID: cfg.UUID, SubscriptionToken: "new-token", Status: models.SubscriptionStatusActive}))
	replica := newAgentReplica(t, db)
	replica.listener.handleEvent(agentEvent("CREATE", cfg.UUID, "corr-agent-redeploy-create"))
	snapshots := &mockSubscriptionSnapshotUpdater{}
	replica.listener.subscriptionManager = snapshots

	replica.listener.handleEvent(agentEvent("DELETE", cfg.UUID, "corr-agent-stale-delete"))

	left, err := db.ListSubscriptionsByAPI(cfg.UUID, "", nil, nil)
	require.NoError(t, err)
	assert.Len(t, left, 1)
	assert.Equal(t, 1, snapshots.callCount)
}
