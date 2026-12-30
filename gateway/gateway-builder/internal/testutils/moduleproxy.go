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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/mod/module"
	"golang.org/x/mod/zip"
)

// ServePublicPolicy makes the go command find only the given versions of the module
// github.com/example/policies/<name>, from a local folder in place of the public repo. No network
// is used, and the developer's own module cache is not touched.
func ServePublicPolicy(t *testing.T, name string, versions ...string) {
	t.Helper()
	modulePath := "github.com/example/policies/" + name
	// Not t.TempDir: its path contains the test name, and a comma there would split GOPROXY.
	proxy, err := os.MkdirTemp("", "public-policies-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(proxy) })
	served := filepath.Join(proxy, modulePath, "@v")
	CreateDir(t, served)
	WriteFile(t, filepath.Join(served, "list"), strings.Join(versions, "\n")+"\n")

	for _, version := range versions {
		source := CreatePolicyWithDefinition(t, t.TempDir(), name, version)
		goMod, err := os.ReadFile(filepath.Join(source, "go.mod"))
		require.NoError(t, err)
		WriteFile(t, filepath.Join(served, version+".mod"), string(goMod))
		WriteFile(t, filepath.Join(served, version+".info"), fmt.Sprintf(`{"Version":%q}`, version))

		archive, err := os.Create(filepath.Join(served, version+".zip"))
		require.NoError(t, err)
		require.NoError(t, zip.CreateFromDir(archive, module.Version{Path: modulePath, Version: version}, source))
		require.NoError(t, archive.Close())
	}

	for key, value := range map[string]string{
		"GOENV":      "off", // ignore settings the developer saved with go env -w
		"GOPROXY":    "file://" + filepath.ToSlash(proxy),
		"GOPRIVATE":  "",
		"GONOPROXY":  "",
		"GOSUMDB":    "off",
		"GOMODCACHE": t.TempDir(),
		"GOFLAGS":    "-modcacherw", // lets the test remove the cache
	} {
		t.Setenv(key, value)
	}
}
