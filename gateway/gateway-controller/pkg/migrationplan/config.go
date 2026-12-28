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
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// The two headings every changelog entry is filed under. Impacts are listed in
// the order an operator reads them: the ones that cost a decision first.
const (
	ImpactBreaking   = "breaking"
	ImpactDeprecated = "deprecated"
	ImpactCompatible = "compatible"

	ChangeAdded       = "added"
	ChangeRemoved     = "removed"
	ChangeRenamed     = "renamed"
	ChangeRetyped     = "retyped"
	ChangeRedefaulted = "redefaulted"
)

// The order the report presents things in: cost first, dearest leading, and
// within a cost the kinds of change in the order the changelogs declare them.
var changeOrder = []string{ChangeAdded, ChangeRemoved, ChangeRenamed, ChangeRetyped, ChangeRedefaulted}

var impactOrder = []string{ImpactBreaking, ImpactDeprecated, ImpactCompatible}

// changelogFile is the on-disk shape of migrations/config/<release>.yaml.
type changelogFile struct {
	Version string `yaml:"version"`
	Spec    struct {
		Release  string `yaml:"release"`
		Previous string `yaml:"previous"`
		// change -> impact -> entries
		Changes map[string]map[string][]rawEntry `yaml:"changes"`
	} `yaml:"spec"`
}

type rawEntry struct {
	Keys    []Key    `yaml:"keys"`
	Renames []Rename `yaml:"renames"`
	Type    string   `yaml:"type"`
	WasType string   `yaml:"was_type"`
	Action  string   `yaml:"action"`
	Detail  string   `yaml:"detail"`
}

// Key is one configuration key and what this release did to its default.
type Key struct {
	Key     string `yaml:"key"`
	Type    string `yaml:"type"`
	Default string `yaml:"default"`
	Was     string `yaml:"was"`
	WasType string `yaml:"was_type"`
}

// Rename is both halves of a move. Both are named because both are checked:
// `from` had to exist before and be gone now, `to` has to exist now.
type Rename struct {
	From string `yaml:"from"`
	To   string `yaml:"to"`
}

// ConfigChange is one entry, carrying which release it came from so a reader
// can go back to the source when they want the full story.
type ConfigChange struct {
	Release string
	Change  string
	Impact  string
	Keys    []Key
	Renames []Rename
	Type    string
	WasType string
	Action  string
	Detail  string
}

// ImpactGroup is everything in the span that costs the operator the same, and
// under it the kinds of change that cost comes from.
type ImpactGroup struct {
	Impact string

	// Renames is the net effect of the renames that cost this much. A chain
	// whose hops cost differently is filed under its dearest one, so work an
	// operator has to do is never listed under a heading that says it can wait.
	Renames []Rename

	Changes []ChangeGroup
}

// ChangeGroup is one kind of change - added, removed, renamed, retyped,
// redefaulted - and the entries of that kind which cost the same.
type ChangeGroup struct {
	Change  string
	Entries []ConfigChange
}

// ConfigReport is every change across the span, nested by what it costs and
// then by what happened to the key. That is deliberately the reverse of the
// changelogs it is built from: a changelog is written by someone who knows what
// they changed, and this is read by someone asking what they have to do.
type ConfigReport struct {
	// Groups in order of cost: breaking, deprecated, compatible, and within
	// each the registry's order: added, removed, renamed, retyped, redefaulted.
	Groups []ImpactGroup

	// Renames is the net effect of every rename in the span: the name the
	// operator's file holds today, and the one it needs. A key renamed twice
	// appears once, first name to last.
	Renames []Rename

	// Vanished are keys added and then removed inside the span. An operator
	// jumping it never had them, so they are listed only so the report can
	// say why they are absent rather than leaving a silent gap.
	Vanished []string
}

// Empty reports whether the span changed any configuration at all.
func (r ConfigReport) Empty() bool { return len(r.Groups) == 0 }

// ByImpact flattens one cost to its entries, whatever kind of change they are:
// how a caller asks "what must they act on" without walking the groups.
func (r ConfigReport) ByImpact(impact string) []ConfigChange {
	var out []ConfigChange
	for _, g := range r.Groups {
		if g.Impact != impact {
			continue
		}
		for _, cg := range g.Changes {
			out = append(out, cg.Entries...)
		}
	}
	return out
}

// Breaking is the set an operator has to act on before upgrading.
func (r ConfigReport) Breaking() []ConfigChange { return r.ByImpact(ImpactBreaking) }

// Deprecated still works and warns; it breaks in a later release.
func (r ConfigReport) Deprecated() []ConfigChange { return r.ByImpact(ImpactDeprecated) }

