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

package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	choreolabsv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/choreolabs/v1"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
)

// TestBudgetListHelpersWired asserts BudgetList is handled by the generic APIGateway-event
// mapper. Both switches answer nil for a list type they do not know, so a missing case is a
// silent no-op: a Budget made before its gateway would never be reconciled once the gateway
// appears.
func TestBudgetListHelpersWired(t *testing.T) {
	require.IsType(t, &choreolabsv1.BudgetList{}, newObjectListSameType(&choreolabsv1.BudgetList{}))

	list := &choreolabsv1.BudgetList{Items: []choreolabsv1.Budget{
		{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "ns"}},
	}}
	items := extractItems(list)
	require.Len(t, items, 2)
	require.Equal(t, "a", items[0].GetName())
	require.Equal(t, "b", items[1].GetName())
}

// TestGatewayEventEnqueuesEveryBudget runs the mapper the Budget controller registers for
// APIGateway events against a client that holds two Budgets.
func TestGatewayEventEnqueuesEveryBudget(t *testing.T) {
	scheme := runtime.NewScheme()
	utilruntime.Must(apiv1.AddToScheme(scheme))
	utilruntime.Must(choreolabsv1.AddToScheme(scheme))
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&choreolabsv1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"}},
		&choreolabsv1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "ns"}},
	).Build()

	requests := enqueueAllOfKind(k8sClient, &choreolabsv1.BudgetList{})(context.Background(),
		&apiv1.APIGateway{ObjectMeta: metav1.ObjectMeta{Name: "gw", Namespace: "ns"}})

	require.Len(t, requests, 2)
}
