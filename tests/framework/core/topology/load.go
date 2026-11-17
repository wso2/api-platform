/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

package topology

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/wso2/api-platform/tests/framework/core/components"
)

// Default timeouts, applied when a suite names none.
const (
	DefaultBootTimeout        = 5 * time.Minute
	DefaultPropagationTimeout = 60 * time.Second
	DefaultParallel           = 2
)

// Resolved is a suite with defaults applied and matrices expanded.
type Resolved struct {
	Name     string
	Parallel int
	Timeouts Timeouts
	Cleanup  Cleanup

	// Blocks are fully expanded matrix variants.
	Blocks []ResolvedBlock

	// SkippedRunners records runners excluded by framework compatibility selection.
	SkippedRunners []SkippedRunner

	// SkippedBlocks records database variants excluded by framework compatibility selection.
	SkippedBlocks []SkippedBlock
}

// SkippedRunner records a runner excluded before its block is booted.
type SkippedRunner struct {
	Block  string
	Runner string
	Reason string
}

// SkippedBlock records a block excluded before its topology is booted.
type SkippedBlock struct {
	Block  string
	Reason string
}

// ResolvedBlock is one concrete topology variant.
type ResolvedBlock struct {
	// Name is the unique block identifier, including any matrix variant.
	Name string

	// Source is the block name as written, before matrix expansion.
	Source string

	// File is the blockFiles entry that declares the block, or empty when the suite file
	// declares it.
	File string

	// DB is the engine when exactly one component's db varies in this block; empty when none
	// or several vary (each component's own DB then holds its engine).
	DB components.DBType

	Parallel   int
	Components []ResolvedComponent
	Runners    []Runner

	// RunnersFrom is the source that supplies Runners at selection time, or empty when the
	// block declares them itself.
	RunnersFrom string
}

// ResolvedComponent is one component with its engine and wiring resolved.
type ResolvedComponent struct {
	// Def is the registered definition.
	Def *components.Definition

	// Version is the resolved image version, if one was configured.
	Version string

	// BuildFromSource indicates that the component has no configured image version and
	// should be built from the checked-out source.
	BuildFromSource bool

	// AddPoliciesFrom is the local policy tree used to build a custom gateway image.
	AddPoliciesFrom string

	// ReleasedPoliciesOnly builds only the policies a released Gateway ships; see Component.
	ReleasedPoliciesOnly bool

	// DB is the resolved component engine, or empty for a stateless component.
	DB components.DBType

	// DBCompatibility restricts a Platform Gateway database engine to compatible releases.
	DBCompatibility GatewayDBCompatibility

	// Image is the database server image selected for this component.
	Image components.ImageRef

	// Overlay is the block-supplied configuration overlay, if any.
	Overlay string

	// StagedFiles are block-scoped component resource source overrides.
	StagedFiles map[string]string

	// Replicas is the instance count.
	Replicas int

	// Wiring is the decoded, validated wiring value, or nil when the block supplied none.
	Wiring any

	// ExternalParameters are selection-time values passed to an external resolver.
	ExternalParameters map[string]string

	// DependsOn are block-specific boot-order dependencies.
	DependsOn []string
}

