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

package discovery

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-builder/internal/testutils"
)

// writePatchedList creates one packed policy and a list with the given body.
func writePatchedList(t *testing.T, list string) string {
	t.Helper()
	dir := t.TempDir()
	testutils.CreatePolicyWithDefinition(t, dir, "example", "v1.7.2")
	path := filepath.Join(dir, "patched-policies.yaml")
	testutils.WriteFile(t, path, list)
	return path
}

const exampleList = `version: v1
policies:
  - name: example
    version: v1.7.2
    filePath: ./policies/example/v1.7.2
`

func TestLoadPatchedPolicies(t *testing.T) {
	patched, err := LoadPatchedPolicies(writePatchedList(t, exampleList))
	require.NoError(t, err)
	require.Len(t, patched, 1)
	assert.Equal(t, "github.com/example/policies/example", patched[0].GoModulePath)
	assert.Equal(t, "v1.7.2", patched[0].Version)
	assert.True(t, patched[0].IsFilePathEntry)
}

func TestLoadPatchedPolicies_NothingPacked(t *testing.T) {
	for name, path := range map[string]string{
		"turned off": "",
		"empty list": writePatchedList(t, "version: v1\npolicies: []\n"),
	} {
		patched, err := LoadPatchedPolicies(path)
		require.NoError(t, err, name)
		assert.Empty(t, patched, name)
	}
}

func TestLoadPatchedPolicies_Refused(t *testing.T) {
	entry := "  - name: example\n    version: v1.7.2\n    filePath: ./policies/example/v1.7.2\n"
	for name, list := range map[string]string{
		"not YAML":           "version: [",
		"unknown version":    "version: v9\npolicies: []\n",
		"no version":         "version: v1\npolicies:\n  - name: example\n    filePath: ./policies/example/v1.7.2\n",
		"missing folder":     "version: v1\npolicies:\n  - name: example\n    version: v1.7.2\n    filePath: ./gone\n",
		"version mismatch":   "version: v1\npolicies:\n  - name: example\n    version: v1.7.3\n    filePath: ./policies/example/v1.7.2\n",
		"listed twice":       "version: v1\npolicies:\n" + entry + entry,
		"name not in policy": "version: v1\npolicies:\n  - name: cors\n    version: v1.7.2\n    filePath: ./policies/example/v1.7.2\n",
	} {
		_, err := LoadPatchedPolicies(writePatchedList(t, list))
		assert.Error(t, err, name)
	}
	_, err := LoadPatchedPolicies(filepath.Join(t.TempDir(), "none.yaml"))
	assert.Error(t, err, "missing list")
}

// The packed policy is example v1.7.2 in every case.
func TestDiscoverPolicies_PatchedOrPublic(t *testing.T) {
	for name, tc := range map[string]struct {
		request string
		public  []string
		want    string // version the build gets
		patched bool   // from the packed copy
	}{
		"major, public is older":               {"v1", []string{"v1.6.0", "v1.7.1"}, "v1.7.2", true},
		"major, public has the same version":   {"v1", []string{"v1.7.1", "v1.7.2"}, "v1.7.2", true},
		"major, public has a newer patch":      {"v1", []string{"v1.7.1", "v1.7.3"}, "v1.7.3", false},
		"major, public has a newer minor":      {"v1", []string{"v1.7.1", "v1.8.0"}, "v1.8.0", false},
		"major, patch 10 is above patch 2":     {"v1", []string{"v1.7.10"}, "v1.7.10", false},
		"minor, public is older":               {"v1.7", []string{"v1.7.1", "v1.8.0"}, "v1.7.2", true},
		"minor, public has a newer patch":      {"v1.7", []string{"v1.7.3", "v1.8.0"}, "v1.7.3", false},
		"another minor":                        {"v1.6", []string{"v1.6.0", "v1.6.4", "v1.7.1"}, "v1.6.4", false},
		"another major":                        {"v0", []string{"v0.9.0", "v1.7.1"}, "v0.9.0", false},
		"latest, public is older":              {"latest", []string{"v1.7.1"}, "v1.7.2", true},
		"latest, public is newer":              {"latest", []string{"v1.8.0"}, "v1.8.0", false},
		"exact older version":                  {"v1.7.1", []string{"v1.7.1"}, "v1.7.1", false},
		"exact newer version":                  {"v1.7.3", []string{"v1.7.3"}, "v1.7.3", false},
		"exact packed version, not in public":  {"v1.7.2", nil, "v1.7.2", true},
		"exact packed version, also in public": {"v1.7.2", []string{"v1.7.2"}, "v1.7.2", true},
	} {
		t.Run(name, func(t *testing.T) {
			testutils.ServePublicPolicy(t, "example", tc.public...)
			patched, err := LoadPatchedPolicies(writePatchedList(t, exampleList))
			require.NoError(t, err)

			policies, err := DiscoverPoliciesFromBuildFile(writeBuildFile(t, "example", tc.request), "", patched...)
			require.NoError(t, err)
			require.Len(t, policies, 1)
			assert.Equal(t, tc.want, policies[0].Version)
			assert.Equal(t, tc.patched, policies[0] == patched[0], "from the packed copy")
		})
	}
}

// Falling back to the packed copy would hide that public could not be checked.
func TestDiscoverPolicies_PublicLookupFails(t *testing.T) {
	testutils.ServePublicPolicy(t, "example")
	patched, err := LoadPatchedPolicies(writePatchedList(t, exampleList))
	require.NoError(t, err)

	_, err = DiscoverPoliciesFromBuildFile(writeBuildFile(t, "example", "v1"), "", patched...)
	assert.ErrorContains(t, err, "failed to resolve gomodule for example")
}

func TestDiscoverPolicies_PatchedNameMismatch(t *testing.T) {
	patched, err := LoadPatchedPolicies(writePatchedList(t, exampleList))
	require.NoError(t, err)

	_, err = DiscoverPoliciesFromBuildFile(writeBuildFile(t, "other-name", "v1.7.2"), "", patched...)
	assert.ErrorContains(t, err, "policy name mismatch")
}

// writeBuildFile creates a build file that asks for one version of the example module.
func writeBuildFile(t *testing.T, name, version string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "build.yaml")
	testutils.WriteFile(t, path, "version: v1\npolicies:\n  - name: "+name+
		"\n    gomodule: github.com/example/policies/example@"+version+"\n")
	return path
}

// A local policy in build.yaml is the operator's own and is never swapped.
func TestDiscoverPolicies_KeepsLocalPolicy(t *testing.T) {
	patched, err := LoadPatchedPolicies(writePatchedList(t, exampleList))
	require.NoError(t, err)

	dir := t.TempDir()
	own := testutils.CreatePolicyWithDefinition(t, dir, "example", "v1.0.0")
	buildFile := filepath.Join(dir, "build.yaml")
	testutils.WriteFile(t, buildFile, "version: v1\npolicies:\n  - name: example\n    filePath: ./policies/example/v1.0.0\n")
	policies, err := DiscoverPoliciesFromBuildFile(buildFile, "", patched...)
	require.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, own, policies[0].Path)
}
