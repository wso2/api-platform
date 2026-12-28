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

package service

import (
	"io"
	"log/slog"
	"testing"

	"github.com/wso2/api-platform/platform-api/config"
	coreservice "github.com/wso2/api-platform/platform-api/internal/service"
)

// The constructors keep a nil audit service a nil interface, so the services skip
// recording instead of calling through a nil pointer.
func TestDeploymentServicesWireTheAuditService(t *testing.T) {
	audit, err := coreservice.NewAuditService(nil, nil, nil, config.Audit{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewAuditService: %v", err)
	}
	for _, tc := range []struct {
		name  string
		audit *coreservice.AuditService
		want  bool
	}{{"with an audit service", audit, true}, {"without one", nil, false}} {
		t.Run(tc.name, func(t *testing.T) {
			websub := NewWebSubAPIDeploymentService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, tc.audit)
			webbroker := NewWebBrokerAPIDeploymentService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, tc.audit)
			if got := websub.auditService != nil; got != tc.want {
				t.Errorf("WebSub audit wired = %v, want %v", got, tc.want)
			}
			if got := webbroker.auditService != nil; got != tc.want {
				t.Errorf("WebBroker audit wired = %v, want %v", got, tc.want)
			}
		})
	}
}
