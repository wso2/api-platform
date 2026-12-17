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

package budget

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// A budget the control plane sent that cannot be read is refused by field or by kind, never
// with the parser's quote of what was sent: the refusal reaches the log.

func TestParseError_TheCausesTextIsNotInTheMessage(t *testing.T) {
	cause := errors.New("TEXT-THE-PARSER-QUOTED")
	err := &ParseError{Cause: cause}

	assert.NotContains(t, err.Error(), "TEXT-THE-PARSER-QUOTED")
	assert.Same(t, cause, errors.Unwrap(err), "the cause is still there for errors.Is and errors.As")
}

func TestApplyControlPlaneBudget_ABudgetThatIsNotJSONIsNotQuoted(t *testing.T) {
	svc, _ := newTestService(t)
	bad := utils.ControlPlaneBudget{
		BudgetID:  "0193f1c2-0000-7000-8000-0000000000c1",
		UpdatedAt: time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC),
		Budget:    json.RawMessage(`{"metadata": TEXT-THE-CONTROL-PLANE-CHOSE}`),
	}

	err := svc.ApplyControlPlaneBudget(bad, "c1", nil)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "invalid character")
	assert.NotContains(t, err.Error(), "TEXT-THE-CONTROL-PLANE-CHOSE")
	assert.Contains(t, err.Error(), bad.BudgetID, "the budget is named by its ID")
}
