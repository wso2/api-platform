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
	"cmp"
	"fmt"
	"strings"
)

// Artifact is one file the plan produces. Name is a suggested filename; the
// caller decides where it goes, which is what keeps this package free of any
// opinion about CLI flags or HTTP responses.
type Artifact struct {
	Name     string
	Content  string
	Describe string
}

// Artifacts renders the plan: one SQL script per dialect, and one report of
// everything the operator has to change in their own config.toml.
//
// They are separate files on purpose. The SQL is run by whoever administers
// the database, often not the same person - and often under a change process
// that wants a reviewable script and nothing else in the same file.
func (p *Plan) Artifacts() []Artifact {
	var out []Artifact
	for _, d := range p.Schema {
		if sql, ok := p.renderSQL(d); ok {
			out = append(out, Artifact{
				Name:     fmt.Sprintf("gateway-%s-to-%s.%s.sql", p.From, p.To, d.Dialect),
				Content:  sql,
				Describe: fmt.Sprintf("%s DDL, %s -> %s", d.Dialect, p.From, p.To),
			})
		}
	}
	out = append(out, Artifact{
		Name:     fmt.Sprintf("gateway-%s-to-%s.config.md", p.From, p.To),
		Content:  p.renderConfig(),
		Describe: fmt.Sprintf("configuration changes, %s -> %s", p.From, p.To),
	})
	return out
}

// renderSQL concatenates the span's steps for one dialect, in chain order,
// each behind a banner naming the release it came from. Returns false when no
// release in the span changed the schema, so the caller emits no file at all
// rather than one that only says "nothing to do".
func (p *Plan) renderSQL(d DialectPlan) (string, bool) {
	var b strings.Builder
	any := false

	fmt.Fprintf(&b, "-- Gateway schema migration steps from: %s  to: %s\n", p.From, p.To)
	fmt.Fprintf(&b, "-- Dialect: %s   Releases: %s\n", d.Dialect, strings.Join(p.Releases, ", "))
	b.WriteString("--\n")
	b.WriteString("-- Apply in the order below; each step assumes the one before it ran.\n")
	b.WriteString("-- Safe to run before upgrading the gateway: every step is additive and\n")
	b.WriteString("-- guarded, so the release you are on keeps serving while it applies.\n")
	b.WriteString("-- Not for SQLite - the gateway migrates that itself at startup.\n\n")

	for _, s := range d.Steps {
		if !s.HasDDL() {
			// The release shipped a header-only step: it changed no schema.
			// Stating that beats an unexplained gap in the sequence.
			fmt.Fprintf(&b, "-- [%s] no schema change\n\n", s.Release)
			continue
		}
		any = true
		fmt.Fprintf(&b, "-- [%s]\n", s.Release)
		b.WriteString(strings.TrimRight(stripLicence(s.SQL), "\n"))
		b.WriteString("\n\n")
	}
	return b.String(), any
}

