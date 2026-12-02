/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package storage

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

const (
	migrationsDir = "../../../migrations/storage"
	// migration.yaml sits beside the two registries it orders: the schema
	// steps in storage/ and the config changelog in config/ are both keyed
	// by its release_order.
	releasesFile = "../../../migrations/migration.yaml"
	changelogDir = "../../../migrations/config"
)

// releaseChain reads gateway/migrations/migration.yaml, the declared order in
// which release steps are applied. Order is declared rather than sorted:
// release tags cannot be compared.
//
// Scanned for list items rather than unmarshalled: the file is a flat list of
// strings, and the scripts that write it read it the same way.
func releaseChain(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(releasesFile)
	assert.NilError(t, err)
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "- ") {
			continue // comment, blank line, or the release_order: header
		}
		if name := strings.TrimSpace(strings.TrimPrefix(line, "- ")); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// TestReleaseChainMatchesDirectories keeps migration.yaml and the step directories in
// agreement. A release promoted without being listed is skipped on upgrade; a
// release listed without a directory applies nothing. Both fail silently.
func TestReleaseChainMatchesDirectories(t *testing.T) {
	chain := releaseChain(t)
	assert.Assert(t, len(chain) > 0, "migration.yaml lists no releases")

	seen := map[string]bool{}
	for _, r := range chain {
		assert.Assert(t, !seen[r], "%s listed twice in migration.yaml", r)
		seen[r] = true
	}

	entries, err := os.ReadDir(migrationsDir)
	assert.NilError(t, err)
	// next/ is the release being built; everything else under storage/ is a
	// release directory. The config changelog lives in its own sibling
	// directory, so nothing here has to know about it.
	onDisk := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() && e.Name() != "next" {
			onDisk[e.Name()] = true
		}
	}

	// This test covers one direction: a directory that nothing lists is a step
	// nobody applies. The other direction - a listed release with no directory,
	// which is a promotion someone forgot - is TestEveryReleaseHasEveryDialect's,
	// since it has to read the directory anyway.
	var extra []string
	for d := range onDisk {
		if !seen[d] {
			extra = append(extra, d)
		}
	}
	sort.Strings(extra)
	assert.Assert(t, len(extra) == 0, "migration directories missing from migration.yaml: %v", extra)
}

// TestEveryReleaseHasEveryDialect catches a dialect forgotten in a release:
// one file per dialect, named for it, and all three present.
func TestEveryReleaseHasEveryDialect(t *testing.T) {
	for _, release := range append(releaseChain(t)[1:], "next") {
		entries, err := os.ReadDir(filepath.Join(migrationsDir, release))
		// Every promoted release has a directory, including one that changed no
		// schema: promote-migrations.sh creates it holding the three header-only
		// files, because an absent directory reads as a promotion someone forgot
		// rather than as "nothing changed". next/ is never deleted either, only
		// reset. So absent is a failure here, and half-present is too.
		assert.NilError(t, err,
			"%s is in migration.yaml but has no migrations/storage directory - "+
				"a release that changed no schema still gets one, holding the three header-only files",
			release)
		seen := map[string]bool{}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasSuffix(name, ".sql") {
				continue
			}
			dialect := strings.TrimSuffix(name, ".sql")
			assert.Assert(t, dialect == "sqlite" || dialect == "postgres" || dialect == "sqlserver",
				"%s/%s is not <dialect>.sql", release, name)
			seen[dialect] = true
		}
		// next/ may legitimately hold nothing between releases.
		if len(seen) == 0 && release == "next" {
			continue
		}
		for _, d := range []string{"sqlite", "postgres", "sqlserver"} {
			assert.Assert(t, seen[d], "%s has no %s.sql", release, d)
		}
	}
}

// TestConfigChangelogMatchesTheChain keeps the other release-keyed registry in
// step. Both the schema steps and the config changelog are indexed by release,
// so a release added to one and not the other is drift nothing else sees.
func TestConfigChangelogMatchesTheChain(t *testing.T) {
	// The changelog is optional: not every tree carries the config-compat work.
	// Absent is a documented skip; present-but-empty is drift and fails.
	entries, err := os.ReadDir(changelogDir)
	if os.IsNotExist(err) {
		t.Skip("no config changelog directory in this tree - nothing to cross-check")
	}
	assert.NilError(t, err)

	chain := releaseChain(t)
	onDisk := map[string]bool{}
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".yaml") {
			continue
		}
		// next.yaml is the release being built, the same role storage/next
		// plays above. It is not in migration.yaml until it is promoted.
		// template.yaml is the shape reference beside README.md - no release,
		// nothing reads it, and it is never promoted.
		switch name := strings.TrimSuffix(n, ".yaml"); name {
		case "next", "template":
		default:
			onDisk[name] = true
		}
	}
	assert.Assert(t, len(onDisk) > 0,
		"config changelog directory exists but holds no .yaml - every release in migration.yaml needs one")

	inChain := map[string]bool{}
	for _, r := range chain {
		inChain[r] = true
	}
	var extra []string
	for f := range onDisk {
		if !inChain[f] {
			extra = append(extra, f)
		}
	}
	sort.Strings(extra)
	assert.Assert(t, len(extra) == 0, "config changelog files for releases not in migration.yaml: %v", extra)

	// The baseline has no changelog: nothing changed on the way to it.
	for _, r := range chain[1:] {
		assert.Assert(t, onDisk[r], "%s is in migration.yaml but has no config changelog", r)
	}

	// next.yaml always exists, even when it holds no entries. A release that
	// changed no config is a fact worth stating; a missing file is ambiguous
	// between that and nobody having written one.
	_, err = os.Stat(filepath.Join(changelogDir, "next.yaml"))
	assert.NilError(t, err, "migrations/config/next.yaml is missing - it is never deleted, only emptied")
}
