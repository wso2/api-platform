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

package migrationplan

import (
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

// The real registry, so these tests fail when the data stops matching the
// engine rather than when a fixture goes stale.
const root = "../../../migrations"

func TestSpanIsExclusiveOfFromAndInclusiveOfTo(t *testing.T) {
	chain := []string{"1.0.0", "1.1.0", "1.2.0", "2026.10.0"}

	span, err := Span(chain, "1.0.0", "2026.10.0")
	assert.NilError(t, err)
	assert.DeepEqual(t, span, []string{"1.1.0", "1.2.0", "2026.10.0"})

	// One hop applies exactly one release.
	span, err = Span(chain, "1.1.0", "1.2.0")
	assert.NilError(t, err)
	assert.DeepEqual(t, span, []string{"1.2.0"})

	// Already there: no steps, and not an error.
	span, err = Span(chain, "1.2.0", "1.2.0")
	assert.NilError(t, err)
	assert.Equal(t, len(span), 0)
}

func TestSpanRefusesWhatItCannotPlan(t *testing.T) {
	chain := []string{"1.0.0", "1.1.0", "1.2.0"}

	// A version that is not in the chain is a typo or a release this build
	// predates. Guessing would hand an operator steps they have applied.
	_, err := Span(chain, "1.0.1", "1.2.0")
	assert.ErrorContains(t, err, "not a known gateway release")

	_, err = Span(chain, "1.0.0", "9.9.9")
	assert.ErrorContains(t, err, "not a known gateway release")

	// Downgrades are a different problem with different answers.
	_, err = Span(chain, "1.2.0", "1.0.0")
	assert.ErrorContains(t, err, "older than current")
}

func TestBuildAgainstTheRealRegistry(t *testing.T) {
	chain, err := ReadChain(root + "/migration.yaml")
	assert.NilError(t, err)
	assert.Assert(t, len(chain) >= 2)

	from, to := chain[0], chain[len(chain)-1]
	plan, err := Build(root, from, to)
	assert.NilError(t, err)

	assert.Equal(t, len(plan.Releases), len(chain)-1)
	assert.Equal(t, len(plan.Schema), len(Dialects))
	for _, d := range plan.Schema {
		assert.Equal(t, len(d.Steps), len(plan.Releases),
			"%s is missing a step for some release in the span", d.Dialect)
	}

	// The full span crosses every changelog, so it must carry entries.
	assert.Assert(t, !plan.Config.Empty(), "the full chain reports no config changes")
}

func TestArtifactsAreSeparatePerDialectAndForConfig(t *testing.T) {
	chain, err := ReadChain(root + "/migration.yaml")
	assert.NilError(t, err)

	plan, err := Build(root, chain[0], chain[len(chain)-1])
	assert.NilError(t, err)

	names := map[string]string{}
	for _, a := range plan.Artifacts() {
		names[a.Name] = a.Content
	}

	for _, d := range Dialects {
		want := "gateway-" + chain[0] + "-to-" + chain[len(chain)-1] + "." + d + ".sql"
		sql, ok := names[want]
		assert.Assert(t, ok, "no artifact named %s", want)
		// Each release in the span is accounted for, either with DDL or with
		// a line saying it changed nothing.
		for _, r := range plan.Releases {
			assert.Assert(t, strings.Contains(sql, r), "%s never mentions %s", want, r)
		}
		// SQLite is migrated by the binary; emitting its steps would invite
		// someone to apply them twice.
		assert.Assert(t, !strings.Contains(want, "sqlite"))
	}

	cfg := names["gateway-"+chain[0]+"-to-"+chain[len(chain)-1]+".config.md"]
	assert.Assert(t, strings.Contains(cfg, "# Gateway configuration changes"))
	assert.Assert(t, strings.Contains(cfg, "Breaking"))
}

func TestRenameChainsCollapseEndToEnd(t *testing.T) {
	// a -> b in the first release, b -> c in the second. Someone crossing
	// both holds `a` and needs `c`; `b` is a name their file never had.
	all := []ConfigChange{
		{Release: "1.1.0", Change: ChangeRenamed, Impact: ImpactBreaking,
			Renames: []Rename{{From: "x.a", To: "x.b"}}},
		{Release: "1.2.0", Change: ChangeRenamed, Impact: ImpactBreaking,
			Renames: []Rename{{From: "x.b", To: "x.c"}}},
	}
	got := collapse(all, []string{"1.1.0", "1.2.0"})
	assert.DeepEqual(t, got.Renames, []Rename{{From: "x.a", To: "x.c"}})
}

func TestKeysAddedAndRemovedInsideTheSpanAreDropped(t *testing.T) {
	// Added in one release, gone by the next. The operator's file never held
	// it, so "delete this key" is an instruction they cannot follow.
	all := []ConfigChange{
		{Release: "1.1.0", Change: ChangeAdded, Impact: ImpactCompatible,
			Keys: []Key{{Key: "x.transient"}}},
		{Release: "1.2.0", Change: ChangeRemoved, Impact: ImpactBreaking,
			Keys: []Key{{Key: "x.transient"}}},
		{Release: "1.2.0", Change: ChangeAdded, Impact: ImpactCompatible,
			Keys: []Key{{Key: "x.survivor"}}},
	}
	got := collapse(all, []string{"1.1.0", "1.2.0"})

	assert.DeepEqual(t, got.Vanished, []string{"x.transient"})
	for _, c := range append(append(got.Breaking(), got.Deprecated()...), got.Compatible()...) {
		for _, k := range c.Keys {
			assert.Assert(t, k.Key != "x.transient", "a key that came and went is still reported")
		}
	}
	// The one that survived is still there.
	assert.Equal(t, len(got.Compatible()), 1)
	assert.Equal(t, got.Compatible()[0].Keys[0].Key, "x.survivor")
}

func TestReportIsOrderedByCostThenByChain(t *testing.T) {
	all := []ConfigChange{
		{Release: "1.2.0", Change: ChangeAdded, Impact: ImpactBreaking, Keys: []Key{{Key: "b"}}},
		{Release: "1.1.0", Change: ChangeAdded, Impact: ImpactBreaking, Keys: []Key{{Key: "a"}}},
		{Release: "1.1.0", Change: ChangeAdded, Impact: ImpactCompatible, Keys: []Key{{Key: "c"}}},
	}
	got := collapse(all, []string{"1.1.0", "1.2.0"})

	assert.Equal(t, len(got.Breaking()), 2)
	assert.Equal(t, got.Breaking()[0].Release, "1.1.0", "breaking entries are not in chain order")
	assert.Equal(t, got.Breaking()[1].Release, "1.2.0")
	assert.Equal(t, len(got.Compatible()), 1)
}

func TestHeaderOnlyStepsCarryNoDDL(t *testing.T) {
	assert.Assert(t, !SchemaStep{SQL: "-- only a licence header\n--\n"}.HasDDL())
	assert.Assert(t, SchemaStep{SQL: "-- header\nALTER TABLE x ADD COLUMN y INT;\n"}.HasDDL())
	// A "--" inside a statement still ends the line, which is why step files
	// must not contain one in a string literal (R11-SQL-STYLE).
	assert.Assert(t, SchemaStep{SQL: "CREATE TABLE t (id INT); -- trailing\n"}.HasDDL())
}

func TestLicenceBlockIsStrippedButCommentsSurvive(t *testing.T) {
	step := "-- --------------------------------------------------\n" +
		"-- Copyright (c) 2026, Someone.\n" +
		"-- Licensed under the Apache License, Version 2.0\n" +
		"-- --------------------------------------------------\n" +
		"-- Control-plane sync tracking on artifacts.\n" +
		"ALTER TABLE artifacts ADD COLUMN IF NOT EXISTS cp_sync_status TEXT;\n"

	got := stripLicence(step)
	assert.Assert(t, !strings.Contains(got, "Copyright"), "licence survived the strip")
	// The comment that says what the step does is not part of the notice.
	assert.Assert(t, strings.Contains(got, "-- Control-plane sync tracking on artifacts."))
	assert.Assert(t, strings.Contains(got, "ALTER TABLE artifacts"))

	// A file with no box is left exactly as it is.
	plain := "-- just a comment\nALTER TABLE x ADD COLUMN y INT;\n"
	assert.Equal(t, stripLicence(plain), plain)

	// An unterminated box is not a box: cutting to the end would eat the DDL.
	unterminated := "-- ----------------\n-- a note\nALTER TABLE x ADD COLUMN y INT;\n"
	assert.Equal(t, stripLicence(unterminated), unterminated)
}

func TestEverySpellingOfAReleaseResolvesToTheSameSpan(t *testing.T) {
	chain := []string{"1.0.0", "1.1.0", "1.2.0", "2026.10.0"}
	want := []string{"1.2.0", "2026.10.0"}

	// The names an operator actually meets: the chain's own, the git tag of a
	// normal release, the git tag of an STS release, and a bare image tag.
	for _, to := range []string{
		"2026.10.0",
		"gateway/v2026.10.0",
		"stsrelease-2026.10.0",
		"gateway/stsrelease-2026.10.0",
		"ai-gateway/stsrelease-2026.10.0",
		"v2026.10.0",
	} {
		span, err := Span(chain, "1.1.0", to)
		assert.NilError(t, err, "to=%q", to)
		assert.DeepEqual(t, span, want)
	}

	// The same holds for the version they are coming from.
	span, err := Span(chain, "gateway/v1.1.0", "stsrelease-2026.10.0")
	assert.NilError(t, err)
	assert.DeepEqual(t, span, want)
}

func TestPlanIsLabelledWithTheChainName(t *testing.T) {
	// Whatever spelling went in, the plan and its filenames use the chain's
	// name - so two operators asking the same question get the same files.
	plan, err := Build(root, "gateway/v1.1.0", "stsrelease-2026.10.0")
	assert.NilError(t, err)
	assert.Equal(t, plan.From, "1.1.0")
	assert.Equal(t, plan.To, "2026.10.0")
	for _, a := range plan.Artifacts() {
		assert.Assert(t, strings.HasPrefix(a.Name, "gateway-1.1.0-to-2026.10.0."),
			"artifact %q is not named for the chain release", a.Name)
	}
}

func TestReportIsNestedImpactThenChange(t *testing.T) {
	all := []ConfigChange{
		{Release: "1.1.0", Change: ChangeRedefaulted, Impact: ImpactCompatible, Keys: []Key{{Key: "d.compat"}}},
		{Release: "1.2.0", Change: ChangeAdded, Impact: ImpactCompatible, Keys: []Key{{Key: "a.compat"}}},
		{Release: "1.2.0", Change: ChangeRenamed, Impact: ImpactDeprecated, Renames: []Rename{{From: "n.old", To: "n.new"}}},
		{Release: "1.1.0", Change: ChangeRemoved, Impact: ImpactBreaking, Keys: []Key{{Key: "r.break"}}},
		{Release: "1.2.0", Change: ChangeAdded, Impact: ImpactBreaking, Keys: []Key{{Key: "a.break"}}},
	}
	got := collapse(all, []string{"1.1.0", "1.2.0"})

	// Outer level is what it costs, dearest first; inner is the kind of
	// change, in the registry's declared order rather than release order.
	var shape []string
	for _, g := range got.Groups {
		for _, cg := range g.Changes {
			shape = append(shape, g.Impact+"/"+cg.Change)
		}
	}
	assert.DeepEqual(t, shape, []string{
		"breaking/added", "breaking/removed",
		"deprecated/renamed",
		"compatible/added", "compatible/redefaulted",
	})

	// The flattened views still answer "what must they act on".
	assert.Equal(t, len(got.Breaking()), 2)
	assert.Equal(t, len(got.Deprecated()), 1)
	assert.Equal(t, len(got.Compatible()), 2)
}

func TestARenameChainIsFiledUnderItsDearestHop(t *testing.T) {
	// The second hop alone could wait. The chain cannot: the name the
	// operator's file holds stopped being read at the first.
	all := []ConfigChange{
		{Release: "1.1.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "x.a", To: "x.b"}}},
		{Release: "1.2.0", Change: ChangeRenamed, Impact: ImpactDeprecated, Renames: []Rename{{From: "x.b", To: "x.c"}, {From: "y.a", To: "y.b"}}},
	}
	got := collapse(all, []string{"1.1.0", "1.2.0"})

	assert.Equal(t, len(got.Groups), 2)
	assert.Equal(t, got.Groups[0].Impact, ImpactBreaking)
	assert.DeepEqual(t, got.Groups[0].Renames, []Rename{{From: "x.a", To: "x.c"}})
	assert.Equal(t, got.Groups[1].Impact, ImpactDeprecated)
	assert.DeepEqual(t, got.Groups[1].Renames, []Rename{{From: "y.a", To: "y.b"}})
}

func TestRenderedReportLeadsWithCost(t *testing.T) {
	plan, err := Build(root, "1.1.0", "stsrelease-2026.10.0")
	assert.NilError(t, err)
	md := plan.renderConfig()

	// Each heading is found after the one before it, so this checks the
	// nesting and not just that the words appear.
	at := 0
	for _, want := range []string{
		"\n## Breaking — action required before upgrading\n",
		"\n### Newly introduced configurations\n", "\n### Removed configurations (no longer available)\n", "\n### Renamed configurations\n", "\n### Configurations with a new default value\n",
		"\n## Compatible — no action required\n",
		"\n### Newly introduced configurations\n", "\n### Configurations with a new default value\n",
	} {
		i := strings.Index(md[at:], want)
		assert.Assert(t, i >= 0, "report is missing %q, or has it out of order", want)
		at += i + len(want) - 1 // the trailing newline may open the next heading
	}

	// The summary says what each cost comes from, and a cost with nothing
	// under it is stated there rather than given an empty section.
	assert.Assert(t, strings.Contains(md, "3 newly introduced, 2 removed, 1 renamed, 1 with a new default"))
	assert.Assert(t, strings.Contains(md, "| **Deprecated** | 0 | - |"))
	assert.Assert(t, !strings.Contains(md, "\n## Deprecated"))
}

func TestTransientKeyIsTrackedThroughARename(t *testing.T) {
	for name, all := range map[string][]ConfigChange{
		"one rename": {
			{Release: "1.1.0", Change: ChangeAdded, Impact: ImpactCompatible, Keys: []Key{{Key: "x.a"}}},
			{Release: "1.2.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "x.a", To: "x.b"}}},
			{Release: "2026.10.0", Change: ChangeRemoved, Impact: ImpactBreaking, Keys: []Key{{Key: "x.b"}}},
		},
		// The default moves while the key has a name that is neither where
		// the chain starts nor where it ends.
		"changed under an intermediate name": {
			{Release: "1.1.0", Change: ChangeAdded, Impact: ImpactCompatible, Keys: []Key{{Key: "x.a"}}},
			{Release: "1.2.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "x.a", To: "x.b"}}},
			{Release: "1.3.0", Change: ChangeRedefaulted, Impact: ImpactBreaking, Keys: []Key{{Key: "x.b"}}},
			{Release: "1.4.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "x.b", To: "x.c"}}},
			{Release: "2026.10.0", Change: ChangeRemoved, Impact: ImpactBreaking, Keys: []Key{{Key: "x.c"}}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			// One identity, and the operator's file never held any spelling
			// of it: no entry of any kind may mention it.
			got := collapse(all, []string{"1.1.0", "1.2.0", "1.3.0", "1.4.0", "2026.10.0"})
			assert.Equal(t, len(got.Renames), 0, "a key that came and went is still offered as a rename")
			assert.Equal(t, len(got.Groups), 0, "transient key still reported: %+v", got.Groups)
			assert.Equal(t, len(got.Vanished), 1)
		})
	}
}

func TestATransientRenameDoesNotTakeItsNeighboursWithIt(t *testing.T) {
	// One entry moves a section: x.a is new inside the span, y.a is not.
	all := []ConfigChange{
		{Release: "1.1.0", Change: ChangeAdded, Impact: ImpactCompatible, Keys: []Key{{Key: "x.a"}}},
		{Release: "1.2.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "x.a", To: "x.b"}, {From: "y.a", To: "y.b"}}},
		{Release: "2026.10.0", Change: ChangeRemoved, Impact: ImpactBreaking, Keys: []Key{{Key: "x.b"}}},
	}
	got := collapse(all, []string{"1.1.0", "1.2.0", "2026.10.0"})
	assert.Equal(t, len(got.Breaking()), 1)
	assert.DeepEqual(t, got.Breaking()[0].Renames, []Rename{{From: "y.a", To: "y.b"}})
}

func TestRenameToAKeyThatIsLaterRemovedIsNotOffered(t *testing.T) {
	// x.a -> x.b, then x.b deleted. Telling an operator to rename into a key
	// that no longer exists contradicts the removal entry beside it.
	all := []ConfigChange{
		{Release: "1.1.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "x.a", To: "x.b"}}},
		{Release: "1.2.0", Change: ChangeRemoved, Impact: ImpactBreaking, Keys: []Key{{Key: "x.b"}}},
	}
	got := collapse(all, []string{"1.1.0", "1.2.0"})
	assert.Equal(t, len(got.Renames), 0)

	// A chain that ends somewhere still standing is untouched.
	all = []ConfigChange{
		{Release: "1.1.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "y.a", To: "y.b"}}},
		{Release: "1.2.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "y.b", To: "y.c"}}},
	}
	got = collapse(all, []string{"1.1.0", "1.2.0"})
	assert.DeepEqual(t, got.Renames, []Rename{{From: "y.a", To: "y.c"}})
}

func TestAKeyTheOperatorAlreadyHadIsNeverTransient(t *testing.T) {
	// Present before the span: removed, re-added, removed again. The net
	// effect is a removal they have to act on - the dangerous direction is
	// telling them there is nothing to do.
	all := []ConfigChange{
		{Release: "1.1.0", Change: ChangeRemoved, Impact: ImpactBreaking, Keys: []Key{{Key: "x.old"}}},
		{Release: "1.2.0", Change: ChangeAdded, Impact: ImpactCompatible, Keys: []Key{{Key: "x.old"}}},
		{Release: "2026.10.0", Change: ChangeRemoved, Impact: ImpactBreaking, Keys: []Key{{Key: "x.old"}}},
	}
	got := collapse(all, []string{"1.1.0", "1.2.0", "2026.10.0"})

	assert.Equal(t, len(got.Vanished), 0, "a key that predates the span was dropped as transient")
	assert.Assert(t, len(got.Breaking()) > 0, "the removal an operator must act on disappeared")
}

func TestAnUnknownImpactSurvivesUnderAnUnknownChange(t *testing.T) {
	all := []ConfigChange{
		{Release: "1.1.0", Change: "future-change", Impact: "future-impact", Keys: []Key{{Key: "x.new"}}, Action: "set - something"},
	}
	got := collapse(all, []string{"1.1.0"})
	assert.Equal(t, len(got.Groups), 1)
	assert.Equal(t, got.Groups[0].Impact, "future-impact")
	assert.Equal(t, len(got.Groups[0].Changes), 1)
	assert.Equal(t, got.Groups[0].Changes[0].Change, "future-change")
	assert.Equal(t, len(got.Groups[0].Changes[0].Entries), 1)
}

func TestEveryChangeKindRendersInOneFormat(t *testing.T) {
	const header = "| Key | New name | Type | Old default | New default |\n|---|---|---|---|---|\n"
	for _, tc := range []struct {
		change string
		entry  ConfigChange
		row    string
	}{
		{ChangeAdded, ConfigChange{Keys: []Key{{Key: "a.k", Type: "int", Default: "1"}}},
			"| `a.k` | - | `int` | - | `1` |"},
		{ChangeRemoved, ConfigChange{Keys: []Key{{Key: "a.k", Type: "int", Was: "1"}}},
			"| `a.k` | - | `int` | `1` | - |"},
		{ChangeRenamed, ConfigChange{Renames: []Rename{{From: "a.k", To: "b.k"}}},
			"| `a.k` | `b.k` | - | - | - |"},
		// A rename that also retypes declares the types on the entry.
		{ChangeRenamed, ConfigChange{Renames: []Rename{{From: "a.k", To: "b.k"}}, WasType: "int", Type: "duration"},
			"| `a.k` | `b.k` | `int` → `duration` | - | - |"},
		{ChangeRetyped, ConfigChange{Keys: []Key{{Key: "a.k", WasType: "int", Type: "duration", Default: `"10s"`}}},
			"| `a.k` | - | `int` → `duration` | - | `\"10s\"` |"},
		{ChangeRedefaulted, ConfigChange{Keys: []Key{{Key: "a.k", Type: "string", Was: "x|y", Default: "z"}}},
			"| `a.k` | - | `string` | `x\\|y` | `z` |"},
	} {
		tc.entry.Release, tc.entry.Change = "1.1.0", tc.change
		tc.entry.Action, tc.entry.Detail = "set - this", "because"
		assert.Equal(t, renderChange(tc.entry),
			"#### `a.k` (in 1.1.0)\n\n"+header+tc.row+"\n\n"+
				"**Recommended action**\n\n```\nset - this\n```\n\n"+
				"**Impact**\n\nbecause\n\n", tc.change)
	}
}

func TestOnlyARenameChainGetsItsOwnTable(t *testing.T) {
	// y.a moved once and its entry says so. x.a moved twice, and no entry
	// names the move the operator has to make.
	plan := &Plan{From: "1.0.0", To: "1.2.0"}
	plan.Config = collapse([]ConfigChange{
		{Release: "1.1.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "x.a", To: "x.b"}}},
		{Release: "1.2.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "x.b", To: "x.c"}, {From: "y.a", To: "y.b"}}},
	}, []string{"1.1.0", "1.2.0"})
	md := plan.renderConfig()
	assert.Assert(t, strings.Contains(md, "### Configurations renamed more than once"))
	assert.Equal(t, strings.Count(md, "| `x.a` | `x.c` |"), 1)
	assert.Equal(t, strings.Count(md, "| `y.a` | `y.b` |"), 1)
}

func TestRenameSurvivesADestinationThatIsRemovedThenRestored(t *testing.T) {
	// x.a -> x.b, x.b removed, then x.b added back. The latest state leaves
	// the destination standing, and the operator's file still holds x.a, so
	// the move is still work they have to do.
	all := []ConfigChange{
		{Release: "1.1.0", Change: ChangeRenamed, Impact: ImpactBreaking, Renames: []Rename{{From: "x.a", To: "x.b"}}},
		{Release: "1.2.0", Change: ChangeRemoved, Impact: ImpactBreaking, Keys: []Key{{Key: "x.b"}}},
		{Release: "2026.10.0", Change: ChangeAdded, Impact: ImpactCompatible, Keys: []Key{{Key: "x.b"}}},
	}
	got := collapse(all, []string{"1.1.0", "1.2.0", "2026.10.0"})
	assert.DeepEqual(t, got.Renames, []Rename{{From: "x.a", To: "x.b"}})
}
