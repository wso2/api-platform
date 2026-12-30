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
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/errors"
	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/types"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// DropPatchedReplaces removes the replace directives that an earlier build of the same source left
// in go.mod for packed policies. Without this the packed copy would still be compiled after the
// build chose the public policy. listPath is the patched policies list; the packed policies are in
// its folder.
func DropPatchedReplaces(srcDir, listPath string) error {
	if listPath == "" {
		return nil
	}
	packedDir, err := filepath.Abs(filepath.Dir(listPath))
	if err != nil {
		return errors.NewGenerationError("failed to resolve the patched policies folder", err)
	}
	modFile, err := readGoMod(srcDir)
	if err != nil {
		return err
	}

	dropped := false
	for _, r := range slices.Clone(modFile.Replace) {
		target := r.New.Path
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(modFile.Syntax.Name), target)
		}
		if rel, err := filepath.Rel(packedDir, target); r.New.Version != "" || err != nil || !filepath.IsLocal(rel) {
			continue
		}
		old := r.Old // DropReplace clears r
		if err := modFile.DropReplace(old.Path, old.Version); err != nil {
			return errors.NewGenerationError(fmt.Sprintf("failed to drop the replace directive for %s", old.Path), err)
		}
		// go mod tidy gave the replaced module a placeholder version that cannot be downloaded.
		if err := modFile.DropRequire(old.Path); err != nil {
			return errors.NewGenerationError(fmt.Sprintf("failed to drop the requirement for %s", old.Path), err)
		}
		dropped = true
	}
	if !dropped {
		return nil
	}
	return writeGoMod(modFile)
}

// ReplacePatchedModules points go.mod at the packed copy of every patched policy that is not in
// policies but may be pulled in by another policy. For the ones in policies, discovery already
// chose between the packed copy and the public one.
//
// A module is left alone when go.mod already replaces it, or already requires a newer version
// or another major version than the packed one.
func ReplacePatchedModules(srcDir string, policies, patched []*types.DiscoveredPolicy) error {
	if len(patched) == 0 {
		return nil
	}
	modFile, err := readGoMod(srcDir)
	if err != nil {
		return err
	}

	decided := make(map[string]bool)
	for _, p := range policies {
		decided[p.GoModulePath] = true
	}
	for _, r := range modFile.Replace {
		decided[r.Old.Path] = true
	}
	required := make(map[string]string)
	for _, r := range modFile.Require {
		required[r.Mod.Path] = r.Mod.Version
	}

	for _, p := range patched {
		if decided[p.GoModulePath] {
			continue
		}
		if v := required[p.GoModulePath]; v != "" &&
			(semver.Major(v) != semver.Major(p.Version) || semver.Compare(v, p.Version) > 0) {
			slog.Warn("Patched policy not used: the build needs another version",
				"name", p.Name, "required", v, "patched", p.Version, "phase", "generation")
			continue
		}

		relativePath, err := filepath.Rel(filepath.Dir(modFile.Syntax.Name), p.Path)
		if err != nil {
			return errors.NewGenerationError(fmt.Sprintf("failed to get relative path for %s", p.Name), err)
		}
		if err := modFile.AddReplace(p.GoModulePath, "", relativePath, ""); err != nil {
			return errors.NewGenerationError(fmt.Sprintf("failed to add replace directive for %s", p.Name), err)
		}
		slog.Info("Patched policy will be used if another policy pulls it in",
			"name", p.Name, "version", p.Version, "phase", "generation")
	}
	return writeGoMod(modFile)
}

// readGoMod parses the go.mod in srcDir. The result carries its absolute path in Syntax.Name.
func readGoMod(srcDir string) (*modfile.File, error) {
	goModPath, err := filepath.Abs(filepath.Join(srcDir, "go.mod"))
	if err != nil {
		return nil, errors.NewGenerationError("failed to resolve go.mod path", err)
	}
	data, err := os.ReadFile(goModPath)
	if err != nil {
		return nil, errors.NewGenerationError("failed to read go.mod", err)
	}
	modFile, err := modfile.Parse(goModPath, data, nil)
	if err != nil {
		return nil, errors.NewGenerationError("failed to parse go.mod", err)
	}
	return modFile, nil
}

// writeGoMod saves a file read by readGoMod.
func writeGoMod(modFile *modfile.File) error {
	modFile.Cleanup()
	formatted, err := modFile.Format()
	if err != nil {
		return errors.NewGenerationError("failed to format go.mod", err)
	}
	if err := os.WriteFile(modFile.Syntax.Name, formatted, 0600); err != nil {
		return errors.NewGenerationError("failed to write go.mod", err)
	}
	return nil
}
