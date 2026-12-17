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

package utils

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

// A deploy error is sent with every rendered secret masked, and is still classified by what it wraps.
func TestRedactError(t *testing.T) {
	err := fmt.Errorf("%w: %w: header value 'sk-live-123' is not allowed", ErrModelValidation, storage.ErrConflict)

	got := redactError(err, []string{"sk-live-123", ""})
	assert.Equal(t, "model configuration invalid: configuration already exists: header value '***REDACTED***' is not allowed", got.Error())
	assert.True(t, errors.Is(got, ErrModelValidation))
	assert.True(t, errors.Is(got, storage.ErrConflict))

	assert.Same(t, err, redactError(err, []string{"not-in-the-text"}), "nothing to mask leaves the error as it is")
	assert.Same(t, err, redactError(err, nil))
	assert.NoError(t, redactError(nil, []string{"sk-live-123"}))
}