// Compatible costs nothing.
func (r ConfigReport) Compatible() []ConfigChange { return r.ByImpact(ImpactCompatible) }

// buildConfigReport reads every changelog in the span and collapses them.
func buildConfigReport(root string, span []string) (ConfigReport, error) {
	var all []ConfigChange

	for _, release := range span {
		path := filepath.Join(root, "config", release+".yaml")
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			// Every release in the chain has a changelog, even one that
			// changed no config (TestConfigChangelogMatchesTheChain). Missing
			// means the registry is inconsistent.
			return ConfigReport{}, fmt.Errorf("release %s has no config changelog: %s", release, path)
		}
		if err != nil {
			return ConfigReport{}, fmt.Errorf("reading %s: %w", path, err)
		}

		var f changelogFile
		if err := yaml.Unmarshal(b, &f); err != nil {
			return ConfigReport{}, fmt.Errorf("parsing %s: %w", path, err)
		}
		if f.Version != "v1" {
			return ConfigReport{}, fmt.Errorf("%s declares schema version %q, which this build cannot read", path, f.Version)
		}

		for change, byImpact := range f.Spec.Changes {
			for impact, entries := range byImpact {
				for _, e := range entries {
					all = append(all, ConfigChange{
						Release: release, Change: change, Impact: impact,
						Keys: e.Keys, Renames: e.Renames,
						Type: e.Type, WasType: e.WasType,
						Action: strings.TrimRight(e.Action, "\n"),
						Detail: strings.TrimSpace(e.Detail),
					})
				}
			}
		}
	}

	return collapse(all, span), nil
}

// collapse turns a pile of per-release entries into one answer for the span.
//
// Three things happen here, and each exists because the alternative misleads:
//
//   - Rename chains are threaded end to end. a->b in one release and b->c in
//     the next is a->c for anyone crossing both; being told about b sends them
//     looking for a key their file has never held.
//   - Keys added and then removed inside the span are dropped. Their file
//     never had them, so "delete this key" is an instruction they cannot
//     follow.
//   - Everything else is kept per release, because the prose in `action` is
//     what the operator actually acts on and merging two of them would mean
//     writing a third nobody reviewed.
func collapse(all []ConfigChange, span []string) ConfigReport {
	rank := map[string]int{}
	for i, r := range span {
		rank[r] = i
	}

	// Thread renames: follow each chain to the name it ends on.
	final := map[string]string{}      // original name -> current name
	renameCost := map[string]string{} // original name -> impact of its dearest hop
	// Every name a chain passes through -> the name it ends on. final cannot
	// answer for the names in between: once a->b->c collapses to a->c, nothing
	// in it says that b was ever the same key.
	endpoint := map[string]string{}
	for _, c := range sortedByRelease(all, rank) {
		for _, rn := range c.Renames {
			origin := rn.From
			for from, to := range final {
				if to == rn.From {
					origin = from
					break
				}
			}
			final[origin] = rn.To
			for name, to := range endpoint {
				if to == rn.From {
					endpoint[name] = rn.To
				}
			}
			endpoint[rn.From], endpoint[rn.To] = rn.To, rn.To
			if cost, seen := renameCost[origin]; !seen || costRank(c.Impact) < costRank(cost) {
				renameCost[origin] = c.Impact
			}
		}
	}
	// Resolve a name to the identity it belongs to: a key can be added under one
	// name, renamed, and removed under another, and that is still one key.
	identity := func(name string) string {
		if to, ok := endpoint[name]; ok {
			return to
		}
		return name
	}

	// Keys that appeared and disappeared inside the span, by identity.
	added, removed := map[string]int{}, map[string]int{}
	// The first thing that happened to an identity here. One REMOVED first
	// was in the operator's file when they started, so its net effect is
	// real however many times it comes back.
	firstEvent := map[string]string{}
	for _, c := range sortedByRelease(all, rank) {
		for _, k := range c.Keys {
			id := identity(k.Key)
			if _, seen := firstEvent[id]; !seen &&
				(c.Change == ChangeAdded || c.Change == ChangeRemoved) {
				firstEvent[id] = c.Change
			}
			switch c.Change {
			case ChangeAdded:
				added[id] = rank[c.Release]
			case ChangeRemoved:
				removed[id] = rank[c.Release]
			}
		}
	}
	vanished := map[string]bool{}
	for id, addedAt := range added {
		if firstEvent[id] != ChangeAdded {
			continue // theirs before the span began
		}
		if removedAt, ok := removed[id]; ok && removedAt >= addedAt {
			vanished[id] = true
		}
	}

	// Built here, after removals are known, so a rename whose destination is
	// gone by the end of the span is not offered as somewhere to rename to.
	var renames []Rename
	for from, to := range final {
		if from == to {
			continue
		}
		// Only the latest state of the destination decides this. A removal
		// that a later release undoes leaves the destination standing, and the
		// operator still holds `from` and still has to move.
		if removedAt, gone := removed[identity(to)]; gone {
			if addedAt, back := added[identity(to)]; !back || addedAt <= removedAt {
				continue // renamed, then deleted: the net effect is a removal
			}
		}
		if vanished[identity(to)] || vanished[identity(from)] {
			continue // the identity came and went inside the span
		}
		renames = append(renames, Rename{From: from, To: to})
	}
	sort.Slice(renames, func(i, j int) bool { return renames[i].From < renames[j].From })

	report := ConfigReport{Renames: renames}
	for k := range vanished {
		report.Vanished = append(report.Vanished, k)
	}
	sort.Strings(report.Vanished)

	// impact -> change -> entries
	byImpact := map[string]map[string][]ConfigChange{}
	for _, c := range sortedByRelease(all, rank) {
		if c.Keys != nil {
			kept := c.Keys[:0:0]
			for _, k := range c.Keys {
				if !vanished[identity(k.Key)] {
					kept = append(kept, k)
				}
			}
			if len(kept) == 0 {
				continue // every key in the entry vanished inside the span
			}
			c.Keys = kept
		}
		if c.Renames != nil {
			// Only a transient key's renames go. One the operator already held
			// keeps its entry even if the destination is removed later: the
			// removal names a key their file does not, and this is what
			// connects the two.
			kept := c.Renames[:0:0]
			for _, rn := range c.Renames {
				if !vanished[identity(rn.From)] {
					kept = append(kept, rn)
				}
			}
			if len(kept) == 0 {
				continue
			}
			c.Renames = kept
		}
		if byImpact[c.Impact] == nil {
			byImpact[c.Impact] = map[string][]ConfigChange{}
		}
		byImpact[c.Impact][c.Change] = append(byImpact[c.Impact][c.Change], c)
	}

	for _, impact := range inOrder(byImpact, impactOrder) {
		group := ImpactGroup{Impact: impact}
		for _, rn := range renames {
			if renameCost[rn.From] == impact {
				group.Renames = append(group.Renames, rn)
			}
		}
		for _, change := range inOrder(byImpact[impact], changeOrder) {
			group.Changes = append(group.Changes, ChangeGroup{Change: change, Entries: byImpact[impact][change]})
		}
		report.Groups = append(report.Groups, group)
	}
	return report
}

