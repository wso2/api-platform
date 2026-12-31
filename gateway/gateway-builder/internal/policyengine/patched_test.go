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
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-builder/internal/testutils"
	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/types"
)

const (
	topModule    = "github.com/example/policies/top"
	sharedModule = "github.com/example/policies/shared"
	packedShared = "v1.7.2"
)

// policySource creates a policy module. With a version, it imports the shared policy and requires
// that version of it.
func policySource(t *testing.T, modulePath, sharedVersion string) string {
	t.Helper()
	dir := t.TempDir()
	goMod, source := "module "+modulePath+"\n\ngo 1.26\n", "package policy\n\nconst Name = \"policy\"\n"
	if sharedVersion != "" {
		goMod += "\nrequire " + sharedModule + " " + sharedVersion + "\n"
		source = "package policy\n\nimport shared \"" + sharedModule + "\"\n\nconst Name = shared.Name\n"
	}
	testutils.WriteFile(t, filepath.Join(dir, "go.mod"), goMod)
	testutils.WriteFile(t, filepath.Join(dir, "policy.go"), source)
	return dir
}

// resolve runs the go.mod steps of a build, as main does, and returns what the build compiles for
// the shared policy: "<version>", "<version> packed", "<version> own", or "" if it is not used.
func resolve(t *testing.T, engine string, policies, patched []*types.DiscoveredPolicy) string {
	t.Helper()
	imports := ""
	for _, p := range policies {
		imports += "import _ \"" + p.GoModulePath + "\"\n"
	}
	testutils.WriteFile(t, filepath.Join(engine, "main.go"), "package main\n\n"+imports+"\nfunc main() {}\n")

	require.NoError(t, ReplacePatchedModules(engine, policies, patched))
	require.NoError(t, UpdateGoMod(engine, policies))
	require.NoError(t, RequirePatchedModules(engine, policies, patched))

	run := func(args ...string) string {
		cmd := exec.Command("go", args...)
		cmd.Dir = engine
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	run("mod", "tidy")
	run("build", "-o", os.DevNull, ".")
	version, dir, replaced := strings.Cut(run("list", "-m", "-f",
		"{{if eq .Path \""+sharedModule+"\"}}{{.Version}}{{with .Replace}} {{.Dir}}{{end}}{{end}}", "all"), " ")
	if !replaced {
		return version
	}
	for _, p := range patched {
		if same, err := filepath.EvalSymlinks(p.Path); err == nil && (dir == p.Path || dir == same) {
			return version + " packed"
		}
	}
	return version + " own"
}

// The shared policy is packed as v1.7.2. Public has v0.9.0, v1.4.0, v1.7.1 and v1.8.0 of it.
func TestPatchedModules_VersionInTheBuild(t *testing.T) {
	remote := func(version string) *types.DiscoveredPolicy {
		return testutils.NewRemoteDiscoveredPolicy("shared", version, sharedModule, version)
	}
	for name, tc := range map[string]struct {
		topNeeds string                  // version of shared that the policy "top" requires
		topLocal bool                    // top is a filePath policy, not a public one
		shared   *types.DiscoveredPolicy // shared as chosen by discovery, if build.yaml lists it
		packed   bool                    // discovery chose the packed copy
		want     string
	}{
		"listed, chosen packed":                      {topNeeds: "v1.4.0", packed: true, want: "v1.7.2 packed"},
		"listed, public policy needs packed version": {topNeeds: "v1.7.2", packed: true, want: "v1.7.2 packed"},
		"listed, public policy needs a newer one":    {topNeeds: "v1.8.0", packed: true, want: "v1.8.0"},
		"listed, chosen public":                      {topNeeds: "v1.4.0", shared: remote("v1.8.0"), want: "v1.8.0"},
		"listed, chosen older public":                {topNeeds: "v1.4.0", shared: remote("v1.7.1"), want: "v1.7.1"},
		"indirect, older one needed":                 {topNeeds: "v1.4.0", want: "v1.7.2 packed"},
		"indirect, packed version needed":            {topNeeds: "v1.7.2", want: "v1.7.2 packed"},
		"indirect, newer one needed":                 {topNeeds: "v1.8.0", want: "v1.8.0"},
		"indirect, another major needed":             {topNeeds: "v0.9.0", want: "v0.9.0"},
		"local policy needs an older one":            {topNeeds: "v1.4.0", topLocal: true, want: "v1.7.2 packed"},
		"local policy needs a newer one":             {topNeeds: "v1.8.0", topLocal: true, want: "v1.8.0"},
		"not used":                                   {want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			proxy := testutils.NewModuleProxy(t)
			for _, version := range []string{"v0.9.0", "v1.4.0", "v1.7.1", "v1.8.0"} {
				proxy.Add(t, version, policySource(t, sharedModule, ""))
			}
			source := policySource(t, topModule, tc.topNeeds)
			top := testutils.NewLocalDiscoveredPolicy("top", "v1.0.0", source, topModule)
			if !tc.topLocal {
				proxy.Add(t, "v1.0.0", source)
				top = testutils.NewRemoteDiscoveredPolicy("top", "v1.0.0", topModule, "v1.0.0")
			}
			packed := testutils.NewLocalDiscoveredPolicy("shared", packedShared, policySource(t, sharedModule, ""), sharedModule)
			packed.IsPacked = true
			policies := []*types.DiscoveredPolicy{top}
			if tc.packed {
				policies = append(policies, packed)
			} else if tc.shared != nil {
				policies = append(policies, tc.shared)
			}
			patched := []*types.DiscoveredPolicy{packed}

			engine := t.TempDir()
			testutils.WriteGoModWithVersion(t, engine, "example.com/engine", "1.26")
			assert.Equal(t, tc.want, resolve(t, engine, policies, patched))
			assert.Equal(t, tc.want, resolve(t, engine, policies, patched), "a second build of the same source")

			// The same source, after the policy was taken off the list or the feature was turned off.
			if !tc.packed && tc.topNeeds != packedShared {
				want := tc.topNeeds
				if tc.shared != nil {
					want = tc.shared.Version
				}
				assert.Equal(t, want, resolve(t, engine, policies, nil), "nothing packed any more")
			}
		})
	}
}

