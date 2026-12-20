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

package utils

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/audit"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

// modelWriteFailingDB fails the writes named in fail and passes everything else
// to the store underneath, so a test can seed data first and then break one write.
type modelWriteFailingDB struct {
	storage.Storage
	fail map[string]error
}

func (d *modelWriteFailingDB) UpsertConfig(cfg *models.StoredConfig) (bool, error) {
	if err := d.fail["UpsertConfig"]; err != nil {
		return false, err
	}
	return d.Storage.UpsertConfig(cfg)
}

func (d *modelWriteFailingDB) DeleteConfig(id string) error {
	if err := d.fail["DeleteConfig"]; err != nil {
		return err
	}
	return d.Storage.DeleteConfig(id)
}

// newAuditedModelFixture provisions openai, then creates the openai provider, the
// gpt Model and the partners endpoint, and records audit rows from there on. As in
// the controller, provisioning runs before the audit service is set: it is the
// gateway's own write, not a user's.
func newAuditedModelFixture(t *testing.T) (*modelServiceFixture, *auditRowRecorder) {
	t.Helper()
	f := newModelServiceFixture(t)
	f.provisionDefaultEndpoint()
	f.createDirectProvider("openai")
	_, err := f.svc.CreateModel(f.params(modelBody("gpt", "gpt-4o", modelTarget("a", "openai", "gpt-4o"))))
	require.NoError(t, err)
	_, err = f.svc.CreateModelEndpoint(f.params(endpointBody("partners", "/partners/v1")))
	require.NoError(t, err)

	auditService, rows := newRecordingAuditService(t)
	f.svc.SetAuditService(auditService)
	return f, rows
}

// auditedParams are the params of a write alice makes with correlation ID corr-1.
func (f *modelServiceFixture) auditedParams(body any) LLMDeploymentParams {
	params := f.params(body)
	params.Actor = "alice"
	params.CorrelationID = "corr-1"
	return params
}

func storedOf(result *APIDeploymentResult) *models.StoredConfig {
	if result == nil {
		return nil
	}
	return result.StoredConfig
}

func TestModelService_RecordsAuditForSuccessfulWrites(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		call                     func(*modelServiceFixture) (*models.StoredConfig, error)
		action, recName, recType string
	}{
		{"create Model", func(f *modelServiceFixture) (*models.StoredConfig, error) {
			result, err := f.svc.CreateModel(f.auditedParams(modelBody("mini", "gpt-4o-mini", modelTarget("a", "openai", "gpt-4o-mini"))))
			return storedOf(result), err
		}, "CREATE", "mini", "model"},
		{"update Model", func(f *modelServiceFixture) (*models.StoredConfig, error) {
			result, err := f.svc.UpdateModel("gpt", f.auditedParams(modelBody("gpt", "gpt-4o-latest", modelTarget("a", "openai", "gpt-4o"))))
			return storedOf(result), err
		}, "UPDATE", "gpt", "model"},
		{"undeploy Model", func(f *modelServiceFixture) (*models.StoredConfig, error) {
			body := modelBody("gpt", "gpt-4o", modelTarget("a", "openai", "gpt-4o"))
			body["spec"].(map[string]any)["deploymentState"] = "undeployed"
			result, err := f.svc.UpdateModel("gpt", f.auditedParams(body))
			return storedOf(result), err
		}, "UPDATE", "gpt", "model"},
		{"delete Model", func(f *modelServiceFixture) (*models.StoredConfig, error) {
			return f.svc.DeleteModel("gpt", "corr-1", "alice", f.logger)
		}, "DELETE", "gpt", "model"},
		{"create endpoint", func(f *modelServiceFixture) (*models.StoredConfig, error) {
			result, err := f.svc.CreateModelEndpoint(f.auditedParams(endpointBody("internal", "/internal/v1")))
			return storedOf(result), err
		}, "CREATE", "internal", "model_endpoint"},
		{"update endpoint", func(f *modelServiceFixture) (*models.StoredConfig, error) {
			result, err := f.svc.UpdateModelEndpoint("partners", f.auditedParams(endpointBody("partners", "/partners/v2")))
			return storedOf(result), err
		}, "UPDATE", "partners", "model_endpoint"},
		{"update the provisioned endpoint", func(f *modelServiceFixture) (*models.StoredConfig, error) {
			result, err := f.svc.UpdateModelEndpoint("openai", f.auditedParams(endpointBody("openai", "")))
			return storedOf(result), err
		}, "UPDATE", "openai", "model_endpoint"},
		{"delete endpoint", func(f *modelServiceFixture) (*models.StoredConfig, error) {
			return f.svc.DeleteModelEndpoint("partners", "corr-1", "alice", f.logger)
		}, "DELETE", "partners", "model_endpoint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rows := newAuditedModelFixture(t)
			stepPastLastWrite()

			stored, err := tc.call(f)
			require.NoError(t, err)

			require.NotNil(t, stored)
			assert.Equal(t, [][]string{{tc.action, stored.UUID, tc.recName, tc.recType, audit.OutcomeSucceeded, "alice", "corr-1"}},
				rows.read(t))
		})
	}
}

