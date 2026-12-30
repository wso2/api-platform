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

package testutils

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/zip"
)

// ModuleProxy is a local folder that the go command uses in place of the public repo.
type ModuleProxy struct {
	dir string
}

// NewModuleProxy makes the go command find only the modules added to the returned proxy. No
// network is used, and the developer's own module cache is not touched.
func NewModuleProxy(t *testing.T) *ModuleProxy {
	t.Helper()
	// Not t.TempDir: its path contains the test name, and a comma there would split GOPROXY.
	dir, err := os.MkdirTemp("", "public-policies-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	for key, value := range map[string]string{
		"GOENV":      "off", // ignore settings the developer saved with go env -w
		"GOWORK":     "off",
		"GOPROXY":    "file://" + filepath.ToSlash(dir),
		"GOPRIVATE":  "",
		"GONOPROXY":  "",
		"GOSUMDB":    "off",
		"GOMODCACHE": t.TempDir(),
		"GOFLAGS":    "-modcacherw", // lets the test remove the cache
	} {
		t.Setenv(key, value)
	}
	return &ModuleProxy{dir: dir}
}

// Add serves the module in sourceDir as the given version. Its path is the one in its go.mod.
func (p *ModuleProxy) Add(t *testing.T, version, sourceDir string) {
	t.Helper()
	goMod, err := os.ReadFile(filepath.Join(sourceDir, "go.mod"))
	require.NoError(t, err)
	modulePath := modfile.ModulePath(goMod)
	served := filepath.Join(p.dir, modulePath, "@v")
	require.NoError(t, os.MkdirAll(served, 0750))

	list, err := os.OpenFile(filepath.Join(served, "list"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	require.NoError(t, err)
	_, err = fmt.Fprintln(list, version)
	require.NoError(t, err)
	require.NoError(t, list.Close())

	WriteFile(t, filepath.Join(served, version+".mod"), string(goMod))
	WriteFile(t, filepath.Join(served, version+".info"), fmt.Sprintf(`{"Version":%q}`, version))
	archive, err := os.Create(filepath.Join(served, version+".zip"))
	require.NoError(t, err)
	require.NoError(t, zip.CreateFromDir(archive, module.Version{Path: modulePath, Version: version}, sourceDir))
	require.NoError(t, archive.Close())
}

// ServePublicPolicy makes the go command find only the given versions of the module
// github.com/example/policies/<name>.
func ServePublicPolicy(t *testing.T, name string, versions ...string) {
	t.Helper()
	proxy := NewModuleProxy(t)
	for _, version := range versions {
		proxy.Add(t, version, CreatePolicyWithDefinition(t, t.TempDir(), name, version))
	}
}