// What the operator wrote in go.mod stays in effect, on the first build and on the next one.
func TestPatchedModules_KeepsOperatorGoMod(t *testing.T) {
	for name, tc := range map[string]struct {
		goMod string // OWN stands for the folder of the operator's copy of shared
		want  string
	}{
		"newer version required":           {"require " + sharedModule + " v1.8.0", "v1.8.0"},
		"every version replaced":           {"replace " + sharedModule + " => OWN", "v1.4.0 own"},
		"the version in use replaced":      {"replace " + sharedModule + " v1.4.0 => OWN", "v1.4.0 own"},
		"the packed version replaced":      {"replace " + sharedModule + " v1.7.2 => OWN", "v1.7.2 own"},
		"older version required, no other": {"require " + sharedModule + " v1.7.1", "v1.7.2 packed"},
	} {
		t.Run(name, func(t *testing.T) {
			proxy := testutils.NewModuleProxy(t)
			for _, version := range []string{"v1.4.0", "v1.7.1", "v1.8.0"} {
				proxy.Add(t, version, policySource(t, sharedModule, ""))
			}
			proxy.Add(t, "v1.0.0", policySource(t, topModule, "v1.4.0"))
			packed := testutils.NewLocalDiscoveredPolicy("shared", packedShared, policySource(t, sharedModule, ""), sharedModule)
			packed.IsPacked = true
			policies := []*types.DiscoveredPolicy{testutils.NewRemoteDiscoveredPolicy("top", "v1.0.0", topModule, "v1.0.0")}
			patched := []*types.DiscoveredPolicy{packed}

			engine := t.TempDir()
			testutils.WriteFile(t, filepath.Join(engine, "go.mod"), "module example.com/engine\n\ngo 1.26\n\n"+
				strings.ReplaceAll(tc.goMod, "OWN", policySource(t, sharedModule, ""))+"\n")
			assert.Equal(t, tc.want, resolve(t, engine, policies, patched))
			assert.Equal(t, tc.want, resolve(t, engine, policies, patched), "a second build of the same source")
		})
	}
}