// inOrder returns m's keys in the declared order, then any the order does not
// name, sorted. Walking the maps directly would move sections between runs, and
// walking only the declared order would silently drop an impact or change kind
// the registry has grown and this build has not heard of - and the action an
// operator needed with it.
func inOrder[V any](m map[string]V, order []string) []string {
	var known, unknown []string
	for _, name := range order {
		if _, ok := m[name]; ok {
			known = append(known, name)
		}
	}
	for name := range m {
		if !slices.Contains(order, name) {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	return append(known, unknown...)
}

// costRank orders impacts dearest first. One this build does not know ranks
// just below breaking: it cannot be assumed to be free.
func costRank(impact string) int {
	i := slices.Index(impactOrder, impact)
	switch {
	case i < 0:
		return 1
	case i == 0:
		return 0
	default:
		return i + 1
	}
}

// sortedByRelease puts entries in chain order, and within a release in a
// stable order, so two runs over the same registry produce the same report.
// Map iteration over the changelog's sections is otherwise random.
func sortedByRelease(all []ConfigChange, rank map[string]int) []ConfigChange {
	out := make([]ConfigChange, len(all))
	copy(out, all)
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].Release] != rank[out[j].Release] {
			return rank[out[i].Release] < rank[out[j].Release]
		}
		if out[i].Change != out[j].Change {
			return out[i].Change < out[j].Change
		}
		return firstName(out[i]) < firstName(out[j])
	})
	return out
}

func firstName(c ConfigChange) string {
	if len(c.Keys) > 0 {
		return c.Keys[0].Key
	}
	if len(c.Renames) > 0 {
		return c.Renames[0].From
	}
	return ""
}

// ReadChain reads migration.yaml - the declared order releases apply in.
// Scanned for list items rather than unmarshalled, the same way the scripts
// that write it read it back.
func ReadChain(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading the release chain: %w", err)
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "- ") {
			continue // a comment, a blank line, or the release_order: header
		}
		if name := strings.TrimSpace(strings.TrimPrefix(line, "- ")); name != "" {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s lists no releases", path)
	}
	return out, nil
}