// AllDependencies returns definition and block-specific dependencies without duplicates.
func (c ResolvedComponent) AllDependencies() []string {
	var out []string
	if c.Def != nil {
		out = append(out, c.Def.DependsOn...)
	}
	for _, d := range c.DependsOn {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// EffectiveParallel returns the block concurrency, defaulting to one.
func (b *ResolvedBlock) EffectiveParallel() int {
	if b == nil || b.Parallel <= 0 {
		return 1
	}
	return b.Parallel
}

// PartitionKey returns a lowercase, URL-safe key derived from the block name.
func (b *ResolvedBlock) PartitionKey() string {
	if b == nil {
		return ""
	}
	var out strings.Builder
	for _, r := range strings.ToLower(b.Name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
		default:
			out.WriteRune('-')
		}
	}
	return strings.Trim(out.String(), "-")
}

// LoadFile reads and resolves a suite file, adding the blocks of the files it names in
// blockFiles.
func LoadFile(path string, registry *components.Registry) (*Resolved, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("topology: reading suite file %q: %w", path, err)
	}
	var suite Suite
	if err := decodeStrict(raw, &suite); err != nil {
		return nil, fmt.Errorf("topology: in suite file %q: parsing suite: %w", path, err)
	}
	// declaredIn records where each block name is declared, so a name used twice is reported
	// with both files rather than only the suite file.
	declaredIn := make(map[string]string, len(suite.Blocks))
	for _, block := range suite.Blocks {
		declaredIn[block.Name] = filepath.Base(path)
	}
	for _, name := range suite.BlockFiles {
		blocks, err := readBlockFile(filepath.Dir(path), name)
		if err != nil {
			return nil, fmt.Errorf("topology: in suite file %q: %w", path, err)
		}
		for _, block := range blocks {
			if first, seen := declaredIn[block.Name]; seen {
				return nil, fmt.Errorf("topology: in suite file %q: block %q is declared in both %q and %q",
					path, block.Name, first, name)
			}
			declaredIn[block.Name] = name
		}
		suite.Blocks = append(suite.Blocks, blocks...)
	}
	resolved, err := resolveAndValidate(&suite, registry)
	if err != nil {
		return nil, fmt.Errorf("topology: in suite file %q: %w", path, err)
	}
	for i := range resolved.Blocks {
		if file := declaredIn[resolved.Blocks[i].Source]; file != filepath.Base(path) {
			// Clean and slash-separated, as Git names it: ./blocks/a.yaml is blocks/a.yaml.
			resolved.Blocks[i].File = filepath.ToSlash(filepath.Clean(file))
		}
	}
	return resolved, nil
}

// readBlockFile reads the blocks of one blockFiles entry, relative to the suite directory.
func readBlockFile(dir, name string) ([]Block, error) {
	// IsLocal refuses an empty path, an absolute one and one that leaves the suite directory.
	if !filepath.IsLocal(name) {
		return nil, fmt.Errorf("blockFiles entry %q must be a path inside the suite file's directory", name)
	}
	path := filepath.Join(dir, name)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading block file %q: %w", name, err)
	}
	var file blockFile
	if err := decodeStrict(raw, &file); err != nil {
		return nil, fmt.Errorf("parsing block file %q: %w", name, err)
	}
	if len(file.Blocks) == 0 {
		return nil, fmt.Errorf("block file %q declares no blocks", name)
	}
	for i, block := range file.Blocks {
		if strings.TrimSpace(block.Name) == "" {
			return nil, fmt.Errorf("block file %q: block %d has no name", name, i+1)
		}
	}
	return file.Blocks, nil
}

// Load parses and resolves a suite from YAML.
//
// Parsing is strict and rejects unknown fields and multiple YAML documents. A suite that
// names blockFiles must be read with LoadFile, which knows where they are.
func Load(raw []byte, registry *components.Registry) (*Resolved, error) {
	if registry == nil {
		return nil, fmt.Errorf("topology: a component registry is required")
	}
	var suite Suite
	if err := decodeStrict(raw, &suite); err != nil {
		return nil, fmt.Errorf("topology: parsing suite: %w", err)
	}
	if len(suite.BlockFiles) > 0 {
		return nil, fmt.Errorf("topology: blockFiles are relative to the suite file; load it with LoadFile")
	}
	return resolveAndValidate(&suite, registry)
}

// decodeStrict decodes one YAML document, rejecting unknown fields and further documents.
func decodeStrict(raw []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple YAML documents are not allowed")
		}
		return err
	}
	return nil
}

func resolveAndValidate(suite *Suite, registry *components.Registry) (*Resolved, error) {
	if registry == nil {
		return nil, fmt.Errorf("topology: a component registry is required")
	}
	resolved, err := resolve(suite, registry)
	if err != nil {
		return nil, err
	}
	if err := Validate(resolved, registry); err != nil {
		return nil, err
	}
	return resolved, nil
}