// renderConfig is the operator-facing half: what to change in their own file.
//
// Ordered by what it costs them, because that is the question they open it
// with. Breaking first and in full; compatible last and skimmable. Someone who
// stops reading after the first section has still done everything that was
// required of them.
func (p *Plan) renderConfig() string {
	var b strings.Builder

	fmt.Fprintf(&b, "# Gateway configuration changes: %s -> %s\n\n", p.From, p.To)

	if p.Config.Empty() {
		b.WriteString("There are no configuration changes between these releases. No changes to\n")
		b.WriteString("your `config.toml` are required.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "Releases covered: %s\n\n", strings.Join(p.Releases, ", "))
	b.WriteString("This report lists the configuration changes to review when upgrading between\n")
	b.WriteString("these releases. The upgrade does not modify your `config.toml`; apply any\n")
	b.WriteString("changes to it yourself.\n\n")
	b.WriteString("Changes are grouped by their effect on an existing deployment. Complete the\n")
	b.WriteString("actions under Breaking before you upgrade.\n\n")
	b.WriteString("Each entry lists the affected keys and the recommended action, followed by the\n")
	b.WriteString("impact where further explanation is available. A `-` indicates that a column\n")
	b.WriteString("does not apply or that no value is recorded.\n\n")

	b.WriteString("| Category | Count | Changes | Description |\n|---|---|---|---|\n")
	for _, impact := range impactOrder {
		fmt.Fprintf(&b, "| **%s** | %d | %s | %s |\n", impactHeading(impact),
			len(p.Config.ByImpact(impact)), p.Config.causes(impact), impactMeaning(impact))
	}
	b.WriteString("\n")

	// What it costs, then what happened to the key.
	for _, g := range p.Config.Groups {
		if blurb := impactBlurb(g.Impact); blurb != "" {
			fmt.Fprintf(&b, "## %s — %s\n\n", impactHeading(g.Impact), blurb)
		} else {
			fmt.Fprintf(&b, "## %s\n\n", impactHeading(g.Impact))
		}
		b.WriteString(renderRenameChains(p.Config.chained(g.Renames)))
		for _, cg := range g.Changes {
			fmt.Fprintf(&b, "### %s\n\n", changeHeading(cg.Change))
			if blurb := changeBlurb(cg.Change); blurb != "" {
				fmt.Fprintf(&b, "%s\n\n", blurb)
			}
			for _, c := range cg.Entries {
				b.WriteString(renderChange(c))
			}
		}
	}

	if len(p.Config.Vanished) > 0 {
		b.WriteString("## Configurations added and later removed\n\n")
		b.WriteString("These keys were added and then removed between the releases covered by this\n")
		b.WriteString("report. They are listed for completeness; no action is required.\n\n")
		for _, k := range p.Config.Vanished {
			fmt.Fprintf(&b, "- `%s`\n", k)
		}
		b.WriteString("\n")
	}

	return b.String()
}

// chained keeps the net renames no single entry states: a key renamed more than
// once, whose entries each show one hop. A key renamed once is already shown in
// full by its own entry, and listing it twice would be two formats for one fact.
func (r ConfigReport) chained(renames []Rename) []Rename {
	hops := map[Rename]bool{}
	for _, g := range r.Groups {
		for _, cg := range g.Changes {
			for _, c := range cg.Entries {
				for _, rn := range c.Renames {
					hops[rn] = true
				}
			}
		}
	}
	var out []Rename
	for _, rn := range renames {
		if !hops[rn] {
			out = append(out, rn)
		}
	}
	return out
}

func renderRenameChains(renames []Rename) string {
	if len(renames) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("### Configurations renamed more than once\n\n")
	b.WriteString("These keys were renamed more than once between these releases. Rename each\n")
	b.WriteString("key directly to the new name shown here.\n\n")
	b.WriteString(renderKeyTable(ConfigChange{Renames: renames}))
	return b.String()
}

// causes summarises which kinds of change a cost comes from, for the table at
// the top: "3 newly introduced, 2 removed".
func (r ConfigReport) causes(impact string) string {
	var parts []string
	for _, g := range r.Groups {
		if g.Impact != impact {
			continue
		}
		for _, cg := range g.Changes {
			parts = append(parts, fmt.Sprintf("%d %s", len(cg.Entries), changeLabel(cg.Change)))
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

// changeHeading and changeBlurb name what happened to the key - the inner
// level, in the changelogs' own vocabulary.
func changeHeading(change string) string {
	switch change {
	case ChangeAdded:
		return "Newly introduced configurations"
	case ChangeRemoved:
		return "Removed configurations (no longer available)"
	case ChangeRenamed:
		return "Renamed configurations"
	case ChangeRetyped:
		return "Configurations with a new value type"
	case ChangeRedefaulted:
		return "Configurations with a new default value"
	default:
		return change
	}
}

// changeLabel is the short form of changeHeading, for the counts in the summary
// table: "3 newly introduced, 2 removed".
func changeLabel(change string) string {
	switch change {
	case ChangeAdded:
		return "newly introduced"
	case ChangeRetyped:
		return "with a new type"
	case ChangeRedefaulted:
		return "with a new default"
	default:
		return change
	}
}

func changeBlurb(change string) string {
	switch change {
	case ChangeAdded:
		return "Configuration keys introduced since your current release."
	case ChangeRemoved:
		return "Configuration keys that are no longer supported and have no replacement.\n" +
			"The gateway ignores these keys if they remain in your file."
	case ChangeRenamed:
		return "Configuration keys that have a new name."
	case ChangeRetyped:
		return "Configuration keys whose value type has changed."
	case ChangeRedefaulted:
		return "Configuration keys whose default value has changed. Keys set explicitly in\n" +
			"your file are not affected; keys that are not set use the new default."
	default:
		return ""
	}
}

// impactHeading, impactBlurb and impactMeaning say what it costs - the outer
// level, because it is the question the report is opened with.
func impactHeading(impact string) string {
	switch impact {
	case ImpactBreaking:
		return "Breaking"
	case ImpactDeprecated:
		return "Deprecated"
	case ImpactCompatible:
		return "Compatible"
	default:
		return impact
	}
}

func impactBlurb(impact string) string {
	switch impact {
	case ImpactBreaking:
		return "action required before upgrading"
	case ImpactDeprecated:
		return "action required before a later release"
	case ImpactCompatible:
		return "no action required"
	default:
		return ""
	}
}

func impactMeaning(impact string) string {
	switch impact {
	case ImpactBreaking:
		return "Without action, the gateway behaves differently or does not start after the upgrade"
	case ImpactDeprecated:
		return "Still supported, with a warning in the logs. Support ends in a later release"
	case ImpactCompatible:
		return "Existing behavior is unchanged after the upgrade"
	default:
		return ""
	}
}

// renderChange is the one format every entry has, whatever kind of change it is:
// heading, key table, recommended action, impact. A new kind of change needs a
// heading and a blurb above, and nothing here.
func renderChange(c ConfigChange) string {
	var b strings.Builder

	title := firstName(c)
	if title == "" {
		title = c.Change
	}
	fmt.Fprintf(&b, "#### `%s`", title)
	if n := len(c.Keys) + len(c.Renames); n > 1 {
		fmt.Fprintf(&b, " and %d more", n-1)
	}
	fmt.Fprintf(&b, " (in %s)\n\n", c.Release)

	b.WriteString(renderKeyTable(c))
	if c.Action != "" {
		b.WriteString("**Recommended action**\n\n```\n" + c.Action + "\n```\n\n")
	}
	if c.Detail != "" {
		fmt.Fprintf(&b, "**Impact**\n\n%s\n\n", collapseWhitespace(c.Detail))
	}
	return b.String()
}

// renderKeyTable lists every key an entry covers, one row each. The columns
// never vary: the key as the operator knows it is always first, and what does
// not apply is a dash rather than a missing column.
func renderKeyTable(c ConfigChange) string {
	if len(c.Keys)+len(c.Renames) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("| Key | New name | Type | Old default | New default |\n|---|---|---|---|---|\n")
	row := func(key, newName, wasType, typ, was, now string) {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
			orDash(key), orDash(newName), typeCell(wasType, typ), orDash(was), orDash(now))
	}
	for _, r := range c.Renames {
		row(r.From, r.To, c.WasType, c.Type, "", "")
	}
	for _, k := range c.Keys {
		// A type is declared on the key, or once on the entry for all of them.
		row(k.Key, "", cmp.Or(k.WasType, c.WasType), cmp.Or(k.Type, c.Type), k.Was, k.Default)
	}
	b.WriteString("\n")
	return b.String()
}

// typeCell shows a retype as a move, so the shape the operator wrote is there
// beside the one it has to become.
func typeCell(was, now string) string {
	if was == "" {
		return orDash(now)
	}
	return orDash(was) + " → " + orDash(now)
}

// stripLicence drops a step file's leading licence block so the combined
// script reads as one migration rather than as N files stapled together. The
// block is a box - a rule line, the notice, a closing rule line - so it can be
// cut exactly, leaving the comment that describes what the step does.
func stripLicence(sql string) string {
	lines := strings.Split(sql, "\n")
	if len(lines) == 0 || !isRule(lines[0]) {
		return sql // no box, nothing to cut
	}
	for i := 1; i < len(lines); i++ {
		if isRule(lines[i]) {
			return strings.TrimLeft(strings.Join(lines[i+1:], "\n"), "\n")
		}
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), "--") {
			return sql // an unterminated box is not one; leave the file alone
		}
	}
	return sql
}

// isRule matches the "-- ------..." line that opens and closes the notice.
func isRule(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "-- ---") && strings.Trim(line, "- ") == ""
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	// A pipe ends a table cell even inside a code span.
	return "`" + strings.ReplaceAll(s, "|", `\|`) + "`"
}

// collapseWhitespace folds a YAML block scalar's hard-wrapped lines back into
// a paragraph, so the rendered Markdown wraps to the reader's width rather
// than the width the changelog happened to be written at.
func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
