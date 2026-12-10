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
	"os"
	"path/filepath"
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

	ChangeAdded          = "added"
	ChangeRemoved        = "removed"
	ChangeRenamed        = "renamed"
	ChangeRetyped        = "retyped"
	ChangeDefaultChanged = "default-changed"
)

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

// ConfigReport is every change across the span, grouped by what it costs.
type ConfigReport struct {
	Breaking   []ConfigChange
	Deprecated []ConfigChange
	Compatible []ConfigChange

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
func (r ConfigReport) Empty() bool {
	return len(r.Breaking) == 0 && len(r.Deprecated) == 0 && len(r.Compatible) == 0
}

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
	final := map[string]string{} // original name -> current name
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
		}
	}
	var renames []Rename
	for from, to := range final {
		if from != to {
			renames = append(renames, Rename{From: from, To: to})
		}
	}
	sort.Slice(renames, func(i, j int) bool { return renames[i].From < renames[j].From })

	// Keys that appeared and disappeared inside the span.
	added, removed := map[string]int{}, map[string]int{}
	for _, c := range all {
		for _, k := range c.Keys {
			switch c.Change {
			case ChangeAdded:
				added[k.Key] = rank[c.Release]
			case ChangeRemoved:
				removed[k.Key] = rank[c.Release]
			}
		}
	}
	vanished := map[string]bool{}
	for k, addedAt := range added {
		if removedAt, ok := removed[k]; ok && removedAt >= addedAt {
			vanished[k] = true
		}
	}

	report := ConfigReport{Renames: renames}
	for k := range vanished {
		report.Vanished = append(report.Vanished, k)
	}
	sort.Strings(report.Vanished)

	for _, c := range sortedByRelease(all, rank) {
		if c.Keys != nil {
			kept := c.Keys[:0:0]
			for _, k := range c.Keys {
				if !vanished[k.Key] {
					kept = append(kept, k)
				}
			}
			if len(kept) == 0 {
				continue // every key in the entry vanished inside the span
			}
			c.Keys = kept
		}
		switch c.Impact {
		case ImpactBreaking:
			report.Breaking = append(report.Breaking, c)
		case ImpactDeprecated:
			report.Deprecated = append(report.Deprecated, c)
		default:
			report.Compatible = append(report.Compatible, c)
		}
	}
	return report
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