// resolve applies defaults and expands database matrices.
func resolve(suite *Suite, registry *components.Registry) (*Resolved, error) {
	defaults := suite.Defaults.Components
	if len(suite.Defaults.DB) > 0 {
		if defaults == nil {
			defaults = make(map[string]ComponentDefaults, len(suite.Defaults.DB))
		} else {
			defaults = maps.Clone(defaults)
		}
		for name, db := range suite.Defaults.DB {
			if _, exists := defaults[name]; !exists {
				defaults[name] = ComponentDefaults{DB: db}
			}
		}
	}
	out := &Resolved{
		Name:     suite.Name,
		Parallel: suite.Defaults.Parallel,
		Timeouts: suite.Defaults.Timeouts,
		Cleanup:  suite.Defaults.Cleanup,
	}
	if out.Parallel <= 0 {
		out.Parallel = DefaultParallel
	}
	if out.Timeouts.Boot <= 0 {
		out.Timeouts.Boot = DefaultBootTimeout
	}
	if out.Timeouts.Propagation <= 0 {
		out.Timeouts.Propagation = DefaultPropagationTimeout
	}

	var errs errorList

	if err := validateDefaults(defaults, registry); err != nil {
		errs.add(err)
	}

	for i := range suite.Blocks {
		block := suite.Blocks[i]
		runners, err := parseRunnerTags(block.Name, block.Runners)
		if err != nil {
			errs.add(err)
			continue
		}
		block.Runners = runners
		variants, err := expandMatrix(&block)
		if err != nil {
			errs.add(err)
			continue
		}
		for _, variant := range variants {
			rb, err := resolveBlock(&block, variant, defaults, registry)
			if err != nil {
				errs.add(err)
				continue
			}
			out.Blocks = append(out.Blocks, *rb)
		}
	}

	if err := errs.err(); err != nil {
		return nil, err
	}
	return out, nil
}

// sweep is one component's resolved engine for one matrix combination.
type sweep struct {
	component string

	// db is the selected database engine.
	db components.DBType

	// image is the selected database variant.
	image DBVariant

	// name is this sweep's suffix piece, e.g. "postgres" or "sqlserver-2022-latest".
	name string
}

// variant is one concrete combination of every varying component's engine.
type variant struct {
	// name is the matrix suffix appended to the block name.
	name string

	// sweeps holds one entry per component whose engine varies in this combination.
	sweeps []sweep
}

func (v variant) sweepFor(component string) (sweep, bool) {
	for _, s := range v.sweeps {
		if s.component == component {
			return s, true
		}
	}
	return sweep{}, false
}

// matrixAxis is one component's resolved list of database variant keys to sweep.
type matrixAxis struct {
	component string
	variants  []string
}

// expandMatrix returns a block's variants: the cartesian product of its components' db.matrix.
func expandMatrix(block *Block) ([]variant, error) {
	var axes []matrixAxis
	for i := range block.Components {
		c := &block.Components[i]
		if !c.DB.IsMatrix() {
			continue
		}
		variants := c.DB.Variants
		if len(variants) == 0 {
			for _, engine := range c.DB.Matrix {
				key, _, ok := defaultVariant(engine)
				if !ok {
					return nil, fmt.Errorf("block %q: unsupported database engine %q", block.Name, engine)
				}
				variants = append(variants, key)
			}
		}
		seen := make(map[string]bool, len(variants))
		for _, key := range variants {
			if seen[key] {
				return nil, fmt.Errorf("block %q: db.matrix contains duplicate engine %q or variant", block.Name, dbEngineName(key))
			}
			seen[key] = true
			if _, ok := SupportedDBVariants[key]; !ok {
				return nil, fmt.Errorf("block %q: unsupported database variant %q", block.Name, key)
			}
		}
		axes = append(axes, matrixAxis{component: c.Name, variants: variants})
	}

	if len(axes) == 0 {
		return []variant{{}}, nil
	}

	combos := [][]string{{}}
	for _, axis := range axes {
		next := make([][]string, 0, len(combos)*len(axis.variants))
		for _, combo := range combos {
			for _, key := range axis.variants {
				next = append(next, append(append([]string(nil), combo...), key))
			}
		}
		combos = next
	}

	multiAxis := len(axes) > 1
	out := make([]variant, 0, len(combos))
	for _, combo := range combos {
		sweeps := make([]sweep, len(axes))
		parts := make([]string, len(axes))
		for i, axis := range axes {
			key := combo[i]
			db := SupportedDBVariants[key]
			suffix := variantSuffix(key, db)
			sweeps[i] = sweep{component: axis.component, db: db.Engine, image: db, name: suffix}
			parts[i] = suffix
			if multiAxis {
				parts[i] = multiAxisLabel(axis.component) + "-" + suffix
			}
		}
		out = append(out, variant{name: strings.Join(parts, "_"), sweeps: sweeps})
	}
	return out, nil
}

