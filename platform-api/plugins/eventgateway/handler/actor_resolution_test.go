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

package handler

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/middleware"
	"github.com/wso2/api-platform/platform-api/internal/repository"
	"github.com/wso2/api-platform/platform-api/internal/service"
)

type failingIdentityRepo struct {
	repository.UserIdentityMappingRepository
}

func (failingIdentityRepo) GetOrCreateUUIDWithDisplayName(string, string) (string, error) {
	return "", errors.New("identity store down")
}

// A deployment delete whose actor cannot be resolved is refused before it reaches
// the service (left nil here).
func TestDeleteDeploymentRefusesARequestWhoseActorCannotBeResolved(t *testing.T) {
	identity := service.NewIdentityService(failingIdentityRepo{})
	websub := &WebSubAPIDeploymentHandler{identity: identity, slogger: testLogger()}
	webbroker := &WebBrokerAPIDeploymentHandler{identity: identity, slogger: testLogger()}

	for name, call := range map[string]http.HandlerFunc{
		"WebSub":    websub.DeleteDeployment,
		"WebBroker": webbroker.DeleteDeployment,
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodDelete, "/", nil)
			r.SetPathValue("webSubApiId", "orders")
			r.SetPathValue("webBrokerApiId", "orders")
			r.SetPathValue("deploymentId", "dep-1")
			r = middleware.WithUserID(middleware.WithOrganization(r, "org-1"), "alice")
			w := httptest.NewRecorder()

			call(w, r)
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500", w.Code)
			}
		})
	}
}