// The operator's own copy of a packed policy, listed in build.yaml with a filePath, wins, but only
// while build.yaml lists it.
func TestPatchedModules_OwnCopy(t *testing.T) {
	proxy := testutils.NewModuleProxy(t)
	proxy.Add(t, "v1.0.0", policySource(t, topModule, "v1.4.0"))
	proxy.Add(t, "v1.4.0", policySource(t, sharedModule, ""))
	packed := testutils.NewLocalDiscoveredPolicy("shared", packedShared, policySource(t, sharedModule, ""), sharedModule)
	packed.IsPacked = true
	top := testutils.NewRemoteDiscoveredPolicy("top", "v1.0.0", topModule, "v1.0.0")
	own := testutils.NewLocalDiscoveredPolicy("shared", "v1.0.0", policySource(t, sharedModule, ""), sharedModule)
	public := testutils.NewRemoteDiscoveredPolicy("shared", "v1.4.0", sharedModule, "v1.4.0")
	patched := []*types.DiscoveredPolicy{packed}
	engine := t.TempDir()
	testutils.WriteGoModWithVersion(t, engine, "example.com/engine", "1.26")
	assert.Regexp(t, " own$", resolve(t, engine, []*types.DiscoveredPolicy{top, own}, patched))
	assert.Equal(t, "v1.7.2 packed", resolve(t, engine, []*types.DiscoveredPolicy{top, packed}, patched), "then the packed copy")
	assert.Regexp(t, " own$", resolve(t, engine, []*types.DiscoveredPolicy{top, own}, patched), "back to the own copy")
	assert.Equal(t, "v1.4.0", resolve(t, engine, []*types.DiscoveredPolicy{top, public}, nil), "then the public one")
	// Nothing else requires the module here, so go.mod held a placeholder version for the own copy.
	assert.Regexp(t, " own$", resolve(t, engine, []*types.DiscoveredPolicy{own}, patched), "only the own copy")
	assert.Equal(t, "v1.7.2 packed", resolve(t, engine, []*types.DiscoveredPolicy{packed}, patched), "only the packed copy")
}

// A public policy may need a module that exists only as the operator's local copy.
func TestUpdateGoMod_LocalCopyBeforeDownload(t *testing.T) {
	proxy := testutils.NewModuleProxy(t)
	proxy.Add(t, "v1.0.0", policySource(t, topModule, "v1.4.0"))
	top := testutils.NewRemoteDiscoveredPolicy("top", "v1.0.0", topModule, "v1.0.0")
	own := testutils.NewLocalDiscoveredPolicy("shared", "v1.0.0", policySource(t, sharedModule, ""), sharedModule)

	engine := t.TempDir()
	testutils.WriteGoModWithVersion(t, engine, "example.com/engine", "1.26")
	assert.Regexp(t, " own$", resolve(t, engine, []*types.DiscoveredPolicy{top, own}, nil), "clean source")

	engine = t.TempDir()
	testutils.WriteGoModWithVersion(t, engine, "example.com/engine", "1.26")
	assert.Regexp(t, " own$", resolve(t, engine, []*types.DiscoveredPolicy{own}, nil))
	assert.Regexp(t, " own$", resolve(t, engine, []*types.DiscoveredPolicy{top, own}, nil), "public policy added later")
}

// A cleanup must touch only the lines that the builder added.
func TestReplacePatchedModules_KeepsOtherReplaces(t *testing.T) {
	const own = `module example.com/engine

go 1.26

require example.com/own v0.0.0-00010101000000-000000000000

replace example.com/common => ../common

replace example.com/fork => example.com/other v1.0.0

replace example.com/own => ../own
`
	dir := t.TempDir()
	goMod := filepath.Join(dir, "go.mod")
	testutils.WriteFile(t, goMod, own)
	read := func() string {
		data, err := os.ReadFile(goMod)
		require.NoError(t, err)
		return string(data)
	}
	packed := testutils.NewLocalDiscoveredPolicy("shared", packedShared, filepath.Join(dir, "packed", "shared"), sharedModule)
	packed.IsPacked = true

	require.NoError(t, ReplacePatchedModules(dir, nil, []*types.DiscoveredPolicy{packed}))
	assert.Equal(t, own+"\nreplace "+sharedModule+" v1.7.2 => ./packed/shared "+builderMark+"\n", read())
	require.NoError(t, ReplacePatchedModules(dir, nil, nil))
	assert.Equal(t, own, read())
}