// multiAxisLabel shortens a component name for a multi-axis variant suffix
func multiAxisLabel(component string) string {
	return strings.TrimPrefix(component, "platform-")
}

// variantSuffix suffixes an engine: its bare name for the default variant, else the variant key.
func variantSuffix(key string, db DBVariant) string {
	if defaultKey, ok := DefaultDBVariants[db.Engine]; ok && key == defaultKey {
		return string(db.Engine)
	}
	return strings.ReplaceAll(key, ":", "-")
}

func dbEngineName(key string) string {
	if variant, ok := SupportedDBVariants[key]; ok {
		return string(variant.Engine)
	}
	return key
}

// componentEngine selects the component-specific or default engine.
func componentEngine(c *Component, v variant, defaults map[string]ComponentDefaults) components.DBType {
	if s, ok := v.sweepFor(c.Name); ok {
		return s.db
	}
	if c.DB.One != "" {
		return c.DB.One
	}
	if spec, ok := defaults[c.Name]; ok {
		return spec.DB.One
	}
	return ""
}

func componentVariant(c *Component, v variant, defaults map[string]ComponentDefaults) (string, DBVariant, bool) {
	if s, ok := v.sweepFor(c.Name); ok {
		if s.image.Engine == "" {
			key, image, ok := defaultVariant(s.db)
			return key, image, ok
		}
		return s.name, s.image, true
	}
	if c.DB.Variant != "" {
		variant, ok := SupportedDBVariants[c.DB.Variant]
		return c.DB.Variant, variant, ok
	}
	if c.DB.One != "" {
		key, variant, ok := defaultVariant(c.DB.One)
		return key, variant, ok
	}
	if spec, ok := defaults[c.Name]; ok {
		key := spec.DB.Variant
		if key == "" {
			key, _, ok = defaultVariant(spec.DB.One)
			if !ok {
				return "", DBVariant{}, false
			}
		}
		variant, ok := SupportedDBVariants[key]
		return key, variant, ok
	}
	return "", DBVariant{}, false
}

// engineFor resolves an engine, following store-sharing components to their owner.
func engineFor(
	c *Component, v variant, defaults map[string]ComponentDefaults, block *Block, registry *components.Registry,
) components.DBType {
	def, ok := registry.Lookup(c.Name)
	if !ok || def.DB == nil || def.DB.Owns() {
		return componentEngine(c, v, defaults)
	}

	ownerName := def.DB.SharesStoreWith
	for i := range block.Components {
		if owner := &block.Components[i]; owner.Name == ownerName {
			return componentEngine(owner, v, defaults)
		}
	}

	return componentEngine(&Component{Name: ownerName}, v, defaults)
}

