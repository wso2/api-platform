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
	"fmt"
	"sort"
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

	fmt.Fprintf(&b, "| | Count | Means |\n|---|---|---|\n")
	fmt.Fprintf(&b, "| **Breaking** | %d | Upgrade without acting and the gateway behaves differently, or refuses to start |\n", len(p.Config.Breaking()))
	fmt.Fprintf(&b, "| **Deprecated** | %d | Still read, still works, logs a warning. Breaks in a later release |\n", len(p.Config.Deprecated()))
	fmt.Fprintf(&b, "| **Compatible** | %d | A gateway that does nothing behaves exactly as before |\n\n", len(p.Config.Compatible()))

	if len(p.Config.Renames) > 0 {
		b.WriteString("## Renamed keys, start to finish\n\n")
		b.WriteString("The name your file holds today, and the name it needs. A key renamed\n")
		b.WriteString("more than once across these releases appears once, with the intermediate\n")
		b.WriteString("names left out - your file never held them.\n\n")
		b.WriteString("| In your file now | Rename to |\n|---|---|\n")
		for _, r := range p.Config.Renames {
			fmt.Fprintf(&b, "| `%s` | `%s` |\n", r.From, r.To)
		}
		b.WriteString("\n")
	}

	// Grouped the way the changelogs are written: what happened to the key,
	// then what it costs. Someone who has read migrations/config/<release>.yaml
	// is not re-learning a structure, and within a kind of change the ones
	// that cost a decision come first.
	for _, g := range p.Config.Groups {
		fmt.Fprintf(&b, "## %s\n\n%s\n\n", changeHeading(g.Change), changeBlurb(g.Change))
		for _, ig := range g.Impacts {
			fmt.Fprintf(&b, "### %s — %s\n\n", impactHeading(ig.Impact), impactBlurb(ig.Impact))
			for _, c := range ig.Entries {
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

// changeHeading and changeBlurb name what happened to the key - the outer
// level, exactly as the changelogs file it.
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

// impactHeading and impactBlurb say what it costs - the inner level, and the
// thing to look at first inside any section.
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

func renderChange(c ConfigChange) string {
	var b strings.Builder

	switch {
	case len(c.Renames) > 0:
		names := make([]string, 0, len(c.Renames))
		for _, r := range c.Renames {
			names = append(names, fmt.Sprintf("`%s` → `%s`", r.From, r.To))
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "#### %s (in %s)\n\n", names[0], c.Release)
		if len(names) > 1 {
			b.WriteString("Also in the same move:\n\n")
			for _, n := range names[1:] {
				fmt.Fprintf(&b, "- %s\n", n)
			}
			b.WriteString("\n")
		}
	case len(c.Keys) > 0:
		fmt.Fprintf(&b, "#### `%s` (in %s)\n\n", c.Keys[0].Key, c.Release)
		// A table earns its place only when there are values to put in it. An
		// entry whose keys carry no type or default - a bulk rename of log
		// field names, say - would otherwise render as a column of dashes,
		// and the prose below already names them.
		if anyValues(c.Keys) {
			// A retype carries was_type on the key itself, so the previous
			// type gets a column of its own - without it a retyped key shows
			// the shape it is now and never the one the operator wrote.
			retyped := anyWasType(c.Keys)
			if retyped {
				b.WriteString("| Key | Was type | Type | Was | Now |\n|---|---|---|---|---|\n")
			} else {
				b.WriteString("| Key | Type | Was | Now |\n|---|---|---|---|\n")
			}
			for _, k := range c.Keys {
				if retyped {
					fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s |\n",
						k.Key, orDash(k.WasType), orDash(k.Type), orDash(k.Was), orDash(k.Default))
					continue
				}
				fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n",
					k.Key, orDash(k.Type), orDash(k.Was), orDash(k.Default))
			}
			b.WriteString("\n")
		} else if len(c.Keys) > 1 {
			for _, k := range c.Keys {
				fmt.Fprintf(&b, "- `%s`\n", k.Key)
			}
			b.WriteString("\n")
		}
	default:
		fmt.Fprintf(&b, "#### %s (in %s)\n\n", c.Change, c.Release)
	}

	if c.WasType != "" {
		fmt.Fprintf(&b, "Type changed: `%s` → `%s`.\n\n", c.WasType, c.Type)
	}
	if c.Action != "" {
		b.WriteString("```\n" + c.Action + "\n```\n\n")
	}
	if c.Detail != "" {
		fmt.Fprintf(&b, "**Why it matters.** %s\n\n", collapseWhitespace(c.Detail))
	}
	return b.String()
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

// anyValues reports whether a group carries anything worth tabulating.
func anyValues(keys []Key) bool {
	for _, k := range keys {
		if k.Type != "" || k.Was != "" || k.Default != "" {
			return true
		}
	}
	return false
}

// anyWasType reports whether any key in the group records a previous type.
func anyWasType(keys []Key) bool {
	for _, k := range keys {
		if k.WasType != "" {
			return true
		}
	}
	return false
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return "`" + s + "`"
}

// collapseWhitespace folds a YAML block scalar's hard-wrapped lines back into
// a paragraph, so the rendered Markdown wraps to the reader's width rather
// than the width the changelog happened to be written at.
func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
