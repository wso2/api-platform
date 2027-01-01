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

// Package migrationplan turns "I am on A, I want to be on B" into the two
// things an operator needs to get there: the DDL for their database, and the
// list of changes they have to make in their own config.toml.
//
// Both registries already hold that per release - migrations/storage/<release>/
// and migrations/config/<release>.yaml, ordered by migrations/migration.yaml.
// What this package adds is the span: selecting the releases between two
// points, and collapsing what happened across them into one answer.
//
// Collapsing is the point. A concatenation of four releases is not a migration
// plan - it is four migration plans an operator has to reconcile. Someone going
// 1.0.0 -> 2026.11.0 should be told that auth.ssrf is now
// auth.destination_guard, not that it became auth.guard first and was renamed
// again; and should never read about a key that was added and removed inside
// the span, because their file never had it.
//
// The schema side is deliberately NOT collapsed. Every step is additive and
// guarded (R0-UPGRADE-PATH), each is written against the shape the one before
// it leaves behind, and an ALTER cannot be folded into another ALTER without
// re-deriving the whole schema. They are emitted in chain order, per dialect,
// exactly as released.
package migrationplan

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Dialects that need a hand-applied script. SQLite is migrated by the binary
// at startup, so its steps are never applied by an operator and emitting them
// would invite someone to run them twice.
var Dialects = []string{"postgres", "sqlserver"}

// Plan is everything an operator needs to move from one release to another.
// The zero value is not useful; build one with Build.
type Plan struct {
	// From is the release they are on, To the one they want. From is
	// exclusive: its steps were applied when they upgraded into it.
	From string
	To   string

	// Releases is the span, in the order the chain declares - the order the
	// steps have to be applied in. Never sorted: release names cannot be
	// compared.
	Releases []string

	// Schema is one entry per dialect, each holding the steps in chain order.
	// A release that changed no schema contributes a header-only step, which
	// Render drops rather than emitting an empty banner.
	Schema []DialectPlan

	// Config is every change collapsed across the span, grouped by what it
	// costs the operator.
	Config ConfigReport
}

// DialectPlan is the DDL for one database engine across the whole span.
type DialectPlan struct {
	Dialect string
	Steps   []SchemaStep
}

// SchemaStep is one release's DDL for one dialect, as released and unmodified.
type SchemaStep struct {
	Release string
	SQL     string
}

// HasDDL reports whether the step carries statements rather than only its
// licence header. A release that changed no schema still ships a directory, so
// "the file exists" is not the same as "there is something to run".
func (s SchemaStep) HasDDL() bool { return hasStatements(s.SQL) }

// Build resolves the span between two releases and reads both registries for
// it. root is the migrations directory - gateway/migrations.
//
// from is exclusive and to is inclusive: an operator on 1.1.0 moving to 1.2.0
// applies 1.2.0's steps and nothing else.
func Build(root, from, to string) (*Plan, error) {
	chain, err := ReadChain(filepath.Join(root, "migration.yaml"))
	if err != nil {
		return nil, err
	}

	span, err := Span(chain, from, to)
	if err != nil {
		return nil, err
	}

	// The plan is labelled with the chain's own names, not whatever spelling
	// the caller used, so two operators asking the same question get the same
	// filenames.
	plan := &Plan{From: Normalize(from), To: Normalize(to), Releases: span}

	for _, dialect := range Dialects {
		dp := DialectPlan{Dialect: dialect}
		for _, release := range span {
			path := filepath.Join(root, "storage", release, dialect+".sql")
			sql, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				// Every released directory carries every dialect
				// (TestEveryReleaseHasEveryDialect), so a missing file means
				// the registry is inconsistent, not that there is nothing to
				// do. Say so rather than silently skipping a release.
				return nil, fmt.Errorf("release %s has no %s step: %s", release, dialect, path)
			}
			if err != nil {
				return nil, fmt.Errorf("reading %s: %w", path, err)
			}
			dp.Steps = append(dp.Steps, SchemaStep{Release: release, SQL: string(sql)})
		}
		plan.Schema = append(plan.Schema, dp)
	}

	report, err := buildConfigReport(root, span)
	if err != nil {
		return nil, err
	}
	plan.Config = report

	return plan, nil
}

// Span returns the releases to apply to get from `from` to `to`: everything
// after from, up to and including to.
//
// Both ends have to be in the chain. A version that is not is either a typo or
// a release this build predates, and guessing which would be worse than
// stopping - an operator who mistypes their current version would otherwise be
// handed steps they have already applied.
func Span(chain []string, from, to string) ([]string, error) {
	// An operator names their version the way they met it: a release page
	// says stsrelease-2026.10.0, an image tag says v1.2.0, the chain itself
	// says 2026.10.0. All three mean one release, so all three are accepted.
	from, to = Normalize(from), Normalize(to)

	fromIdx, toIdx := -1, -1
	for i, r := range chain {
		if r == from {
			fromIdx = i
		}
		if r == to {
			toIdx = i
		}
	}
	if fromIdx < 0 {
		return nil, fmt.Errorf("current version %q is not a known gateway release; known: %s",
			from, strings.Join(chain, ", "))
	}
	if toIdx < 0 {
		return nil, fmt.Errorf("target version %q is not a known gateway release; known: %s",
			to, strings.Join(chain, ", "))
	}
	if toIdx < fromIdx {
		return nil, fmt.Errorf("target %q is older than current %q - this plans upgrades, not rollbacks", to, from)
	}
	if toIdx == fromIdx {
		return nil, nil // already there; an empty span is not an error
	}
	span := make([]string, toIdx-fromIdx)
	copy(span, chain[fromIdx+1:toIdx+1])
	return span, nil
}

// Normalize reduces a release as an operator might write it to the bare name
// the chain holds. Identical to the normalisation in promote-migrations.sh and
// its siblings, deliberately: a name that works when running the scripts by
// hand has to work here too, or the two halves of this system disagree about
// what a release is called.
func Normalize(release string) string {
	release = strings.TrimSpace(release)
	for _, prefix := range []string{"gateway/", "ai-gateway/", "stsrelease-", "v"} {
		release = strings.TrimPrefix(release, prefix)
	}
	return release
}

// hasStatements reports whether SQL holds anything but comments and blank
// lines. "--" starts a comment and runs to end of line; schema and step files
// must not contain one inside a string literal (R11-SQL-STYLE), which is what
// lets this stay a scanner rather than a tokeniser.
func hasStatements(sql string) bool {
	for _, line := range strings.Split(sql, "\n") {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		if strings.TrimSpace(line) != "" {
			return true
		}
	}
	return false
}