// validateDefaults checks suite component defaults.
func validateDefaults(defaults map[string]ComponentDefaults, registry *components.Registry) error {
	var errs errorList
	for _, name := range sortedKeys(defaults) {
		spec := defaults[name]
		db := spec.DB
		if db.IsMatrix() {
			errs.addf("defaults.components[%q].db: a matrix is not allowed here; defaults are a fallback "+
				"and must name a single engine (declare the matrix on the component in the "+
				"block that should expand)", name)
			continue
		}
		def, ok := registry.Lookup(name)
		if !ok {
			errs.addf("defaults.components[%q]: unknown component (registered: %v)", name, registry.Names())
			continue
		}
		if len(spec.DBCompatibility) > 0 {
			if name != "platform-gateway" {
				errs.addf("defaults.components[%q].dbCompatibility: only platform-gateway supports Gateway database compatibility", name)
			}
			if def.DB == nil {
				errs.addf("defaults.components[%q].dbCompatibility: component has no storage", name)
			} else {
				for engine := range spec.DBCompatibility {
					if !def.DB.Supports(engine) {
						errs.addf("defaults.components[%q].dbCompatibility: component does not support db %q", name, engine)
					}
				}
			}
		}
		if db.IsZero() {
			continue
		}
		if def.DB == nil {
			errs.addf("defaults.components[%q].db: component has no storage, so it cannot be given an engine", name)
			continue
		}
		if !def.DB.Owns() {
			errs.addf("defaults.components[%q].db: component shares %q's store, so its engine follows %q "+
				"and cannot be set here", name, def.DB.SharesStoreWith, def.DB.SharesStoreWith)
			continue
		}
		if !db.One.Valid() {
			errs.addf("defaults.components[%q].db: unknown db type %q", name, db.One)
			continue
		}
		if !def.DB.Supports(db.One) {
			errs.addf("defaults.components[%q].db: component does not support db %q", name, db.One)
		}
	}
	return errs.err()
}

func sortedKeys(m map[string]ComponentDefaults) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func resolveBlock(
	block *Block, v variant, defaults map[string]ComponentDefaults, registry *components.Registry,
) (*ResolvedBlock, error) {
	name := block.Name
	if v.name != "" {
		name = block.Name + "/" + v.name
	}

	var singleAxisDB components.DBType
	if len(v.sweeps) == 1 {
		singleAxisDB = v.sweeps[0].db
	}

	rb := &ResolvedBlock{
		Name:     name,
		Source:   block.Name,
		DB:       singleAxisDB,
		Parallel: block.EffectiveParallel(),
		Runners:  block.Runners,

		RunnersFrom: block.RunnersFrom,
	}

	var errs errorList

	seen := map[string]bool{}
	for i := range block.Components {
		c := &block.Components[i]

		if seen[c.Name] {
			errs.addf("block %q: component %q listed twice (use replicas instead)", name, c.Name)
			continue
		}
		seen[c.Name] = true

		def, ok := registry.Lookup(c.Name)
		if !ok {
			errs.addf("block %q: unknown component %q (registered: %v)", name, c.Name, registry.Names())
			continue
		}
		if source := strings.TrimSpace(c.AddPoliciesFrom); source != "" {
			if c.Name != "platform-gateway" {
				errs.addf("block %q: component %q does not support addPoliciesFrom", name, c.Name)
			} else if filepath.IsAbs(source) {
				errs.addf("block %q: addPoliciesFrom must be a relative path, got %q", name, source)
			}
		} else if c.ReleasedPoliciesOnly {
			errs.addf("block %q: component %q sets releasedPoliciesOnly without addPoliciesFrom", name, c.Name)
		}

		version := c.Version
		if version == "" {
			version = defaults[c.Name].Version
		}
		if version != "" {
			if def.IsExternal() {
				errs.addf("block %q: external component %q does not support a version", name, c.Name)
				continue
			}
			versionedDef, versionErr := def.WithReleaseVersion(version)
			if versionErr != nil {
				errs.addf("block %q: %v", name, versionErr)
				continue
			}
			def = versionedDef
		}

		wiring, err := resolveWiring(block, name, c.Name, def)
		if err != nil {
			errs.add(err)
			continue
		}
		def, err = applyWiring(name, c.Name, def, wiring)
		if err != nil {
			errs.add(err)
			continue
		}

		dbType, err := def.ResolveDBType(engineFor(c, v, defaults, block, registry), "")
		if err != nil {
			errs.addf("block %q: %v", name, err)
			continue
		}
		if len(c.StagedFiles) > 0 {
			def, err = def.WithStagedFiles(c.StagedFiles)
			if err != nil {
				errs.addf("block %q: component %q: %v", name, c.Name, err)
				continue
			}
		}

		replicas := c.EffectiveReplicas()
		if replicas > 1 && def.IsExternal() {
			errs.addf("block %q: external component %q cannot have replicas (%d requested)",
				name, c.Name, replicas)
			continue
		}
		if replicas > 1 && def.AliasIsFixed {
			errs.addf("block %q: component %q has a fixed alias and cannot have replicas (%d requested)",
				name, c.Name, replicas)
			continue
		}
		// Extra aliases name one container; replicas would each claim them.
		if replicas > 1 && len(def.ExtraAliases) > 0 {
			errs.addf("block %q: component %q has extra aliases and cannot have replicas (%d requested)",
				name, c.Name, replicas)
			continue
		}
		// Wiring that names replicas is checked against the replicas this block runs.
		if bounded, ok := wiring.(interface{ ValidateReplicas(int) error }); ok {
			if err := bounded.ValidateReplicas(replicas); err != nil {
				errs.addf("block %q: component %q wiring: %v", name, c.Name, err)
				continue
			}
		}

		_, dbVariant, _ := componentVariant(c, v, defaults)
		rb.Components = append(rb.Components, ResolvedComponent{
			Def: def, Version: version, BuildFromSource: version == "", AddPoliciesFrom: strings.TrimSpace(c.AddPoliciesFrom),
			ReleasedPoliciesOnly: c.ReleasedPoliciesOnly, DB: dbType,
			DBCompatibility: maps.Clone(defaults[c.Name].DBCompatibility),
			Image:           dbVariant.Image, Overlay: c.Overlay, StagedFiles: maps.Clone(c.StagedFiles),
			Replicas: replicas, Wiring: wiring,
			DependsOn: append([]string(nil), c.DependsOn...),
		})
	}

	for target := range block.Wiring {
		if !seen[target] {
			errs.addf("block %q: wiring supplied for %q, which this block does not run", name, target)
		}
	}

	if err := errs.err(); err != nil {
		return nil, err
	}
	return rb, nil
}

