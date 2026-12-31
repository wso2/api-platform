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
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/errors"
	"github.com/wso2/api-platform/gateway/gateway-builder/pkg/types"
	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"
)

// patchedPolicyList is patched-policies.yaml: the policies packed with the builder.
type patchedPolicyList struct {
	Version  string `yaml:"version"`
	Policies []struct {
		Name     string `yaml:"name"`
		Version  string `yaml:"version"`
		FilePath string `yaml:"filePath"`
	} `yaml:"policies"`
}

// LoadPatchedPolicies reads the packed policies. discoverGomodulePolicy decides when one is used
// instead of the public policy. The list may be empty, but a missing list or a packed policy that
// cannot be used is an error: ignoring it would build another version than intended. An empty path
// turns the feature off.
func LoadPatchedPolicies(listPath string) ([]*types.DiscoveredPolicy, error) {
	if listPath == "" {
		slog.Warn("Patched policies are turned off", "phase", "discovery")
		return nil, nil
	}
	listPath, err := filepath.Abs(listPath)
	if err != nil {
		return nil, errors.NewDiscoveryError("failed to resolve patched policies list path", err)
	}
	data, err := os.ReadFile(listPath)
	if err != nil {
		return nil, errors.NewDiscoveryError(fmt.Sprintf("failed to read patched policies list: %s", listPath), err)
	}

	var list patchedPolicyList
	if err := yaml.Unmarshal(data, &list); err != nil {
		return nil, errors.NewDiscoveryError(fmt.Sprintf("failed to parse patched policies list: %s", listPath), err)
	}
	if list.Version != SupportedBuildFileVersion {
		return nil, errors.NewDiscoveryError(
			fmt.Sprintf("unsupported patched policies list version: %q (supported: %s)", list.Version, SupportedBuildFileVersion), nil)
	}

	patched := make([]*types.DiscoveredPolicy, 0, len(list.Policies))
	seen := make(map[string]bool)
	for _, item := range list.Policies {
		if item.Name == "" || item.FilePath == "" || !semver.IsValid(item.Version) {
			return nil, errors.NewDiscoveryError(
				fmt.Sprintf("patched policy %q needs a name, a filePath and a version such as v1.2.3", item.Name), nil)
		}

		policy, err := discoverGoPolicy(types.BuildEntry{Name: item.Name, FilePath: item.FilePath}, filepath.Dir(listPath))
		if err != nil {
			return nil, err
		}
		if policy.Version != item.Version {
			return nil, errors.NewDiscoveryError(
				fmt.Sprintf("patched policy %s is listed as %s but its definition says %s", item.Name, item.Version, policy.Version), nil)
		}
		if seen[policy.GoModulePath] {
			return nil, errors.NewDiscoveryError(fmt.Sprintf("patched policy %s is listed twice", policy.GoModulePath), nil)
		}
		seen[policy.GoModulePath] = true
		policy.IsPacked = true
		patched = append(patched, policy)
	}
	return patched, nil
}

// discoverGomodulePolicy returns the policy for a gomodule entry: the highest version that matches
// the request, from the public repo or packed with the builder. The packed copy wins a tie.
func discoverGomodulePolicy(entry types.BuildEntry, baseDir string, patched []*types.DiscoveredPolicy) (*types.DiscoveredPolicy, error) {
	modulePath, version, _ := strings.Cut(entry.Gomodule, "@")
	i := slices.IndexFunc(patched, func(p *types.DiscoveredPolicy) bool { return p.GoModulePath == modulePath })
	if i < 0 {
		return discoverGoPolicy(entry, baseDir)
	}
	p := patched[i]

	if !matchesRequest(version, p.Version) {
		slog.Warn("Patched policy not used: the build file asks for another version",
			"name", p.Name, "requested", version, "patched", p.Version, "phase", "discovery")
		return discoverGoPolicy(entry, baseDir)
	}

	// A request for exactly the packed version needs no lookup.
	newestPublic := ""
	if version != p.Version {
		public, err := discoverGoPolicy(entry, baseDir)
		if err != nil {
			return nil, err
		}
		if semver.Compare(public.GoModuleVersion, p.Version) > 0 {
			slog.Warn("Patched policy not used: public has a newer version",
				"name", p.Name, "requested", version, "patched", p.Version, "public", public.GoModuleVersion, "phase", "discovery")
			return public, nil
		}
		newestPublic = public.GoModuleVersion
	}

	if entry.Name != p.Name {
		return nil, errors.NewDiscoveryError(
			fmt.Sprintf("policy name mismatch: build file declares '%s' but %s is '%s'",
				entry.Name, entry.Gomodule, p.Name), nil)
	}
	slog.Info("Using the patched policy packed with the builder",
		"name", p.Name, "requested", version, "patched", p.Version, "public", newestPublic, "phase", "discovery")
	return p, nil
}

// matchesRequest reports whether version satisfies the version part of a gomodule entry: "latest",
// a major version (v1), a minor version (v1.6) or an exact version (v1.6.1).
func matchesRequest(request, version string) bool {
	return request == "latest" || request == version ||
		request == semver.Major(version) || request == semver.MajorMinor(version)
}
