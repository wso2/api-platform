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
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/errors"
	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/goenv"
	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/types"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// builderMark is the comment on the replace directives that the builder adds, for packed policies
// and for filePath policies.
const builderMark = "// added by the gateway builder"

// runGoModTidy resolves the module graph, so that go.mod lists every module the build uses.
var runGoModTidy = func(ctx context.Context, dir string) (stderr []byte, err error) {
	cmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	cmd.Dir = dir
	cmd.Env = goenv.WithToolchain(cmd.Environ())
	var buf bytes.Buffer
	cmd.Stderr = &buf
	err = cmd.Run()
	return buf.Bytes(), err
}

// ReplacePatchedModules lets the go command find the packed policies. It runs before the first
// 'go get', because a public policy may require a version that only exists as a packed copy.
//
// Each replace directive covers the packed version only. It has no effect until the build selects
// that version, so a newer version that any policy requires still wins.
//
// Directives that an earlier build of the same source added are removed first, also when no policy
// is packed any more. A module that the operator replaces with a local copy is left alone.
func ReplacePatchedModules(srcDir string, policies, patched []*types.DiscoveredPolicy) error {
	modFile, err := readGoMod(srcDir)
	if err != nil {
		return err
	}

	required := requiredVersions(modFile)
	changed := false
	replaced := make(map[string]bool)
	for _, r := range slices.Clone(modFile.Replace) {
		old := r.Old // DropReplace clears r
		if !slices.ContainsFunc(r.Syntax.Suffix, func(c modfile.Comment) bool { return c.Token == builderMark }) {
			replaced[old.Path] = true
			continue
		}
		if err := modFile.DropReplace(old.Path, old.Version); err != nil {
			return errors.NewGenerationError(fmt.Sprintf("failed to drop the replace directive for %s", old.Path), err)
		}
		// A requirement for the packed version, or the placeholder that go adds for a local copy, came
		// from that build too, so this one decides again.
		if v := required[old.Path]; v == old.Version || module.IsZeroPseudoVersion(v) {
			if err := modFile.DropRequire(old.Path); err != nil {
				return errors.NewGenerationError(fmt.Sprintf("failed to drop the requirement for %s", old.Path), err)
			}
		}
		changed = true
	}
	for _, p := range policies {
		if p.IsFilePathEntry && !p.IsPacked {
			replaced[p.GoModulePath] = true
		}
	}

	for _, p := range patched {
		if replaced[p.GoModulePath] {
			continue
		}
		relativePath, err := filepath.Rel(filepath.Dir(modFile.Syntax.Name), p.Path)
		if err != nil {
			return errors.NewGenerationError(fmt.Sprintf("failed to get relative path for %s", p.Name), err)
		}
		if filepath.IsLocal(relativePath) {
			relativePath = "./" + relativePath // go.mod reads a path without it as a module
		}
		if err := modFile.AddReplace(p.GoModulePath, p.Version, relativePath, ""); err != nil {
			return errors.NewGenerationError(fmt.Sprintf("failed to add replace directive for %s", p.Name), err)
		}
		markReplaces(modFile, p.GoModulePath)
		changed = true
	}
	if !changed {
		return nil
	}
	return writeGoMod(modFile)
}

// RequirePatchedModules makes the build select the packed policies. It runs after 'go get':
//   - a packed policy that discovery chose is required at its packed version
//   - a packed policy that is not in policies, but that another policy pulls in, is raised to its
//     packed version if the build would use an older one of the same major version
//
// The go command picks the highest required version, so a newer one is never lowered.
func RequirePatchedModules(srcDir string, policies, patched []*types.DiscoveredPolicy) error {
	listed := make(map[string]bool)
	for _, p := range policies {
		listed[p.GoModulePath] = true
	}
	var chosen, indirect []*types.DiscoveredPolicy
	for _, p := range patched {
		switch {
		case slices.Contains(policies, p):
			chosen = append(chosen, p)
		case !listed[p.GoModulePath]:
			indirect = append(indirect, p)
		}
	}

	if _, err := raiseRequirements(srcDir, chosen, false); err != nil || len(indirect) == 0 {
		return err
	}
	// Raising one policy can pull in another, so resolve again until nothing changes. Every round
	// raises at least one policy for good.
	for raised := true; raised; {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		stderr, err := runGoModTidy(ctx, srcDir)
		cancel()
		if err != nil {
			return errors.NewGenerationError(fmt.Sprintf("go mod tidy failed: %s", stderr), err)
		}
		if raised, err = raiseRequirements(srcDir, indirect, true); err != nil {
			return err
		}
	}
	return nil
}

// raiseRequirements raises the go.mod requirement of each policy to its own version and reports
// whether it changed any. With onlyUsed, it skips policies that the build does not use or uses in
// another major version.
func raiseRequirements(srcDir string, policies []*types.DiscoveredPolicy, onlyUsed bool) (bool, error) {
	if len(policies) == 0 {
		return false, nil
	}
	modFile, err := readGoMod(srcDir)
	if err != nil {
		return false, err
	}
	required := requiredVersions(modFile)

	raised := false
	for _, p := range policies {
		v := required[p.GoModulePath]
		if onlyUsed && (v == "" || semver.Major(v) != semver.Major(p.Version)) {
			continue
		}
		// The operator replaces this module. Raising it could take their copy out of the build. A
		// directive for the packed version, theirs or the builder's, needs the requirement instead.
		if slices.ContainsFunc(modFile.Replace, func(r *modfile.Replace) bool {
			return r.Old.Path == p.GoModulePath && r.Old.Version != p.Version
		}) {
			slog.Warn("Patched policy not used: go.mod replaces the module",
				"name", p.Name, "patched", p.Version, "phase", "generation")
			continue
		}
		if diff := semver.Compare(v, p.Version); diff >= 0 {
			if diff > 0 {
				slog.Warn("Patched policy not used: the build needs a newer version",
					"name", p.Name, "required", v, "patched", p.Version, "phase", "generation")
			}
			continue
		}
		if err := modFile.AddRequire(p.GoModulePath, p.Version); err != nil {
			return false, errors.NewGenerationError(fmt.Sprintf("failed to require %s", p.Name), err)
		}
		slog.Info("Requiring the patched policy packed with the builder",
			"name", p.Name, "required", v, "patched", p.Version, "phase", "generation")
		raised = true
	}
	if !raised {
		return false, nil
	}
	return true, writeGoMod(modFile)
}

// markReplaces marks the replace directives of a module as added by the builder.
func markReplaces(modFile *modfile.File, modulePath string) {
	for _, r := range modFile.Replace {
		if r.Old.Path == modulePath {
			r.Syntax.Suffix = []modfile.Comment{{Token: builderMark, Suffix: true}}
		}
	}
}

// requiredVersions returns the required version of each module in go.mod.
func requiredVersions(modFile *modfile.File) map[string]string {
	required := make(map[string]string)
	for _, r := range modFile.Require {
		required[r.Mod.Path] = r.Mod.Version
	}
	return required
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
