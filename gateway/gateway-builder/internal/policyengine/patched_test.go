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

package policyengine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-builder/internal/testutils"
	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/types"
)

func TestReplacePatchedModules(t *testing.T) {
	const module = "github.com/example/policies/example"
	for name, tc := range map[string]struct {
		goMod    string
		replaced bool
	}{
		"not required yet":          {"", true},
		"older version required":    {"require " + module + " v1.4.0\n", true},
		"same version required":     {"require " + module + " v1.7.2\n", true},
		"newer version required":    {"require " + module + " v1.7.3\n", false},
		"another major required":    {"require " + module + " v0.9.0\n", false},
		"already replaced by build": {"replace " + module + " => ../own\n", false},
	} {
		dir := t.TempDir()
		packed := filepath.Join(dir, "packed", "example")
		patched := []*types.DiscoveredPolicy{testutils.NewLocalDiscoveredPolicy("example", "v1.7.2", packed, module)}
		goMod := filepath.Join(dir, "engine", "go.mod")
		require.NoError(t, os.MkdirAll(filepath.Dir(goMod), 0750))
		testutils.WriteFile(t, goMod, "module example.com/engine\n\ngo 1.26\n\n"+tc.goMod)

		require.NoError(t, ReplacePatchedModules(filepath.Dir(goMod), nil, patched), name)
		data, err := os.ReadFile(goMod)
		require.NoError(t, err)
		if tc.replaced {
			assert.Contains(t, string(data), module+" => ../packed/example", name)
		} else {
			assert.NotContains(t, string(data), "packed", name)
		}
	}
}

func TestReplacePatchedModules_NothingPacked(t *testing.T) {
	assert.NoError(t, ReplacePatchedModules(t.TempDir(), nil, nil))
}

// Discovery chose the older public version, so the newer packed copy must stay out.
func TestReplacePatchedModules_KeepsChosenPublicPolicy(t *testing.T) {
	const module = "github.com/example/policies/example"
	dir := t.TempDir()
	content := "module example.com/engine\n\ngo 1.26\n\nrequire " + module + " v1.6.0\n"
	testutils.WriteFile(t, filepath.Join(dir, "go.mod"), content)
	public := testutils.NewRemoteDiscoveredPolicy("example", "v1.6.0", module, "v1.6.0")
	packed := testutils.NewLocalDiscoveredPolicy("example", "v1.7.2", filepath.Join(dir, "packed", "example"), module)

	require.NoError(t, ReplacePatchedModules(dir, []*types.DiscoveredPolicy{public}, []*types.DiscoveredPolicy{packed}))
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	require.NoError(t, err)
	assert.Equal(t, content, string(data))
}

func TestDropPatchedReplaces(t *testing.T) {
	const before = `module example.com/engine

go 1.26

require (
	example.com/own v0.0.0-00010101000000-000000000000
	example.com/packed v0.0.0-00010101000000-000000000000
	example.com/public v1.2.0
)

replace example.com/common => ../common

replace example.com/fork => example.com/other v1.0.0

replace example.com/own => ../packed-policies-of-my-own/own

replace example.com/packed => ../packed/example
`
	const after = `module example.com/engine

go 1.26

require (
	example.com/own v0.0.0-00010101000000-000000000000
	example.com/public v1.2.0
)

replace example.com/common => ../common

replace example.com/fork => example.com/other v1.0.0

replace example.com/own => ../packed-policies-of-my-own/own
`
	dir := t.TempDir()
	goMod := filepath.Join(dir, "engine", "go.mod")
	require.NoError(t, os.MkdirAll(filepath.Dir(goMod), 0750))
	drop := func(listPath string) string {
		testutils.WriteFile(t, goMod, before)
		require.NoError(t, DropPatchedReplaces(filepath.Dir(goMod), listPath))
		data, err := os.ReadFile(goMod)
		require.NoError(t, err)
		return string(data)
	}

	// The packed folder itself is gone, as it is after the policy was taken off the list.
	assert.Equal(t, after, drop(filepath.Join(dir, "packed", "patched-policies.yaml")))
	assert.Equal(t, before, drop(filepath.Join(dir, "elsewhere", "patched-policies.yaml")), "nothing to drop")
	assert.Equal(t, before, drop(""), "patched policies turned off")
}