// resolveWiring decodes and validates one component's block wiring.
func resolveWiring(
	block *Block, blockName, component string, def *components.Definition,
) (any, error) {
	node, present := block.Wiring[component]
	if !present {
		return nil, nil
	}
	if def.Wiring == nil {
		return nil, fmt.Errorf("block %q: component %q accepts no wiring", blockName, component)
	}
	value, err := def.Wiring.Decode(&node)
	if err != nil {
		return nil, fmt.Errorf("block %q: wiring for %q: %w", blockName, component, err)
	}
	return value, nil
}

// applyWiring returns the validated definition a component's wiring selects. A component
// without wiring, or without an ApplyWiring hook, keeps its definition.
func applyWiring(
	blockName, component string, def *components.Definition, wiring any,
) (*components.Definition, error) {
	if wiring == nil || def.ApplyWiring == nil {
		return def, nil
	}
	wired, err := def.ApplyWiring(def, wiring)
	if err != nil {
		return nil, fmt.Errorf("block %q: wiring for %q: %w", blockName, component, err)
	}
	if wired == nil {
		return nil, fmt.Errorf("block %q: wiring for %q selected no definition", blockName, component)
	}
	if wired.Name != def.Name {
		return nil, fmt.Errorf("block %q: wiring for %q renamed the component to %q", blockName, component, wired.Name)
	}
	if err := wired.Validate(); err != nil {
		return nil, fmt.Errorf("block %q: wiring for %q: %w", blockName, component, err)
	}
	return wired, nil
}

// Block returns a resolved block by name.
func (r *Resolved) Block(name string) (*ResolvedBlock, bool) {
	if r == nil {
		return nil, false
	}
	for i := range r.Blocks {
		if r.Blocks[i].Name == name {
			return &r.Blocks[i], true
		}
	}
	return nil, false
}

// BlockNames returns every resolved block name, in declaration order.
func (r *Resolved) BlockNames() []string {
	if r == nil {
		return nil
	}
	out := make([]string, 0, len(r.Blocks))
	for i := range r.Blocks {
		out = append(out, r.Blocks[i].Name)
	}
	return out
}
