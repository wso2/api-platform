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
		b.WriteString("No configuration changed across these releases. Your `config.toml`\n")
		b.WriteString("works as it is.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "Releases crossed: %s\n\n", strings.Join(p.Releases, ", "))
	b.WriteString("Your `config.toml` is yours - nothing here is applied for you, and an\n")
	b.WriteString("upgrade never rewrites it. This is the list of edits to make.\n\n")

	b.WriteString("Ordered by what each change costs you. Once the breaking section is done,\n")
	b.WriteString("nothing else here has to happen before you upgrade.\n\n")
	b.WriteString("Every entry reads the same way: the keys it covers, what to do, and why it\n")
	b.WriteString("matters where there is more to say. A `-` means the column does not apply or\n")
	b.WriteString("the changelog records no value.\n\n")

	b.WriteString("| | Count | Because of | Means |\n|---|---|---|---|\n")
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
		b.WriteString("## Keys that came and went\n\n")
		b.WriteString("Added and then removed inside the releases you are crossing. Your file\n")
		b.WriteString("never held them and there is nothing to do; they are named here only so\n")
		b.WriteString("their absence from the rest of this report is not a mystery.\n\n")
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
	b.WriteString("### Renamed more than once\n\n")
	b.WriteString("Go straight from the name your file holds to the last one. The entries\n")
	b.WriteString("below show each step; your file never held the names in between.\n\n")
	b.WriteString(renderKeyTable(ConfigChange{Renames: renames}))
	return b.String()
}

// causes summarises which kinds of change a cost comes from, for the table at
// the top: "3 added, 2 removed".
func (r ConfigReport) causes(impact string) string {
	var parts []string
	for _, g := range r.Groups {
		if g.Impact != impact {
			continue
		}
		for _, cg := range g.Changes {
			parts = append(parts, fmt.Sprintf("%d %s", len(cg.Entries), strings.ToLower(changeHeading(cg.Change))))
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
		return "Added"
	case ChangeRemoved:
		return "Removed"
	case ChangeRenamed:
		return "Renamed"
	case ChangeRetyped:
		return "Retyped"
	case ChangeRedefaulted:
		return "Default changed"
	default:
		return change
	}
}

func changeBlurb(change string) string {
	switch change {
	case ChangeAdded:
		return "Keys that did not exist in your release."
	case ChangeRemoved:
		return "Keys that are gone. Nothing replaces them, and a leftover one is\n" +
			"read by nothing - it sits in your file looking active."
	case ChangeRenamed:
		return "Keys that moved to a new name."
	case ChangeRetyped:
		return "Keys that kept their name and changed shape."
	case ChangeRedefaulted:
		return "Keys that kept their name; the value the gateway falls back to moved.\n" +
			"A key your file pins is unaffected - only an unset one inherits the new default."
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
		return "act before you upgrade"
	case ImpactDeprecated:
		return "works now, breaks in a later release"
	case ImpactCompatible:
		return "nothing to do"
	default:
		return ""
	}
}

func impactMeaning(impact string) string {
	switch impact {
	case ImpactBreaking:
		return "Upgrade without acting and the gateway behaves differently, or refuses to start"
	case ImpactDeprecated:
		return "Still read, still works, logs a warning. Breaks in a later release"
	case ImpactCompatible:
		return "A gateway that does nothing behaves exactly as before"
	default:
		return ""
	}
}

// renderChange is the one format every entry has, whatever kind of change it is:
// heading, key table, what to do, why it matters. A new kind of change needs a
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
		b.WriteString("**What to do.**\n\n```\n" + c.Action + "\n```\n\n")
	}
	if c.Detail != "" {
		fmt.Fprintf(&b, "**Why it matters.** %s\n\n", collapseWhitespace(c.Detail))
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
