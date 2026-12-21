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

package immutable

import (
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

const soapArtifact = `apiVersion: gateway.api-platform.wso2.com/v1
kind: SoapApi
metadata:
  name: stockquote-v1.0
spec:
  displayName: StockQuote API
  version: v1.0
  context: /stockquote/$version
  upstream:
    main:
      url: http://stockquote-service:8080/services/StockQuote
`

// A SoapApi file is loaded in immutable mode like a RestApi, rather than refusing startup
// as an unsupported kind.
func TestLoadArtifacts_AppliesSoapAPI(t *testing.T) {
	dir := t.TempDir()
	writeArtifact(t, dir, "stockquote.yaml", soapArtifact)

	gw, db := newAgentOnlyGW(t, dir)

	require.NoError(t, gw.LoadArtifacts(slog.New(slog.NewTextHandler(io.Discard, nil))))

	stored, err := db.GetConfigByKindAndHandle(models.KindSoapApi, "stockquote-v1.0")
	require.NoError(t, err)
	assert.Equal(t, "StockQuote API", stored.DisplayName)
	assert.Equal(t, models.StateDeployed, stored.DesiredState)
	_, ok := stored.Configuration.(api.SoapAPI)
	assert.True(t, ok, "Configuration is %T", stored.Configuration)
}

// A SoapApi file that declares spec.deploymentState: undeployed is stored undeployed, as
// the management API stores it, rather than being deployed.
func TestLoadArtifacts_SoapAPIKeepsItsDeploymentState(t *testing.T) {
	dir := t.TempDir()
	writeArtifact(t, dir, "stockquote.yaml", soapArtifact+"  deploymentState: undeployed\n")

	gw, db := newAgentOnlyGW(t, dir)

	require.NoError(t, gw.LoadArtifacts(slog.New(slog.NewTextHandler(io.Discard, nil))))

	stored, err := db.GetConfigByKindAndHandle(models.KindSoapApi, "stockquote-v1.0")
	require.NoError(t, err)
	assert.Equal(t, models.StateUndeployed, stored.DesiredState)
}
