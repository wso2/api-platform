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

package counterstore_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/common/counterstore/storetest"
)

// badTotals answers every read with a total that is not a number.
type badTotals struct{ *storetest.Redis }

func (b badTotals) Sync(_ context.Context, keys []string, _ []any) ([]string, error) {
	return []string{"TEXT-REDIS-HELD"}, nil
}

// A total Redis holds that is not a number is reported by its namespace, not quoted.
func TestSync_ATotalThatIsNotANumberIsNotQuoted(t *testing.T) {
	store := counterstore.NewRedisWithBackend(badTotals{storetest.New()}, "{apip}:", time.Hour)
	key := counterproto.Key{Namespace: "budget", ID: "team:all", Window: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).Unix()}

	_, err := store.Sync(context.Background(), "engine", "1", nil, []counterproto.Key{key})

	if err == nil {
		t.Fatal("a total that is not a number is an error")
	}
	if strings.Contains(err.Error(), "TEXT-REDIS-HELD") {
		t.Errorf("the error quotes what Redis holds: %v", err)
	}
	if !strings.Contains(err.Error(), "budget") {
		t.Errorf("the error does not name the namespace: %v", err)
	}
}
