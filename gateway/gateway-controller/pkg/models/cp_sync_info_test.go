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

package models

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
)

func TestParseCPSyncInfo_Empty(t *testing.T) {
	assert.Equal(t, CPSyncInfoData{}, ParseCPSyncInfo(""))
	assert.Equal(t, CPSyncInfoData{}, ParseCPSyncInfo("   "))
	assert.Equal(t, CPSyncInfoData{}, ParseCPSyncInfo("{}"))
	assert.Equal(t, CPSyncInfoData{}, ParseCPSyncInfo("null"))
}

func TestParseCPSyncInfo_OldIDRevisionJSON(t *testing.T) {
	got := ParseCPSyncInfo(`{"id":"apim-1","revision":"rev-1"}`)
	assert.Equal(t, CPSyncInfoData{ID: "apim-1", Revision: "rev-1"}, got)
}

func TestParseCPSyncInfo_OldPlainErrorText(t *testing.T) {
	got := ParseCPSyncInfo("API import failed with status 409: Duplicate API context")
	assert.Equal(t, "API import failed with status 409: Duplicate API context", got.Error)
	assert.Empty(t, got.ID, "old failure text carries no id")
	assert.False(t, got.Permanent, "old rows were never permanent")
}

func TestParseCPSyncInfo_JSONThatIsNotAnObject(t *testing.T) {
	// A bare JSON string or array is not a cp_sync_info document; it is kept as text.
	assert.Equal(t, `["x"]`, ParseCPSyncInfo(`["x"]`).Error)
}

func TestCPSyncInfo_EncodeParseRoundTrip(t *testing.T) {
	in := CPSyncInfoData{
		ID: "apim-2", Revision: "rev-2",
		PreviousID: "apim-1", PreviousRevision: "rev-1",
		Error: "boom", Permanent: true, PreviousError: "cannot undeploy",
	}
	assert.Equal(t, in, ParseCPSyncInfo(in.Encode()))
}

func TestCPSyncInfo_EncodeOmitsEmptyFields(t *testing.T) {
	assert.Equal(t, "{}", CPSyncInfoData{}.Encode())
	assert.JSONEq(t, `{"id":"a","revision":"r"}`, CPSyncInfoData{ID: "a", Revision: "r"}.Encode())
}

// A controller from before this change reads cp_sync_info as map[string]string and
// returns nothing if any value is not a string, so every value must stay a string.
func TestCPSyncInfo_EncodeStaysReadableByOldController(t *testing.T) {
	encoded := CPSyncInfoData{ID: "a", Revision: "r", PreviousID: "p", Error: "e", Permanent: true}.Encode()

	var old map[string]string
	require.NoError(t, json.Unmarshal([]byte(encoded), &old))
	assert.Equal(t, "a", old["id"])
	assert.Equal(t, "r", old["revision"])
}

func TestCPSyncInfo_ErrorIsTruncated(t *testing.T) {
	long := strings.Repeat("é", 5000) // multi-byte: the cut must not split a rune
	encoded := CPSyncInfoData{ID: "a", Error: long}.Encode()
	got := ParseCPSyncInfo(encoded)
	assert.LessOrEqual(t, len(got.Error), maxCPSyncErrorLen)
	assert.True(t, strings.HasPrefix(long, got.Error))
	assert.Equal(t, "a", got.ID)
}

func TestGetContextTemplate(t *testing.T) {
	mk := func(ctx, version string) *StoredConfig {
		return &StoredConfig{Version: version, SourceConfiguration: api.RestAPI{Spec: api.APIConfigData{Context: ctx}}}
	}

	tmpl, err := mk("/shop/$version", "v2").GetContextTemplate()
	require.NoError(t, err)
	assert.Equal(t, "/shop/{version}", tmpl, "$version becomes the APIM placeholder, not the version")

	resolved, err := mk("/shop/$version", "v2").GetContext()
	require.NoError(t, err)
	assert.Equal(t, "/shop/v2", resolved, "GetContext stays the routing value")

	plain, err := mk("/shop/v2", "v2.0.0").GetContextTemplate()
	require.NoError(t, err)
	assert.Equal(t, "/shop/v2", plain, "a plain context is left alone")

	_, err = (&StoredConfig{SourceConfiguration: "nope"}).GetContextTemplate()
	assert.Error(t, err)
}

func TestCPSyncInfo_ErrorTextIsCutOnARuneBoundary(t *testing.T) {
	// 1023 one-byte characters followed by a two-byte one: the limit falls inside the last character.
	long := strings.Repeat("a", maxCPSyncErrorLen-1) + "é" + "tail"

	got := ParseCPSyncInfo(CPSyncInfoData{ID: "apim-1", Error: long}.Encode())

	assert.Equal(t, strings.Repeat("a", maxCPSyncErrorLen-1), got.Error, "the split character is dropped, not half kept")
	assert.True(t, utf8.ValidString(got.Error))
}
