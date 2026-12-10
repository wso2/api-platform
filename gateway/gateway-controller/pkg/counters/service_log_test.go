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

package counters

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// A counter key names who the request was for (a user, an API key), so the log of a key that
// cannot be read does not repeat it.
func TestUnreadableCounterKeyIsNotLogged(t *testing.T) {
	var logged bytes.Buffer
	s := &service{store: NewMemory(time.Hour), logger: slog.New(slog.NewTextHandler(&logged, nil))}

	s.count(context.Background(), &counterproto.SyncRequest{
		ID:       "engine-1/1",
		Counters: map[string]counterproto.Counter{"cost:user=alice@example.com|no-window": {Add: 1}},
	})

	assert.Contains(t, logged.String(), "Counter ignored")
	assert.NotContains(t, logged.String(), "alice@example.com")
}