func TestModelService_RecordsAuditForFailedWrites(t *testing.T) {
	diskErr := errors.New("disk I/O error")
	deleteModel := func(f *modelServiceFixture) error {
		_, err := f.svc.DeleteModel("gpt", "corr-1", "alice", f.logger)
		return err
	}
	deleteEndpoint := func(f *modelServiceFixture) error {
		_, err := f.svc.DeleteModelEndpoint("partners", "corr-1", "alice", f.logger)
		return err
	}
	for _, tc := range []struct {
		name    string
		failing string
		err     error
		call    func(*modelServiceFixture) error
		want    []string // action, name and type; nil means nothing is recorded
	}{
		{"create Model", "UpsertConfig", diskErr, func(f *modelServiceFixture) error {
			_, err := f.svc.CreateModel(f.auditedParams(modelBody("mini", "gpt-4o-mini", modelTarget("a", "openai", "gpt-4o-mini"))))
			return err
		}, []string{"CREATE", "mini", "model"}},
		{"update Model", "UpsertConfig", diskErr, func(f *modelServiceFixture) error {
			_, err := f.svc.UpdateModel("gpt", f.auditedParams(modelBody("gpt", "gpt-4o-latest", modelTarget("a", "openai", "gpt-4o"))))
			return err
		}, []string{"UPDATE", "gpt", "model"}},
		{"Model not deleted", "DeleteConfig", diskErr, deleteModel, []string{"DELETE", "gpt", "model"}},
		{"Model already gone", "DeleteConfig", storage.ErrNotFound, deleteModel, nil},
		{"create endpoint", "UpsertConfig", diskErr, func(f *modelServiceFixture) error {
			_, err := f.svc.CreateModelEndpoint(f.auditedParams(endpointBody("internal", "/internal/v1")))
			return err
		}, []string{"CREATE", "internal", "model_endpoint"}},
		{"update endpoint", "UpsertConfig", diskErr, func(f *modelServiceFixture) error {
			_, err := f.svc.UpdateModelEndpoint("partners", f.auditedParams(endpointBody("partners", "/partners/v2")))
			return err
		}, []string{"UPDATE", "partners", "model_endpoint"}},
		{"endpoint not deleted", "DeleteConfig", diskErr, deleteEndpoint, []string{"DELETE", "partners", "model_endpoint"}},
		{"endpoint already gone", "DeleteConfig", storage.ErrNotFound, deleteEndpoint, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rows := newAuditedModelFixture(t)
			stepPastLastWrite()
			f.writes.fail[tc.failing] = tc.err

			require.Error(t, tc.call(f))

			records := rows.read(t)
			if tc.want == nil {
				assert.Empty(t, records)
				return
			}
			require.Len(t, records, 1)
			got := records[0]
			assert.NotEmpty(t, got[1], "resource id")
			assert.Equal(t, []string{tc.want[0], tc.want[1], tc.want[2], audit.OutcomeFailed, "alice", "corr-1"},
				[]string{got[0], got[2], got[3], got[4], got[5], got[6]})
		})
	}
}

// A request the service refuses before writing anything changes nothing, so it is
// not recorded.
func TestModelService_RefusedWritesAreNotAudited(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*modelServiceFixture) error
	}{
		{"invalid Model", func(f *modelServiceFixture) error {
			_, err := f.svc.CreateModel(f.auditedParams(modelBody("mini", "gpt-4o-mini", modelTarget("a", "missing", "gpt-4o-mini"))))
			return err
		}},
		{"Model name taken", func(f *modelServiceFixture) error {
			_, err := f.svc.CreateModel(f.auditedParams(modelBody("copy", "gpt-4o", modelTarget("a", "openai", "gpt-4o"))))
			return err
		}},
		{"unknown Model", func(f *modelServiceFixture) error {
			_, err := f.svc.DeleteModel("missing", "corr-1", "alice", f.logger)
			return err
		}},
		{"endpoint exists", func(f *modelServiceFixture) error {
			_, err := f.svc.CreateModelEndpoint(f.auditedParams(endpointBody("partners", "/partners/v1")))
			return err
		}},
		{"provisioned endpoint", func(f *modelServiceFixture) error {
			_, err := f.svc.DeleteModelEndpoint("openai", "corr-1", "alice", f.logger)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, rows := newAuditedModelFixture(t)

			require.Error(t, tc.call(f))

			assert.Empty(t, rows.read(t))
		})
	}
}
