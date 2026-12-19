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
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/wso2/api-platform/tests/framework/core/components"
)

func testRegistry(t *testing.T) *components.Registry {
	t.Helper()

	type gwWiring struct {
		ControlPlaneHost string `yaml:"controlPlaneHost"`
		LogLevel         string `yaml:"logLevel"`
	}

	owner := &components.Definition{
		Name: "gateway-controller", Image: components.ImageRef{Ref: "gc:test"}, Alias: "gateway-controller",
		Endpoints: []components.Endpoint{{Name: "admin", Port: 9092, Scheme: "http"}},
		DB: &components.DBContract{
			Supported: []components.DBType{components.SQLite, components.Postgres, components.SQLServer},
			Schema: map[components.DBType][]string{
				components.Postgres:  {"gc.postgres.sql"},
				components.SQLServer: {"gc.sqlserver.sql"},
			},
			SelfMigrates: []components.DBType{components.SQLite},
			Env:          func(components.DSN) map[string]string { return nil },
		},
		Wiring: components.TypedWiring[gwWiring](),
	}
	runtime := &components.Definition{
		Name: "gateway-runtime", Image: components.ImageRef{Ref: "rt:test"}, Alias: "gateway-runtime",
		Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
		DependsOn: []string{"gateway-controller"},
	}
	sharer := &components.Definition{
		Name: "mock-platform-api", Image: components.ImageRef{Ref: "m:test"}, Alias: "mock-platform-api",
		Endpoints: []components.Endpoint{{Name: "https", Port: 9243, Scheme: "https"}},
		DB: &components.DBContract{
			Supported:       []components.DBType{components.SQLite, components.Postgres, components.SQLServer},
			SharesStoreWith: "gateway-controller",
			Env:             func(components.DSN) map[string]string { return nil },
		},
	}
	pgOnly := &components.Definition{
		Name: "api-portal", Image: components.ImageRef{Ref: "ap:test"}, Alias: "api-portal",
		Endpoints: []components.Endpoint{{Name: "http", Port: 9080, Scheme: "http"}},
		DB: &components.DBContract{
			Supported: []components.DBType{components.Postgres},
			Schema:    map[components.DBType][]string{components.Postgres: {"ap.postgres.sql"}},
			Env:       func(components.DSN) map[string]string { return nil },
		},
	}
	stateless := &components.Definition{
		Name: "mock-jwks", Image: components.ImageRef{Ref: "j:test"}, Alias: "mock-jwks",
		Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
	}
	fixed := &components.Definition{
		Name: "kafka", Image: components.ImageRef{Ref: "k:test"}, Alias: "kafka",
		AliasIsFixed: true,
		Endpoints:    []components.Endpoint{{Name: "tcp", Port: 9092, Scheme: "tcp"}},
	}

	r := components.NewRegistry()
	require.NoError(t, r.Register(owner))
	require.NoError(t, r.Register(runtime))
	require.NoError(t, r.Register(sharer))
	require.NoError(t, r.Register(pgOnly))
	require.NoError(t, r.Register(stateless))
	require.NoError(t, r.Register(fixed))
	require.NoError(t, r.Validate())
	return r
}

const minimalSuite = `
suite: api-platform-it
defaults:
  parallel: 3
  db:
    gateway-controller: sqlite
    api-portal: postgres
blocks:
  - name: gateway-core
    parallel: 2
    components:
      - name: gateway-controller
      - name: gateway-runtime
      - name: mock-jwks
    runners:
      - name: api-deploy
        features: [features/api_deploy.feature]
`

func load(t *testing.T, src string) (*Resolved, error) {
	t.Helper()
	return Load([]byte(src), testRegistry(t))
}

func gatewayVersionRegistry(t *testing.T) *components.Registry {
	t.Helper()
	registry := testRegistry(t)
	require.NoError(t, registry.Register(&components.Definition{
		Name: "platform-gateway", Image: components.ImageRef{Ref: "pg:test"}, Alias: "platform-gateway",
		Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
	}))
	require.NoError(t, registry.Validate())
	return registry
}

func TestLoadMinimal(t *testing.T) {
	r, err := load(t, minimalSuite)
	require.NoError(t, err)

	require.Equal(t, "api-platform-it", r.Name)
	require.Equal(t, 3, r.Parallel)
	require.Len(t, r.Blocks, 1)

	b := r.Blocks[0]
	require.Equal(t, "gateway-core", b.Name)
	require.Equal(t, 2, b.Parallel)
	require.Len(t, b.Components, 3)
}

func TestDefaultsAreApplied(t *testing.T) {
	t.Run("timeouts fall back when unstated", func(t *testing.T) {
		r, err := load(t, minimalSuite)
		require.NoError(t, err)
		require.Equal(t, DefaultBootTimeout, r.Timeouts.Boot)
		require.Equal(t, DefaultPropagationTimeout, r.Timeouts.Propagation)
	})

	t.Run("declared timeouts win", func(t *testing.T) {
		src := `
suite: s
defaults:
  db:
    gateway-controller: sqlite
    api-portal: postgres
  timeouts:
    boot: 90s
    propagation: 240s
blocks:
  - name: b
    components: [{name: mock-jwks}]
    runners: [{name: r, features: [f.feature]}]
`
		r, err := load(t, src)
		require.NoError(t, err)
		require.Equal(t, 90*time.Second, r.Timeouts.Boot)
		require.Equal(t, 240*time.Second, r.Timeouts.Propagation)
	})

	t.Run("cleanup retries are optional and resolved", func(t *testing.T) {
		src := `
suite: s
defaults:
  cleanup:
    max-attempts: 3
  db:
    gateway-controller: sqlite
blocks:
  - name: b
    components: [{name: gateway-controller}]
    runners: [{name: r, features: [f.feature]}]
`
		r, err := load(t, src)
		require.NoError(t, err)
		require.Equal(t, 3, r.Cleanup.MaxAttempts)

		defaultResolved, err := load(t, minimalSuite)
		require.NoError(t, err)
		require.Zero(t, defaultResolved.Cleanup.MaxAttempts)
	})

	t.Run("negative cleanup attempts are rejected", func(t *testing.T) {
		_, err := load(t, `
suite: s
defaults:
  cleanup:
    max-attempts: -1
blocks:
  - name: b
    components: [{name: mock-jwks}]
    runners: [{name: r, features: [f.feature]}]
`)
		require.ErrorContains(t, err, "cleanup max-attempts cannot be negative")
	})

	t.Run("a runner may not declare scenario concurrency", func(t *testing.T) {
		_, err := load(t, `
suite: s
blocks:
  - name: b
    components:
      - name: gateway-controller
    runners:
      - name: r
        concurrency: 4
        features: [features/api_deploy.feature]
`)
		require.Error(t, err)
		require.Contains(t, err.Error(), "concurrency")
	})
}

func TestComponentDefaultsResolveDatabaseAndVersion(t *testing.T) {
	src := `
suite: s
defaults:
  components:
    gateway-controller:
      db: sqlite
      version: legacy
blocks:
  - name: b
    components:
      - name: gateway-controller
        version: block-version
    runners: [{name: r, features: [f.feature]}]
`
	r, err := load(t, src)
	require.NoError(t, err)
	require.Len(t, r.Blocks, 1)
	require.Equal(t, components.SQLite, r.Blocks[0].Components[0].DB)
	require.Equal(t, "block-version", r.Blocks[0].Components[0].Version)
	require.Equal(t, "gc:block-version", r.Blocks[0].Components[0].Def.Image.Ref)
}

func TestComponentDefaultVersionAppliesWhenBlockOmitsIt(t *testing.T) {
	src := `
suite: s
defaults:
  components:
    gateway-controller:
      db: sqlite
      version: legacy
blocks:
  - name: b
    components: [{name: gateway-controller}]
    runners: [{name: r, features: [f.feature]}]
`
	r, err := load(t, src)
	require.NoError(t, err)
	require.Equal(t, "legacy", r.Blocks[0].Components[0].Version)
	require.Equal(t, "gc:legacy", r.Blocks[0].Components[0].Def.Image.Ref)
}

func TestAddPoliciesFromResolvesForPlatformGateway(t *testing.T) {
	r := testRegistry(t)
	require.NoError(t, r.Register(&components.Definition{
		Name: "platform-gateway", Image: components.ImageRef{Ref: "pg:test"}, Alias: "platform-gateway",
		Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
	}))
	require.NoError(t, r.Validate())

	resolved, err := Load([]byte(`
suite: s
blocks:
  - name: gateway
    components:
      - name: platform-gateway
        addPoliciesFrom: ../gateway-controllers/policies
    runners: [{name: r, features: [f.feature]}]
`), r)
	require.NoError(t, err)
	require.Equal(t, "../gateway-controllers/policies", resolved.Blocks[0].Components[0].AddPoliciesFrom)
	require.True(t, resolved.Blocks[0].Components[0].BuildFromSource)
}

func TestAddPoliciesFromRejectsUnsupportedAndAbsoluteValues(t *testing.T) {
	r := testRegistry(t)
	t.Run("unsupported component", func(t *testing.T) {
		_, err := Load([]byte(`
suite: s
blocks:
  - name: b
    components:
      - name: gateway-controller
        addPoliciesFrom: policies
    runners: [{name: r, features: [f.feature]}]
`), r)
		require.ErrorContains(t, err, "component \"gateway-controller\" does not support addPoliciesFrom")
	})

	t.Run("absolute path", func(t *testing.T) {
		pg := &components.Definition{
			Name: "platform-gateway", Image: components.ImageRef{Ref: "pg:test"}, Alias: "platform-gateway",
			Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
		}
		require.NoError(t, r.Register(pg))
		require.NoError(t, r.Validate())
		_, err := Load([]byte(`
suite: s
blocks:
  - name: b
    components:
      - name: platform-gateway
        addPoliciesFrom: /tmp/policies
    runners: [{name: r, features: [f.feature]}]
`), r)
		require.ErrorContains(t, err, "addPoliciesFrom must be a relative path")
	})
}

// releasedPoliciesOnly narrows what addPoliciesFrom builds, so on its own it means nothing and
// is refused rather than ignored.
func TestReleasedPoliciesOnlyNeedsAddPoliciesFrom(t *testing.T) {
	r := testRegistry(t)
	require.NoError(t, r.Register(&components.Definition{
		Name: "platform-gateway", Image: components.ImageRef{Ref: "pg:test"}, Alias: "platform-gateway",
		Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
	}))
	require.NoError(t, r.Validate())

	resolved, err := Load([]byte(`
suite: s
blocks:
  - name: b
    components:
      - name: platform-gateway
        addPoliciesFrom: ../gateway-controllers/policies
        releasedPoliciesOnly: true
    runners: [{name: r, features: [f.feature]}]
`), r)
	require.NoError(t, err)
	require.True(t, resolved.Blocks[0].Components[0].ReleasedPoliciesOnly)

	_, err = Load([]byte(`
suite: s
blocks:
  - name: b
    components:
      - name: platform-gateway
        releasedPoliciesOnly: true
    runners: [{name: r, features: [f.feature]}]
`), r)
	require.ErrorContains(t, err, "sets releasedPoliciesOnly without addPoliciesFrom")
}

func TestDBResolutionOrder(t *testing.T) {
	src := `
suite: s
defaults:
  db:
    gateway-controller: sqlite
    api-portal: postgres
blocks:
  - name: mixed
    components:
      - name: gateway-controller
        db: sqlite
      - name: api-portal
      - name: mock-jwks
    runners: [{name: r, features: [f.feature]}]
`
	r, err := load(t, src)
	require.NoError(t, err)
	b := r.Blocks[0]

	byName := map[string]ResolvedComponent{}
	for _, c := range b.Components {
		byName[c.Def.Name] = c
	}

	require.Equal(t, components.SQLite, byName["gateway-controller"].DB)
	require.Equal(t, components.Postgres, byName["api-portal"].DB)
	require.Empty(t, byName["mock-jwks"].DB)
}

func TestMatrixExpansion(t *testing.T) {
	src := `
suite: s
defaults:
  db:
    gateway-controller: sqlite
    api-portal: postgres
blocks:
  - name: gateway-core
    components:
      - name: gateway-controller
        db:
          matrix: [sqlite, postgres, sqlserver]
      - name: mock-platform-api
      - name: api-portal
    runners: [{name: r, features: [f.feature]}]
`
	r, err := load(t, src)
	require.NoError(t, err)

	require.Len(t, r.Blocks, 3)
	require.Equal(t, []string{"gateway-core/sqlite", "gateway-core/postgres", "gateway-core/sqlserver"},
		r.BlockNames())

	for _, b := range r.Blocks {
		require.Equal(t, "gateway-core", b.Source)
	}

	lite, ok := r.Block("gateway-core/sqlite")
	require.True(t, ok)
	require.Equal(t, components.SQLite, lite.DB)

	byName := map[string]ResolvedComponent{}
	for _, c := range lite.Components {
		byName[c.Def.Name] = c
	}

	require.Equal(t, components.SQLite, byName["gateway-controller"].DB)

	require.Equal(t, components.Postgres, byName["api-portal"].DB,
		"an independent sibling must keep its own engine across the matrix component's variants")

	require.Equal(t, components.SQLite, byName["mock-platform-api"].DB,
		"a sharer must follow its owner's engine through the matrix")
}

func TestMultiAxisLabel(t *testing.T) {
	require.Equal(t, "api", multiAxisLabel("platform-api"))
	require.Equal(t, "gateway", multiAxisLabel("platform-gateway"))
	require.Equal(t, "gateway-controller", multiAxisLabel("gateway-controller"),
		"a component without the platform- prefix is used as is")
}

func TestMultiAxisMatrixExpansion(t *testing.T) {
	r := testRegistry(t)
	require.NoError(t, r.Register(&components.Definition{
		Name: "platform-gateway", Image: components.ImageRef{Ref: "pg:test"}, Alias: "platform-gateway",
		Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
		DB: &components.DBContract{
			Supported: []components.DBType{components.SQLite, components.Postgres, components.SQLServer},
			Schema: map[components.DBType][]string{
				components.Postgres:  {"pg.postgres.sql"},
				components.SQLServer: {"pg.sqlserver.sql"},
			},
			SelfMigrates: []components.DBType{components.SQLite},
			Env:          func(components.DSN) map[string]string { return nil },
		},
	}))
	require.NoError(t, r.Validate())

	src := `
suite: s
defaults:
  db:
    api-portal: postgres
blocks:
  - name: mx
    components:
      - name: gateway-controller
        db:
          matrix: [sqlite, postgres]
      - name: platform-gateway
        db:
          matrix: [sqlite, postgres, sqlserver]
      - name: mock-platform-api
      - name: api-portal
    runners: [{name: r, features: [f.feature]}]
`
	resolved, err := Load([]byte(src), r)
	require.NoError(t, err)

	require.Len(t, resolved.Blocks, 6, "2 platform-api engines x 3 platform-gateway engines must multiply")

	seen := map[string]bool{}
	for _, b := range resolved.Blocks {
		require.Equal(t, "mx", b.Source)
		require.False(t, seen[b.Name], "block name %q must be unique", b.Name)
		seen[b.Name] = true

		require.Empty(t, b.DB,
			"ResolvedBlock.DB is only meaningful for a single varying component; it stays empty when two or more vary")

		byName := map[string]ResolvedComponent{}
		for _, c := range b.Components {
			byName[c.Def.Name] = c
		}

		require.Contains(t, b.Name, "gateway-controller-"+string(byName["gateway-controller"].DB))
		require.Contains(t, b.Name, "gateway-"+string(byName["platform-gateway"].DB),
			"platform-gateway's multi-axis label drops the platform- prefix to stay under the testbench partition-key budget")

		require.Equal(t, components.Postgres, byName["api-portal"].DB,
			"an independent sibling must keep its own engine across every combination")
		require.Equal(t, byName["gateway-controller"].DB, byName["mock-platform-api"].DB,
			"a sharer must follow its owner's engine through every combination")
	}

	want := map[[2]components.DBType]bool{}
	for _, papi := range []components.DBType{components.SQLite, components.Postgres} {
		for _, gw := range []components.DBType{components.SQLite, components.Postgres, components.SQLServer} {
			want[[2]components.DBType{papi, gw}] = false
		}
	}
	for _, b := range resolved.Blocks {
		byName := map[string]ResolvedComponent{}
		for _, c := range b.Components {
			byName[c.Def.Name] = c
		}
		combo := [2]components.DBType{byName["gateway-controller"].DB, byName["platform-gateway"].DB}
		_, expected := want[combo]
		require.True(t, expected, "unexpected combination %v", combo)
		want[combo] = true
	}
	for combo, hit := range want {
		require.True(t, hit, "combination %v was never produced", combo)
	}
}

func TestMultiAxisMatrixImageResolution(t *testing.T) {
	r := testRegistry(t)
	// c1/c2, not gateway-controller/platform-gateway: those names leave no room under the
	// testbench partition-key budget once versioned matrix keys lengthen the block name.
	for _, name := range []string{"c1", "c2"} {
		require.NoError(t, r.Register(&components.Definition{
			Name: name, Image: components.ImageRef{Ref: name + ":test"}, Alias: name,
			Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
			DB: &components.DBContract{
				Supported: []components.DBType{components.SQLite, components.Postgres, components.SQLServer},
				Schema: map[components.DBType][]string{
					components.Postgres:  {name + ".postgres.sql"},
					components.SQLServer: {name + ".sqlserver.sql"},
				},
				SelfMigrates: []components.DBType{components.SQLite},
				Env:          func(components.DSN) map[string]string { return nil },
			},
		}))
	}
	require.NoError(t, r.Validate())

	src := `
suite: s
defaults:
  db:
    api-portal: postgres
blocks:
  - name: mx
    components:
      - name: c1
        db:
          matrix: [postgres:17-alpine, sqlite]
      - name: c2
        db:
          matrix: [sqlserver:2022-latest, postgres:16-alpine]
      - name: api-portal
    runners: [{name: r, features: [f.feature]}]
`
	resolved, err := Load([]byte(src), r)
	require.NoError(t, err)
	require.Len(t, resolved.Blocks, 4, "2 c1 variants x 2 c2 variants must multiply")

	wantC1Image := map[components.DBType]components.ImageRef{
		components.Postgres: SupportedDBVariants["postgres:17-alpine"].Image,
		components.SQLite:   SupportedDBVariants["sqlite"].Image,
	}
	wantC2Image := map[components.DBType]components.ImageRef{
		components.SQLServer: SupportedDBVariants["sqlserver:2022-latest"].Image,
		components.Postgres:  SupportedDBVariants["postgres:16-alpine"].Image,
	}

	for _, b := range resolved.Blocks {
		byName := map[string]ResolvedComponent{}
		for _, c := range b.Components {
			byName[c.Def.Name] = c
		}
		c1, c2 := byName["c1"], byName["c2"]

		require.Equal(t, wantC1Image[c1.DB], c1.Image, "c1 must resolve its own sweep's image, not c2's")
		require.Equal(t, wantC2Image[c2.DB], c2.Image, "c2 must resolve its own sweep's image, not c1's")

		if c1.DB == components.Postgres {
			require.Contains(t, b.Name, "c1-postgres-17-alpine")
		}
		if c2.DB == components.Postgres {
			require.Contains(t, b.Name, "c2-postgres")
			require.NotContains(t, b.Name, "c2-postgres-17-alpine")
		}
	}
}

func TestStrictParsing(t *testing.T) {
	t.Run("an unknown key is rejected", func(t *testing.T) {
		src := `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    paralell: 4
    components: [{name: mock-jwks}]
    runners: [{name: r, features: [f.feature]}]
`
		_, err := load(t, src)
		require.ErrorContains(t, err, "paralell")
	})

	t.Run("a stale version key is rejected", func(t *testing.T) {
		_, err := load(t, "version: 1\nsuite: s\nblocks: []\n")
		require.ErrorContains(t, err, "field version not found")
	})

	t.Run("a second YAML document is rejected", func(t *testing.T) {
		_, err := load(t, "suite: s\nblocks: []\n---\nsuite: ignored\n")
		require.ErrorContains(t, err, "multiple YAML documents")
	})

	t.Run("unknown fields in a database mapping are rejected", func(t *testing.T) {
		_, err := load(t, `
suite: s
blocks:
  - name: b
    components:
      - name: gateway-controller
        db: {matrix: [sqlite], matrx: [postgres]}
    runners: [{name: r, features: [f.feature]}]
`)
		require.ErrorContains(t, err, `unknown db field "matrx"`)
	})
}

func TestWiring(t *testing.T) {
	t.Run("typed wiring decodes", func(t *testing.T) {
		src := `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: gateway-controller}]
    wiring:
      gateway-controller:
        controlPlaneHost: platform-api:9443
        logLevel: debug
    runners: [{name: r, features: [f.feature]}]
`
		r, err := load(t, src)
		require.NoError(t, err)
		require.NotNil(t, r.Blocks[0].Components[0].Wiring)
	})

	t.Run("an unknown wiring key is rejected", func(t *testing.T) {
		src := `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: gateway-controller}]
    wiring:
      gateway-controller:
        controlPlainHost: oops
    runners: [{name: r, features: [f.feature]}]
`
		_, err := load(t, src)
		require.ErrorContains(t, err, "controlPlainHost")
	})

	t.Run("wiring for a component that accepts none is rejected", func(t *testing.T) {
		src := `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-jwks}]
    wiring:
      mock-jwks: {anything: 1}
    runners: [{name: r, features: [f.feature]}]
`
		_, err := load(t, src)
		require.ErrorContains(t, err, "accepts no wiring")
	})

	t.Run("wiring for an absent component is rejected", func(t *testing.T) {
		src := `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-jwks}]
    wiring:
      gateway-controller: {logLevel: debug}
    runners: [{name: r, features: [f.feature]}]
`
		_, err := load(t, src)
		require.ErrorContains(t, err, "which this block does not run")
	})
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name, src, wants string
	}{
		{
			name: "unknown component",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: no-such-thing}]
    runners: [{name: r, features: [f.feature]}]
`,
			wants: `unknown component "no-such-thing"`,
		},
		{
			name: "component listed twice",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-jwks}, {name: mock-jwks}]
    runners: [{name: r, features: [f.feature]}]
`,
			wants: "listed twice (use replicas instead)",
		},
		{
			name: "unsupported engine for a component",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: api-portal, db: sqlite}]
    runners: [{name: r, features: [f.feature]}]
`,
			wants: `does not support db "sqlite"`,
		},
		{
			name: "replicas on a fixed alias",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: kafka, replicas: 2}]
    runners: [{name: r, features: [f.feature]}]
`,
			wants: "fixed alias and cannot have replicas",
		},
		{
			name: "duplicate block name",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: dup
    components: [{name: mock-jwks}]
    runners: [{name: r, features: [a.feature]}]
  - name: dup
    components: [{name: mock-jwks}]
    runners: [{name: r, features: [b.feature]}]
`,
			wants: `duplicate block name "dup"`,
		},
		{
			name: "block with no runners",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-jwks}]
    runners: []
`,
			wants: "boot and do nothing",
		},
		{
			name: "missing dependency in block",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: gateway-runtime}]
    runners: [{name: r, features: [f.feature]}]
`,
			wants: "which this block does not run",
		},
		{
			name: "sharer without its owner",
			src: `
suite: s
defaults: {db: {gateway-controller: postgres, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-platform-api}]
    runners: [{name: r, features: [f.feature]}]
`,
			wants: "is not in this block",
		},
		{
			name: "replicated sharer",
			src: `
suite: s
defaults: {db: {gateway-controller: postgres, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: gateway-controller}, {name: mock-platform-api, replicas: 2}]
    runners: [{name: r, features: [f.feature]}]
`,
			wants: "cannot be replicated",
		},
		{
			name: "duplicate runner name",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-jwks}]
    runners:
      - {name: r, features: [a.feature]}
      - {name: r, features: [b.feature]}
`,
			wants: `duplicate runner name "r"`,
		},
		{
			name: "feature bound to two runners",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-jwks}]
    runners:
      - {name: one, features: [shared.feature]}
      - {name: two, features: [shared.feature]}
`,
			wants: "would run more than once",
		},
		{
			name: "absolute overlay path",
			src: `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-jwks, overlay: /etc/whatever.toml}]
    runners: [{name: r, features: [f.feature]}]
`,
			wants: "must be repo-relative",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, tc.src)
			require.Error(t, err)
			require.ErrorContains(t, err, tc.wants)
		})
	}
}

func TestBlockFiles(t *testing.T) {
	// writeSuite writes a suite and its block files into a new directory and returns the
	// suite path.
	writeSuite := func(t *testing.T, suite string, files map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		for name, content := range files {
			path := filepath.Join(dir, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		}
		path := filepath.Join(dir, "suite.yaml")
		require.NoError(t, os.WriteFile(path, []byte(suite), 0o644))
		return path
	}
	const head = `
suite: s
defaults: {parallel: 3, db: {gateway-controller: sqlite, api-portal: postgres}}
`
	block := func(name string) string {
		return `
  - name: ` + name + `
    components: [{name: mock-jwks}]
    runners: [{name: r, features: [features/` + name + `.feature]}]
`
	}

	t.Run("blocks are added after the suite's own, in the order listed", func(t *testing.T) {
		path := writeSuite(t, head+"blocks:"+block("inline")+`
blockFiles:
  - blocks/one.yaml
  - blocks/two.yaml
`, map[string]string{
			"blocks/one.yaml": "blocks:" + block("a") + block("b"),
			"blocks/two.yaml": "blocks:" + block("c"),
		})
		r, err := LoadFile(path, testRegistry(t))
		require.NoError(t, err)
		require.Equal(t, 3, r.Parallel)
		var names []string
		for _, b := range r.Blocks {
			names = append(names, b.Name)
		}
		require.Equal(t, []string{"inline", "a", "b", "c"}, names)

		files := map[string]string{}
		for _, b := range r.Blocks {
			files[b.Name] = b.File
		}
		require.Equal(t, map[string]string{
			"inline": "", "a": "blocks/one.yaml", "b": "blocks/one.yaml", "c": "blocks/two.yaml",
		}, files, "each block records the file that declares it")
	})

	t.Run("a block file is recorded in its clean form", func(t *testing.T) {
		path := writeSuite(t, head+"blockFiles: [./blocks/../blocks/one.yaml]\n", map[string]string{
			"blocks/one.yaml": "blocks:" + block("a"),
		})
		r, err := LoadFile(path, testRegistry(t))
		require.NoError(t, err)
		require.Equal(t, "blocks/one.yaml", r.Blocks[0].File)
	})

	t.Run("a block name used in two files is rejected", func(t *testing.T) {
		path := writeSuite(t, head+"blockFiles: [blocks/one.yaml, blocks/two.yaml]\n", map[string]string{
			"blocks/one.yaml": "blocks:" + block("a"),
			"blocks/two.yaml": "blocks:" + block("a"),
		})
		_, err := LoadFile(path, testRegistry(t))
		require.ErrorContains(t, err, `block "a" is declared in both "blocks/one.yaml" and "blocks/two.yaml"`)
	})

	t.Run("a block file name that repeats a suite block is reported with both files", func(t *testing.T) {
		path := writeSuite(t, head+"blocks:"+block("a")+"\nblockFiles: [blocks/one.yaml]\n", map[string]string{
			"blocks/one.yaml": "blocks:" + block("a"),
		})
		_, err := LoadFile(path, testRegistry(t))
		require.ErrorContains(t, err, `block "a" is declared in both "suite.yaml" and "blocks/one.yaml"`)
	})

	t.Run("an unnamed block is reported with its file and position", func(t *testing.T) {
		path := writeSuite(t, head+"blockFiles: [blocks/one.yaml]\n", map[string]string{
			"blocks/one.yaml": "blocks:" + block("a") + `
  - components: [{name: mock-jwks}]
    runners: [{name: r, features: [features/unnamed.feature]}]
`,
		})
		_, err := LoadFile(path, testRegistry(t))
		require.ErrorContains(t, err, `block file "blocks/one.yaml": block 2 has no name`)
	})

	t.Run("a malformed block file is reported with its name", func(t *testing.T) {
		path := writeSuite(t, head+"blockFiles: [blocks/bad.yaml]\n", map[string]string{
			"blocks/bad.yaml": "blocks: [\n",
		})
		_, err := LoadFile(path, testRegistry(t))
		require.ErrorContains(t, err, `parsing block file "blocks/bad.yaml"`)
	})

	t.Run("a missing block file is an error", func(t *testing.T) {
		path := writeSuite(t, head+"blockFiles: [blocks/missing.yaml]\n", nil)
		_, err := LoadFile(path, testRegistry(t))
		require.ErrorContains(t, err, `reading block file "blocks/missing.yaml"`)
	})

	t.Run("a block file without blocks is an error", func(t *testing.T) {
		path := writeSuite(t, head+"blockFiles: [blocks/empty.yaml]\n", map[string]string{
			"blocks/empty.yaml": "blocks: []\n",
		})
		_, err := LoadFile(path, testRegistry(t))
		require.ErrorContains(t, err, "declares no blocks")
	})

	t.Run("a block file holds only blocks", func(t *testing.T) {
		path := writeSuite(t, head+"blockFiles: [blocks/one.yaml]\n", map[string]string{
			"blocks/one.yaml": "defaults: {parallel: 9}\nblocks:" + block("a"),
		})
		_, err := LoadFile(path, testRegistry(t))
		require.ErrorContains(t, err, "field defaults not found")
	})

	for _, entry := range []string{"/etc/blocks.yaml", "../blocks.yaml", "blocks/../../blocks.yaml", "\"\""} {
		t.Run("a block file path outside the suite directory is rejected: "+entry, func(t *testing.T) {
			path := writeSuite(t, head+"blockFiles: ["+entry+"]\n", nil)
			_, err := LoadFile(path, testRegistry(t))
			require.ErrorContains(t, err, "must be a path inside the suite file's directory")
		})
	}

	t.Run("Load without a file location refuses block files", func(t *testing.T) {
		_, err := load(t, head+"blockFiles: [blocks/one.yaml]\n")
		require.ErrorContains(t, err, "load it with LoadFile")
	})
}

func TestAllProblemsReportedAtOnce(t *testing.T) {
	src := `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: nope}, {name: also-nope}]
    runners: [{name: r, features: [f.feature]}]
`
	_, err := load(t, src)
	require.ErrorContains(t, err, `unknown component "nope"`)
	require.ErrorContains(t, err, `unknown component "also-nope"`)
}

func TestValidateFeatureFiles(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "features"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "features", "api_deploy.feature"),
		[]byte("Feature: x\n"), 0o644))

	r, err := load(t, minimalSuite)
	require.NoError(t, err)

	t.Run("an existing feature passes", func(t *testing.T) {
		require.NoError(t, ValidateFeatureFiles(r, root))
	})

	t.Run("a missing feature is caught", func(t *testing.T) {
		require.ErrorContains(t, ValidateFeatureFiles(r, t.TempDir()), "does not exist")
	})

	t.Run("a non-feature path is caught", func(t *testing.T) {
		other := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(other, "features"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(other, "features", "api_deploy.feature"),
			[]byte("x"), 0o644))

		bad := `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-jwks}]
    runners: [{name: r, features: [features/notes.txt]}]
`
		rb, err := load(t, bad)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(other, "features", "notes.txt"), []byte("x"), 0o644))
		require.ErrorContains(t, ValidateFeatureFiles(rb, other), "is not a .feature file")
	})
}

func TestValidateHooks(t *testing.T) {
	src := `
suite: s
defaults: {db: {gateway-controller: sqlite, api-portal: postgres}}
blocks:
  - name: b
    components: [{name: mock-jwks}]
    runners: [{name: r, features: [f.feature], hook: restartBetweenScenarios}]
`
	r, err := load(t, src)
	require.NoError(t, err)

	t.Run("a registered hook passes", func(t *testing.T) {
		require.NoError(t, ValidateHooks(r, map[string]bool{"restartBetweenScenarios": true}))
	})

	t.Run("an unknown hook is caught and lists what is registered", func(t *testing.T) {
		err := ValidateHooks(r, map[string]bool{"somethingElse": true})
		require.ErrorContains(t, err, `unknown hook "restartBetweenScenarios"`)
		require.ErrorContains(t, err, "registered: somethingElse")
	})
}

func TestNilInputs(t *testing.T) {
	t.Run("validation functions reject a nil resolved suite", func(t *testing.T) {
		require.ErrorContains(t, Validate(nil, nil), "resolved suite is required")
		require.ErrorContains(t, ValidateFeatureFiles(nil, ""), "resolved suite is required")
		require.ErrorContains(t, ValidateHooks(nil, nil), "resolved suite is required")
	})

	t.Run("selection rejects a nil resolved suite", func(t *testing.T) {
		_, err := (Selection{}).Apply(nil)
		require.ErrorContains(t, err, "resolved suite is required")
	})

	t.Run("summary helpers handle nil values", func(t *testing.T) {
		require.Nil(t, Summarize(nil))
		require.Empty(t, (*ResolvedBlock)(nil).PartitionKey())
		require.Equal(t, 1, (*ResolvedBlock)(nil).EffectiveParallel())
		block, ok := (*Resolved)(nil).Block("missing")
		require.Nil(t, block)
		require.False(t, ok)
		require.Empty(t, (*Resolved)(nil).BlockNames())
		require.Equal(t, 1, (*Block)(nil).EffectiveParallel())
		require.Equal(t, 1, (*Component)(nil).EffectiveReplicas())
		require.NotPanics(t, func() { PrintList(nil, nil) })
	})

	t.Run("resolved components without definitions are reported", func(t *testing.T) {
		r := &Resolved{Name: "suite", Blocks: []ResolvedBlock{{
			Name: "block", Components: []ResolvedComponent{{}},
		}}}
		require.ErrorContains(t, Validate(r, nil), "component has no definition")
		require.Empty(t, r.Blocks[0].Components[0].AllDependencies())
		require.NotPanics(t, func() { Summarize(r) })
	})
}

func TestPartitionKey(t *testing.T) {
	cases := map[string]string{
		"gateway-analytics":     "gateway-analytics",
		"gateway-core/postgres": "gateway-core-postgres", // matrix variants must not share one
		"gateway-core/sqlite":   "gateway-core-sqlite",
		"Gateway Core":          "gateway-core", // URL-safe: lowercased, spaces dashed
		"-gateway-":             "gateway",      // no leading or trailing dash to double up
	}
	for name, want := range cases {
		b := &ResolvedBlock{Name: name}
		require.Equal(t, want, b.PartitionKey(), "partition key for block %q", name)
	}
}

func TestPartitionKeysMustNotCollide(t *testing.T) {
	const src = `
suite: api-platform-it
defaults:
  parallel: 2
  db:
    gateway-controller: sqlite
    api-portal: postgres
blocks:
  - name: gateway.analytics
    components:
      - name: mock-jwks
    runners:
      - name: one
        features: [features/api_deploy.feature]
  - name: gateway-analytics
    components:
      - name: mock-jwks
    runners:
      - name: two
        features: [features/api_errors.feature]
`
	_, err := load(t, src)
	require.ErrorContains(t, err, "partition key")
	require.ErrorContains(t, err, "gateway.analytics")
	require.ErrorContains(t, err, "gateway-analytics")
}

func TestPartitionKeyMustFitTheTestbenchLimit(t *testing.T) {
	const src = `
suite: api-platform-it
defaults:
  parallel: 2
  db:
    gateway-controller: sqlite
    api-portal: postgres
blocks:
  - name: this-block-name-is-deliberately-long-enough-to-exceed-the-testbench-partition-key-limit
    components:
      - name: mock-jwks
    runners:
      - name: one
        features: [features/api_deploy.feature]
`
	_, err := load(t, src)
	require.ErrorContains(t, err, "partition key")
	require.ErrorContains(t, err, "64 characters")
}

func TestDBSpecGrammar(t *testing.T) {
	decode := func(t *testing.T, src string) (DBSpec, error) {
		t.Helper()
		var holder struct {
			DB DBSpec `yaml:"db"`
		}
		err := yaml.Unmarshal([]byte(src), &holder)
		return holder.DB, err
	}

	t.Run("scalar is a single engine", func(t *testing.T) {
		got, err := decode(t, "db: postgres")
		require.NoError(t, err)
		require.Equal(t, components.Postgres, got.One)
		require.Equal(t, "postgres:16-alpine", got.Variant)
		require.False(t, got.IsMatrix())
		require.False(t, got.IsZero())
	})

	t.Run("versioned scalar selects a supported variant", func(t *testing.T) {
		got, err := decode(t, "db: postgres:17-alpine")
		require.NoError(t, err)
		require.Equal(t, components.Postgres, got.One)
		require.Equal(t, "postgres:17-alpine", got.Variant)
	})

	t.Run("scalar aliases follow scalar validation", func(t *testing.T) {
		got, err := decode(t, "engine: &engine postgres\ndb: *engine")
		require.NoError(t, err)
		require.Equal(t, components.Postgres, got.One)
		require.Equal(t, "postgres:16-alpine", got.Variant)
	})

	t.Run("mapping form declares a matrix", func(t *testing.T) {
		got, err := decode(t, "db: {matrix: [sqlite, postgres, sqlserver]}")
		require.NoError(t, err)
		require.True(t, got.IsMatrix())
		require.Equal(t,
			[]components.DBType{components.SQLite, components.Postgres, components.SQLServer},
			got.Matrix)
		require.Empty(t, got.One)
	})

	t.Run("mapping aliases follow matrix validation", func(t *testing.T) {
		got, err := decode(t, "engines: &engines {matrix: [sqlite, postgres]}\ndb: *engines")
		require.NoError(t, err)
		require.Equal(t, []components.DBType{components.SQLite, components.Postgres}, got.Matrix)
	})

	t.Run("absent means fall back to defaults.components", func(t *testing.T) {
		got, err := decode(t, "other: value")
		require.NoError(t, err)
		require.True(t, got.IsZero())
	})

	t.Run("a bare list is refused and says what to write instead", func(t *testing.T) {
		_, err := decode(t, "db: [sqlite, postgres]")
		require.Error(t, err)
		require.ErrorContains(t, err, "bare list is not accepted")
		require.ErrorContains(t, err, "matrix")
	})

	t.Run("an empty matrix is an error, not a silent single engine", func(t *testing.T) {
		_, err := decode(t, "db: {matrix: []}")
		require.Error(t, err)
		require.ErrorContains(t, err, "empty")
	})

	t.Run("mapping form retains versioned variant keys", func(t *testing.T) {
		got, err := decode(t, "db: {matrix: [postgres:16-alpine, postgres:17-alpine]}")
		require.NoError(t, err)
		require.Equal(t, []string{"postgres:16-alpine", "postgres:17-alpine"}, got.Variants)
		require.Equal(t, []components.DBType{components.Postgres, components.Postgres}, got.Matrix)
	})

	t.Run("unsupported variants are rejected", func(t *testing.T) {
		_, err := decode(t, "db: postgres:15-alpine")
		require.ErrorContains(t, err, "unsupported database variant")
	})
}

func TestBlocksCanSelectDifferentDatabaseVariants(t *testing.T) {
	registry := testRegistry(t)
	raw := []byte(`
suite: variants
blocks:
  - name: postgres-16
    components:
      - name: gateway-controller
        db: postgres:16-alpine
    runners:
      - name: smoke-16
        features: [smoke.feature]
  - name: postgres-17
    components:
      - name: gateway-controller
        db: postgres:17-alpine
    runners:
      - name: smoke-17
        features: [smoke-17.feature]
`)
	resolved, err := Load(raw, registry)
	require.NoError(t, err)
	require.Len(t, resolved.Blocks, 2)
	require.Equal(t, "postgres:16-alpine", resolved.Blocks[0].Components[0].Image.Ref)
	require.Equal(t, "postgres:17-alpine", resolved.Blocks[1].Components[0].Image.Ref)
}

func TestExpandMatrixFindsTheVaryingComponent(t *testing.T) {
	t.Run("no matrix yields one unsuffixed variant", func(t *testing.T) {
		got, err := expandMatrix(&Block{
			Name: "gateway-jwt",
			Components: []Component{
				{Name: "platform-gateway"},
				{Name: "testbench"},
			},
		})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Empty(t, got[0].name, "a non-expanding block keeps its unsuffixed name")
		require.Empty(t, got[0].sweeps)
	})

	t.Run("one matrix yields one variant per engine, naming the component", func(t *testing.T) {
		got, err := expandMatrix(&Block{
			Name: "gateway-core",
			Components: []Component{
				{Name: "platform-gateway", DB: DBSpec{
					Matrix: []components.DBType{components.SQLite, components.Postgres},
				}},
				{Name: "platform-api", DB: DBSpec{One: components.Postgres}},
			},
		})
		require.NoError(t, err)
		require.Len(t, got, 2)
		for i, want := range []components.DBType{components.SQLite, components.Postgres} {
			require.Equal(t, string(want), got[i].name,
				"a single-axis matrix keeps the bare engine name as the block suffix")
			require.Len(t, got[i].sweeps, 1)
			require.Equal(t, want, got[i].sweeps[0].db)
			require.Equal(t, "platform-gateway", got[i].sweeps[0].component,
				"the sweep must record which component it varies")
		}
	})

	t.Run("two matrices in one block expand to their cartesian product", func(t *testing.T) {
		got, err := expandMatrix(&Block{
			Name: "platform-api-core",
			Components: []Component{
				{Name: "platform-api", DB: DBSpec{
					Matrix: []components.DBType{components.SQLite, components.Postgres},
				}},
				{Name: "platform-gateway", DB: DBSpec{
					Matrix: []components.DBType{components.SQLite, components.Postgres, components.SQLServer},
				}},
			},
		})
		require.NoError(t, err)
		require.Len(t, got, 6, "two axes of 2 and 3 engines must multiply, not add")

		seenNames := map[string]bool{}
		seenCombos := map[[2]components.DBType]bool{}
		for _, v := range got {
			require.False(t, seenNames[v.name], "variant name %q must be unique", v.name)
			seenNames[v.name] = true

			require.Len(t, v.sweeps, 2, "both matrix components must vary independently")
			papi, ok := v.sweepFor("platform-api")
			require.True(t, ok)
			gw, ok := v.sweepFor("platform-gateway")
			require.True(t, ok)

			require.Contains(t, v.name, "api-"+string(papi.db),
				"a multi-axis name must identify which engine belongs to which component")
			require.Contains(t, v.name, "gateway-"+string(gw.db),
				"the platform- prefix is dropped to stay under the testbench partition-key budget")

			combo := [2]components.DBType{papi.db, gw.db}
			require.False(t, seenCombos[combo], "combination %v must appear only once", combo)
			seenCombos[combo] = true
		}
		require.Len(t, seenCombos, 6, "every (platform-api, platform-gateway) pair must be covered")
	})

	t.Run("duplicate engines in a matrix are refused", func(t *testing.T) {
		_, err := expandMatrix(&Block{
			Name: "gateway-duplicate",
			Components: []Component{{Name: "gateway-controller", DB: DBSpec{
				Matrix: []components.DBType{components.SQLite, components.SQLite},
			}}},
		})
		require.ErrorContains(t, err, `duplicate engine "sqlite"`)
	})
}

func TestComponentEngineResolution(t *testing.T) {
	defaults := map[string]ComponentDefaults{
		"platform-gateway": {DB: DBSpec{One: components.SQLite}},
		"platform-api":     {DB: DBSpec{One: components.Postgres}},
	}
	v := variant{name: "sqlserver", sweeps: []sweep{{component: "platform-gateway", db: components.SQLServer, name: "sqlserver"}}}

	t.Run("the matrix component takes this variant's engine", func(t *testing.T) {
		got := componentEngine(&Component{Name: "platform-gateway"}, v, defaults)
		require.Equal(t, components.SQLServer, got)
	})

	t.Run("a non-matrix component is untouched by the sweep", func(t *testing.T) {
		got := componentEngine(&Component{Name: "platform-api"}, v, defaults)
		require.Equal(t, components.Postgres, got,
			"defaults.components must hold platform-api steady across every gateway variant")
	})

	t.Run("an explicit component db beats defaults", func(t *testing.T) {
		got := componentEngine(
			&Component{Name: "platform-api", DB: DBSpec{One: components.SQLite}}, v, defaults)
		require.Equal(t, components.SQLite, got)
	})

	t.Run("nothing anywhere resolves empty, for the caller to reject", func(t *testing.T) {
		got := componentEngine(&Component{Name: "unlisted"}, v, defaults)
		require.Empty(t, got)
	})

	t.Run("each of two sweeps takes its own component's engine", func(t *testing.T) {
		multi := variant{
			name: "postgres_platform-gateway-sqlserver",
			sweeps: []sweep{
				{component: "platform-api", db: components.Postgres, name: "postgres"},
				{component: "platform-gateway", db: components.SQLServer, name: "sqlserver"},
			},
		}
		require.Equal(t, components.Postgres, componentEngine(&Component{Name: "platform-api"}, multi, defaults))
		require.Equal(t, components.SQLServer, componentEngine(&Component{Name: "platform-gateway"}, multi, defaults))
	})
}

func TestValidateDefaultsRejectsAMatrix(t *testing.T) {
	registry := testRegistry(t)

	t.Run("a matrix in defaults is refused and names the component", func(t *testing.T) {
		err := validateDefaults(map[string]ComponentDefaults{
			"gateway-controller": {DB: DBSpec{Matrix: []components.DBType{components.SQLite, components.Postgres}}},
		}, registry)
		require.Error(t, err)
		require.ErrorContains(t, err, "gateway-controller")
		require.ErrorContains(t, err, "matrix is not allowed")
	})

	t.Run("a scalar is accepted", func(t *testing.T) {
		require.NoError(t, validateDefaults(map[string]ComponentDefaults{
			"gateway-controller": {DB: DBSpec{One: components.SQLite}},
		}, registry))
	})

	t.Run("an unknown component is refused", func(t *testing.T) {
		err := validateDefaults(map[string]ComponentDefaults{
			"gateway-controllr": {DB: DBSpec{One: components.SQLite}},
		}, registry)
		require.Error(t, err)
		require.ErrorContains(t, err, "gateway-controllr")
		require.ErrorContains(t, err, "unknown component")
	})

	t.Run("an engine the component does not support is refused", func(t *testing.T) {
		err := validateDefaults(map[string]ComponentDefaults{
			"api-portal": {DB: DBSpec{One: components.SQLite}},
		}, registry)
		require.Error(t, err)
		require.ErrorContains(t, err, "api-portal")
		require.ErrorContains(t, err, "does not support")
	})
}

func matrixSuite() *Resolved {
	block := func(name, source string, db components.DBType, tags string) ResolvedBlock {
		return ResolvedBlock{
			Name: name, Source: source, DB: db, Parallel: 2,
			Runners: []Runner{
				{Name: "api-deploy", Features: []string{"features/api_deploy.feature"}, Tags: tags},
			},
		}
	}
	return &Resolved{
		Name:     "api-platform-it",
		Parallel: 3,
		Timeouts: Timeouts{Boot: DefaultBootTimeout, Propagation: DefaultPropagationTimeout},
		Blocks: []ResolvedBlock{
			block("gateway-core/sqlite", "gateway-core", components.SQLite, ""),
			block("gateway-core/postgres", "gateway-core", components.Postgres, ""),
			block("gateway-core/sqlserver", "gateway-core", components.SQLServer, ""),
			block("cp-dp-e2e", "cp-dp-e2e", components.Postgres, "@multigateway"),
		},
	}
}

func TestSelectionByBlockName(t *testing.T) {
	t.Run("one variant selects exactly that variant", func(t *testing.T) {
		got, err := Selection{Blocks: []string{"gateway-core/postgres"}}.Apply(matrixSuite())
		require.NoError(t, err)
		require.Equal(t, []string{"gateway-core/postgres"}, got.BlockNames())
	})

	t.Run("a bare source name selects every variant it generated", func(t *testing.T) {
		got, err := Selection{Blocks: []string{"gateway-core"}}.Apply(matrixSuite())
		require.NoError(t, err)
		require.Len(t, got.Blocks, 3)
	})

	t.Run("several names combine", func(t *testing.T) {
		got, err := Selection{Blocks: []string{"gateway-core/sqlite", "cp-dp-e2e"}}.Apply(matrixSuite())
		require.NoError(t, err)
		require.ElementsMatch(t, []string{"gateway-core/sqlite", "cp-dp-e2e"}, got.BlockNames())
	})

	t.Run("no selection runs everything", func(t *testing.T) {
		got, err := Selection{}.Apply(matrixSuite())
		require.NoError(t, err)
		require.Len(t, got.Blocks, 4)
	})
}

// productSuite has a Gateway-only block, a Portal-only block and a block with both.
func productSuite() *Resolved {
	block := func(name string, started ...string) ResolvedBlock {
		b := ResolvedBlock{
			Name: name, Source: name, Parallel: 1,
			Runners: []Runner{{Name: "r", Features: []string{"features/" + name + ".feature"}}},
		}
		for _, c := range started {
			b.Components = append(b.Components, ResolvedComponent{Def: &components.Definition{Name: c}})
		}
		return b
	}
	return &Resolved{
		Name:     "api-platform-it",
		Parallel: 1,
		Timeouts: Timeouts{Boot: DefaultBootTimeout, Propagation: DefaultPropagationTimeout},
		Blocks: []ResolvedBlock{
			block("gateway-core", "platform-gateway", "testbench"),
			block("api-portal-core", "api-portal", "platform-api"),
			block("all-three", "api-portal", "platform-api", "platform-gateway"),
		},
	}
}

func TestSelectionByComponents(t *testing.T) {
	t.Run("keeps the blocks that start any named component", func(t *testing.T) {
		got, err := Selection{Components: []string{"api-portal"}}.Apply(productSuite())
		require.NoError(t, err)
		require.Equal(t, []string{"api-portal-core", "all-three"}, got.BlockNames())
	})

	t.Run("several names are an OR", func(t *testing.T) {
		got, err := Selection{Components: []string{"api-portal", "testbench"}}.Apply(productSuite())
		require.NoError(t, err)
		require.Len(t, got.Blocks, 3)
	})

	t.Run("required components drop the blocks without them", func(t *testing.T) {
		got, err := Selection{RequireComponents: []string{"platform-gateway"}}.Apply(productSuite())
		require.NoError(t, err)
		require.Equal(t, []string{"gateway-core", "all-three"}, got.BlockNames())
	})

	t.Run("both filters apply together", func(t *testing.T) {
		got, err := Selection{
			Components:        []string{"api-portal"},
			RequireComponents: []string{"platform-gateway"},
		}.Apply(productSuite())
		require.NoError(t, err)
		require.Equal(t, []string{"all-three"}, got.BlockNames())
	})

	t.Run("a filter that leaves nothing is a skip, not a failure", func(t *testing.T) {
		_, err := Selection{
			Components:        []string{"api-portal"},
			RequireComponents: []string{"testbench"},
		}.Apply(productSuite())
		require.ErrorIs(t, err, ErrNothingToRun)
	})

	t.Run("a component no block starts is an error", func(t *testing.T) {
		for _, s := range []Selection{
			{Components: []string{"api-portl"}},
			{RequireComponents: []string{"api-portl"}},
		} {
			_, err := s.Apply(productSuite())
			require.ErrorContains(t, err, "no block starts component api-portl")
			require.ErrorContains(t, err, "available: api-portal, platform-api, platform-gateway, testbench")
			require.NotErrorIs(t, err, ErrNothingToRun)
		}
	})

	t.Run("flags parse comma-separated lists", func(t *testing.T) {
		var s Selection
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		s.Flags(fs)
		require.NoError(t, fs.Parse([]string{"-components=api-portal, platform-api", "-require-components=platform-gateway"}))
		require.Equal(t, []string{"api-portal", "platform-api"}, s.Components)
		require.Equal(t, []string{"platform-gateway"}, s.RequireComponents)
	})
}

func TestUnmatchedSelectionIsAnError(t *testing.T) {
	_, err := Selection{Blocks: []string{"gateway-core/mysql"}}.Apply(matrixSuite())
	require.ErrorContains(t, err, "no block matches gateway-core/mysql")
	require.ErrorContains(t, err, "available:")
	require.ErrorContains(t, err, "gateway-core/postgres")
}

func TestSkipBlocks(t *testing.T) {
	t.Run("excludes a variant", func(t *testing.T) {
		got, err := Selection{SkipBlocks: []string{"gateway-core/sqlserver"}}.Apply(matrixSuite())
		require.NoError(t, err)
		require.NotContains(t, got.BlockNames(), "gateway-core/sqlserver")
		require.Len(t, got.Blocks, 3)
	})

	t.Run("a source name excludes all its variants", func(t *testing.T) {
		got, err := Selection{SkipBlocks: []string{"gateway-core"}}.Apply(matrixSuite())
		require.NoError(t, err)
		require.Equal(t, []string{"cp-dp-e2e"}, got.BlockNames())
	})

	t.Run("a valid skip outside the include set is still considered matched", func(t *testing.T) {
		got, err := Selection{
			Blocks:     []string{"gateway-core/postgres"},
			SkipBlocks: []string{"cp-dp-e2e"},
		}.Apply(matrixSuite())
		require.NoError(t, err)
		require.Equal(t, []string{"gateway-core/postgres"}, got.BlockNames())
	})

	t.Run("an unmatched skip is also an error", func(t *testing.T) {
		_, err := Selection{SkipBlocks: []string{"never-existed"}}.Apply(matrixSuite())
		require.ErrorContains(t, err, "no block matches never-existed")
	})

	t.Run("excluding everything is refused", func(t *testing.T) {
		_, err := Selection{SkipBlocks: []string{"gateway-core", "cp-dp-e2e"}}.Apply(matrixSuite())
		require.ErrorContains(t, err, "matched no blocks")
	})
}

func TestTagsAreCombinedNotReplaced(t *testing.T) {
	got, err := Selection{Tags: "@smoke"}.Apply(matrixSuite())
	require.NoError(t, err)

	byName := map[string]string{}
	for i := range got.Blocks {
		byName[got.Blocks[i].Name] = got.Blocks[i].Runners[0].Tags
	}

	require.Equal(t, "@smoke", byName["gateway-core/sqlite"], "a runner with no tags takes the selection")
	require.Equal(t, "@multigateway && @smoke", byName["cp-dp-e2e"],
		"a runner with tags must satisfy BOTH")
}

func TestParallelOverride(t *testing.T) {
	suite := matrixSuite()
	require.Equal(t, 3, suite.Parallel)

	got, err := Selection{Parallel: 1}.Apply(suite)
	require.NoError(t, err)
	require.Equal(t, 1, got.Parallel)

	unchanged, err := Selection{}.Apply(suite)
	require.NoError(t, err)
	require.Equal(t, 3, unchanged.Parallel, "zero must keep the declared value")
}

func TestSelectionParallelValidation(t *testing.T) {
	suite := matrixSuite()
	_, err := Selection{Parallel: -1}.Apply(suite)
	require.ErrorContains(t, err, "block parallelism cannot be negative")

	_, err = Selection{RunnerParallel: -1}.Apply(suite)
	require.ErrorContains(t, err, "runner parallelism cannot be negative")
}

func TestGatewayVersionAndHostSelectionOverride(t *testing.T) {
	var flags Selection
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.Flags(fs)
	require.NoError(t, fs.Parse([]string{"-gateway-version=1.1.0", "-host=registry.example/test-gateway"}))
	require.Equal(t, "1.1.0", flags.GatewayVersion)
	require.Equal(t, "registry.example/test-gateway", flags.GatewayHost)

	original := &components.Definition{
		Name:  "platform-gateway",
		Image: components.ImageRef{Ref: "ghcr.io/wso2/api-platform/gateway-controller:current"},
		Compose: &components.ComposeSpec{Env: map[string]string{
			"PG_CONTROLLER_IMAGE": "ghcr.io/wso2/api-platform/gateway-controller:current",
			"PG_RUNTIME_IMAGE":    "ghcr.io/wso2/api-platform/gateway-runtime:current",
			"OTHER_IMAGE":         "docker.io/library/postgres:current",
		}},
	}
	suite := &Resolved{Blocks: []ResolvedBlock{{
		Name:       "gateway-core",
		Components: []ResolvedComponent{{Def: original, Version: "current"}},
	}}}

	got, err := flags.Apply(suite)
	require.NoError(t, err)
	component := got.Blocks[0].Components[0]
	require.Equal(t, "1.1.0", component.Version)
	require.False(t, component.BuildFromSource)
	require.Equal(t, "registry.example/test-gateway/gateway-controller:1.1.0", component.Def.Image.Ref)
	require.Equal(t, "registry.example/test-gateway/gateway-controller:1.1.0", component.Def.Compose.Env["PG_CONTROLLER_IMAGE"])
	require.Equal(t, "registry.example/test-gateway/gateway-runtime:1.1.0", component.Def.Compose.Env["PG_RUNTIME_IMAGE"])
	require.Equal(t, "docker.io/library/postgres:1.1.0", component.Def.Compose.Env["OTHER_IMAGE"])
	require.Equal(t, "ghcr.io/wso2/api-platform/gateway-controller:current", original.Compose.Env["PG_CONTROLLER_IMAGE"])

	sourceSuite := &Resolved{Blocks: []ResolvedBlock{{
		Name: "policies",
		Components: []ResolvedComponent{{
			Def:             original,
			BuildFromSource: true,
			AddPoliciesFrom: "../gateway-controllers/policies",
		}},
	}}}
	got, err = flags.Apply(sourceSuite)
	require.NoError(t, err)
	component = got.Blocks[0].Components[0]
	require.Equal(t, "1.1.0", component.Version)
	require.False(t, component.BuildFromSource,
		"gateway-version must switch a source-build gateway to versioned mode")
}

func TestGatewayVersionSelectionWithoutHostPreservesExistingBehavior(t *testing.T) {
	original := &components.Definition{
		Name: "platform-gateway",
		Compose: &components.ComposeSpec{Env: map[string]string{
			"PG_CONTROLLER_IMAGE": "gateway-controller:current",
			"PG_RUNTIME_IMAGE":    "gateway-runtime:current",
		}},
	}
	suite := &Resolved{Blocks: []ResolvedBlock{{
		Name:       "gateway-core",
		Components: []ResolvedComponent{{Def: original}},
	}}}

	got, err := (Selection{GatewayVersion: "1.1.0"}).Apply(suite)
	require.NoError(t, err)
	component := got.Blocks[0].Components[0]
	require.Equal(t, "gateway-controller:1.1.0", component.Def.Compose.Env["PG_CONTROLLER_IMAGE"])
	require.Equal(t, "gateway-runtime:1.1.0", component.Def.Compose.Env["PG_RUNTIME_IMAGE"])
	require.Equal(t, "gateway-controller:current", original.Compose.Env["PG_CONTROLLER_IMAGE"])
}

func TestGatewayVersionSelectionAcceptsUpdateLevelTag(t *testing.T) {
	original := &components.Definition{
		Name: "platform-gateway",
		Config: &components.ConfigInjection{
			BaseConfigPath: "config/current.toml",
			Versioned:      map[string]components.ConfigProfile{"3.4.5": {BaseConfigPath: "resources/3.4.5/config.toml"}},
		},
		Compose: &components.ComposeSpec{Env: map[string]string{
			"PG_CONTROLLER_IMAGE": "ghcr.io/wso2/api-platform/gateway-controller:current",
			"PG_RUNTIME_IMAGE":    "ghcr.io/wso2/api-platform/gateway-runtime:current",
		}},
	}
	suite := &Resolved{Blocks: []ResolvedBlock{{
		Name:       "gateway-core",
		Components: []ResolvedComponent{{Def: original}},
	}}}

	got, err := (Selection{GatewayVersion: "3.4.5.6", GatewayHost: "registry.example/u2"}).Apply(suite)
	require.NoError(t, err)
	component := got.Blocks[0].Components[0]
	require.Equal(t, "3.4.5.6", component.Version)
	require.Equal(t, "registry.example/u2/gateway-controller:3.4.5.6", component.Def.Compose.Env["PG_CONTROLLER_IMAGE"])
	require.Equal(t, "registry.example/u2/gateway-runtime:3.4.5.6", component.Def.Compose.Env["PG_RUNTIME_IMAGE"])
	require.Equal(t, "resources/3.4.5/config.toml", component.Def.Config.BaseConfigPath)

	_, err = (Selection{GatewayVersion: "3.9.9.1"}).Apply(suite)
	require.ErrorContains(t, err, `no profile for version "3.9.9"`)
}

func TestGatewayHostRequiresVersion(t *testing.T) {
	_, err := (Selection{GatewayHost: "registry.example/test-gateway"}).Apply(&Resolved{})
	require.ErrorContains(t, err, "-host requires -gateway-version")
}

func TestGatewayHostRejectsURLs(t *testing.T) {
	_, err := (Selection{GatewayVersion: "1.1.0", GatewayHost: "https://registry.example/test-gateway"}).Apply(&Resolved{})
	require.ErrorContains(t, err, "-host must be an image repository prefix")
}

func TestGatewayVersionSelectionUsesMatchingConfigProfile(t *testing.T) {
	definition := &components.Definition{
		Name: "platform-gateway",
		Compose: &components.ComposeSpec{Env: map[string]string{
			"PG_CONTROLLER_IMAGE": "gateway-controller:current",
			"PG_RUNTIME_IMAGE":    "gateway-runtime:current",
		}},
		Config: &components.ConfigInjection{
			BaseConfigPath: "gateway/configs/config.toml",
			Versioned: map[string]components.ConfigProfile{
				"1.1.0": {BaseConfigPath: "resources/1.1.0/config.toml"},
			},
		},
	}
	suite := &Resolved{Blocks: []ResolvedBlock{{
		Name:       "gateway-core",
		Components: []ResolvedComponent{{Def: definition}},
	}}}

	selected, err := (Selection{GatewayVersion: "1.1.0"}).Apply(suite)
	require.NoError(t, err)
	require.Equal(t, "resources/1.1.0/config.toml", selected.Blocks[0].Components[0].Def.Config.BaseConfigPath)
	require.Equal(t, "gateway/configs/config.toml", definition.Config.BaseConfigPath)

	_, err = (Selection{GatewayVersion: "1.2.0"}).Apply(suite)
	require.ErrorContains(t, err, `no profile for version "1.2.0"`)
}

func TestGatewayVersionRunnerTags(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		godogTags  string
		constraint string
	}{
		{name: "Godog only", raw: "~@known-issue", godogTags: "~@known-issue"},
		{name: "version only", raw: "gateway-version<=1.2.0", constraint: "gateway-version<=1.2.0"},
		{name: "version and Godog", raw: "gateway-version>1.2.0;~@known-issue", godogTags: "~@known-issue", constraint: "gateway-version>1.2.0"},
		{name: "version accepts v prefix", raw: "gateway-version=v1.2.0", constraint: "gateway-version=1.2.0"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			godogTags, constraint, err := parseGatewayVersionTag(tc.raw)
			require.NoError(t, err)
			require.Equal(t, tc.godogTags, godogTags)
			if tc.constraint == "" {
				require.Nil(t, constraint)
				return
			}
			require.NotNil(t, constraint)
			require.Equal(t, tc.constraint, constraint.String())
		})
	}
}

func TestGatewayVersionRunnerTagsRejectMalformedSelectors(t *testing.T) {
	for _, raw := range []string{
		"gateway-version>1.2",
		"gateway-version~=1.2.0",
		"gateway-version>1.2.0;",
		"~@known-issue;gateway-version>1.2.0",
		"gateway-version>1.2.0;@smoke;~@known-issue",
		" gateway-version>1.2.0",
	} {
		t.Run(raw, func(t *testing.T) {
			_, _, err := parseGatewayVersionTag(raw)
			require.Error(t, err)
		})
	}
}

func TestGatewayVersionSelectionFiltersRunnersAndReportsSkips(t *testing.T) {
	platformGateway := &components.Definition{Name: "platform-gateway", Image: components.ImageRef{Ref: "pg:test"}}
	legacy, err := parseGatewayVersionConstraint("gateway-version<=1.2.0")
	require.NoError(t, err)
	modern, err := parseGatewayVersionConstraint("gateway-version>1.2.0")
	require.NoError(t, err)

	newSuite := func(version string, source bool) *Resolved {
		return &Resolved{Blocks: []ResolvedBlock{{
			Name: "gateway", Source: "gateway",
			Components: []ResolvedComponent{{Def: platformGateway, Version: version, BuildFromSource: source}},
			Runners: []Runner{
				{Name: "always", Features: []string{"always.feature"}},
				{Name: "legacy", Features: []string{"legacy.feature"}, GatewayVersion: &legacy},
				{Name: "modern", Features: []string{"modern.feature"}, GatewayVersion: &modern},
			},
		}}}
	}

	cases := []struct {
		name       string
		version    string
		source     bool
		wantRunner []string
		wantSkip   string
		wantReason string
	}{
		{name: "legacy release", version: "1.2.0", wantRunner: []string{"always", "legacy"}, wantSkip: "modern", wantReason: "Gateway version 1.2.0 does not satisfy gateway-version>1.2.0"},
		{name: "newer release", version: "1.3.0", wantRunner: []string{"always", "modern"}, wantSkip: "legacy", wantReason: "Gateway version 1.3.0 does not satisfy gateway-version<=1.2.0"},
		{name: "four-part released tag", version: "1.2.0.6", wantRunner: []string{"always", "legacy"}, wantSkip: "modern", wantReason: "Gateway version 1.2.0 does not satisfy gateway-version>1.2.0"},
		{name: "source build", source: true, wantRunner: []string{"always", "modern"}, wantSkip: "legacy", wantReason: "Gateway version current source build does not satisfy gateway-version<=1.2.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			selected, err := Selection{}.Apply(newSuite(tc.version, tc.source))
			require.NoError(t, err)
			require.Len(t, selected.Blocks, 1)
			got := make([]string, 0, len(selected.Blocks[0].Runners))
			for _, runner := range selected.Blocks[0].Runners {
				got = append(got, runner.Name)
			}
			require.Equal(t, tc.wantRunner, got)
			require.Equal(t, []SkippedRunner{{Block: "gateway", Runner: tc.wantSkip, Reason: tc.wantReason}}, selected.SkippedRunners)
		})
	}
}

func TestGatewayDatabaseCompatibility(t *testing.T) {
	constraint, err := parseGatewayVersionConstraint("gateway-version>=1.2.0")
	require.NoError(t, err)
	compatibility := GatewayDBCompatibility{components.SQLServer: constraint}
	platformGateway := &components.Definition{
		Name: "platform-gateway", Image: components.ImageRef{Ref: "pg:test"},
	}

	newSuite := func() *Resolved {
		block := func(name string, db components.DBType) ResolvedBlock {
			return ResolvedBlock{
				Name: name, Source: "gateway-core", DB: db,
				Components: []ResolvedComponent{{
					Def: platformGateway, BuildFromSource: true, DB: db, DBCompatibility: compatibility,
				}},
				Runners: []Runner{{Name: "runner", Features: []string{"features/example.feature"}}},
			}
		}
		return &Resolved{Blocks: []ResolvedBlock{
			block("gateway-core/sqlite", components.SQLite),
			block("gateway-core/sqlserver", components.SQLServer),
		}}
	}

	t.Run("an older release skips only its unsupported database variant", func(t *testing.T) {
		selected, err := (Selection{GatewayVersion: "1.1.0"}).Apply(newSuite())
		require.NoError(t, err)
		require.Equal(t, []string{"gateway-core/sqlite"}, selected.BlockNames())
		require.Equal(t, []SkippedBlock{{
			Block:  "gateway-core/sqlserver",
			Reason: "Gateway version 1.1.0 does not satisfy platform-gateway dbCompatibility for sqlserver (gateway-version>=1.2.0)",
		}}, selected.SkippedBlocks)
	})

	t.Run("an incompatible block the component filter kept is a skip that names why", func(t *testing.T) {
		suite := newSuite()
		suite.Blocks = []ResolvedBlock{
			suite.Blocks[1], // gateway-core/sqlserver: kept by the filter, then incompatible
			{
				Name: "api-portal-core", Source: "api-portal-core",
				Components: []ResolvedComponent{{Def: &components.Definition{Name: "api-portal"}}},
				Runners:    []Runner{{Name: "runner", Features: []string{"features/portal.feature"}}},
			},
		}
		_, err := (Selection{
			GatewayVersion:    "1.1.0",
			RequireComponents: []string{"platform-gateway"},
		}).Apply(suite)
		require.ErrorIs(t, err, ErrNothingToRun)
		require.ErrorContains(t, err, "gateway-core/sqlserver: Gateway version 1.1.0 does not satisfy platform-gateway dbCompatibility for sqlserver")
	})

	t.Run("a supported release retains every variant", func(t *testing.T) {
		selected, err := (Selection{GatewayVersion: "1.2.0"}).Apply(newSuite())
		require.NoError(t, err)
		require.Equal(t, []string{"gateway-core/sqlite", "gateway-core/sqlserver"}, selected.BlockNames())
		require.Empty(t, selected.SkippedBlocks)
	})

	t.Run("a source build retains every variant", func(t *testing.T) {
		selected, err := Selection{}.Apply(newSuite())
		require.NoError(t, err)
		require.Equal(t, []string{"gateway-core/sqlite", "gateway-core/sqlserver"}, selected.BlockNames())
		require.Empty(t, selected.SkippedBlocks)
	})

	t.Run("an explicitly selected unsupported variant fails clearly", func(t *testing.T) {
		_, err := (Selection{
			GatewayVersion: "1.1.0",
			Blocks:         []string{"gateway-core/sqlserver"},
		}).Apply(newSuite())
		require.ErrorContains(t, err, `selected block "gateway-core/sqlserver" is incompatible`)
		require.ErrorContains(t, err, "Gateway version 1.1.0")
	})
}

func TestGatewayDatabaseCompatibilityParsingAndValidation(t *testing.T) {
	t.Run("parses a strict engine constraint", func(t *testing.T) {
		var defaults ComponentDefaults
		require.NoError(t, yaml.Unmarshal([]byte(`
dbCompatibility:
  sqlserver: "gateway-version>=1.2.0"
`), &defaults))
		require.Equal(t, "gateway-version>=1.2.0", defaults.DBCompatibility[components.SQLServer].String())
	})

	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{
			name: "unknown engine",
			src:  "dbCompatibility: {mysql: gateway-version>=1.2.0}",
			want: `unknown database engine "mysql"`,
		},
		{
			name: "malformed selector",
			src:  "dbCompatibility: {sqlserver: gateway-version>=1.2}",
			want: "must be a release SemVer",
		},
		{
			name: "empty mapping",
			src:  "dbCompatibility: {}",
			want: "dbCompatibility is empty",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var defaults ComponentDefaults
			err := yaml.Unmarshal([]byte(tc.src), &defaults)
			require.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("only platform gateway may declare a Gateway compatibility rule", func(t *testing.T) {
		_, err := load(t, `
suite: s
defaults:
  components:
    gateway-controller:
      db: sqlite
      dbCompatibility:
        sqlserver: "gateway-version>=1.2.0"
blocks:
  - name: b
    components: [{name: gateway-controller}]
    runners: [{name: r, features: [f.feature]}]
`)
		require.ErrorContains(t, err, "only platform-gateway supports Gateway database compatibility")
	})
}

// A pull request that changes only a feature gated to newer Gateways selects nothing a released
// leg can run; the leg skips, naming the runners and why.
func TestGatewayVersionSelectionThatLeavesNothingIsASkip(t *testing.T) {
	legacy, err := parseGatewayVersionConstraint("gateway-version<=1.2.0")
	require.NoError(t, err)
	_, err = Selection{}.Apply(&Resolved{Blocks: []ResolvedBlock{{
		Name: "gateway", Source: "gateway",
		Components: []ResolvedComponent{{
			Def: &components.Definition{Name: "platform-gateway"}, Version: "1.3.0",
		}},
		Runners: []Runner{{Name: "legacy", Features: []string{"legacy.feature"}, GatewayVersion: &legacy}},
	}}})
	require.ErrorIs(t, err, ErrNothingToRun)
	require.ErrorContains(t, err, "gateway/legacy: Gateway version 1.3.0 does not satisfy gateway-version<=1.2.0")
}

func TestGatewayVersionSelectorIsNotForwardedToGodog(t *testing.T) {
	registry := gatewayVersionRegistry(t)
	resolved, err := Load([]byte(`
suite: gateway-compatibility
blocks:
  - name: gateway
    components: [{name: platform-gateway}]
    runners:
      - name: runner
        tags: gateway-version>1.2.0;~@known-issue
        features: [features/example.feature]
`), registry)
	require.NoError(t, err)

	selected, err := (Selection{Tags: "@smoke"}).Apply(resolved)
	require.NoError(t, err)
	require.Equal(t, "~@known-issue && @smoke", selected.Blocks[0].Runners[0].Tags)
	require.NotNil(t, selected.Blocks[0].Runners[0].GatewayVersion)
}

func TestGatewayVersionSelectorsPermitExclusiveFeatureBindings(t *testing.T) {
	registry := gatewayVersionRegistry(t)
	resolved, err := Load([]byte(`
suite: gateway-compatibility
blocks:
  - name: legacy
    components: [{name: platform-gateway, version: 1.2.0}]
    runners:
      - name: aws-bedrock-guardrail
        tags: gateway-version<=1.2.0
        features: [features/aws_bedrock_guardrail.feature]
  - name: modern
    components: [{name: platform-gateway}]
    runners:
      - name: aws-bedrock-guardrail
        tags: gateway-version>1.2.0
        features: [features/aws_bedrock_guardrail.feature]
`), registry)
	require.NoError(t, err)
	require.Len(t, resolved.Blocks, 2)

	_, err = Load([]byte(`
suite: gateway-compatibility
blocks:
  - name: first
    components: [{name: platform-gateway}]
    runners:
      - name: first
        tags: gateway-version>=1.2.0
        features: [features/shared.feature]
  - name: second
    components: [{name: platform-gateway}]
    runners:
      - name: second
        tags: gateway-version<=1.2.0
        features: [features/shared.feature]
`), registry)
	require.ErrorContains(t, err, `feature "features/shared.feature" is bound to 2 runners`)
}

func TestPolicySourcesPermitRepeatedFeatureBindings(t *testing.T) {
	registry := gatewayVersionRegistry(t)
	require.NoError(t, registry.Register(&components.Definition{
		Name: "platform-api", Image: components.ImageRef{Ref: "pa:test"}, Alias: "platform-api",
		Endpoints: []components.Endpoint{{Name: "https", Port: 9243, Scheme: "https"}},
		DB: &components.DBContract{
			Supported: []components.DBType{components.SQLite, components.Postgres, components.SQLServer},
			Schema: map[components.DBType][]string{
				components.Postgres:  {"pa.postgres.sql"},
				components.SQLServer: {"pa.sqlserver.sql"},
			},
			SelfMigrates: []components.DBType{components.SQLite},
			Env:          func(components.DSN) map[string]string { return nil },
		},
	}))
	require.NoError(t, registry.Validate())

	t.Run("bundled and source-built policies", func(t *testing.T) {
		resolved, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: bundled
    components: [{name: platform-gateway}]
    runners:
      - {name: modern, tags: gateway-version>1.2.0, features: [features/shared.feature]}
      - {name: legacy, tags: gateway-version<=1.2.0, features: [features/shared.feature]}
  - name: latest-policies
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies}]
    runners:
      - {name: modern, tags: gateway-version>1.2.0, features: [features/shared.feature]}
      - {name: legacy, tags: gateway-version<=1.2.0, features: [features/shared.feature]}
`), registry)
		require.NoError(t, err)
		require.Len(t, resolved.Blocks, 2)
	})

	t.Run("an unconstrained runner per policy source", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: bundled
    components: [{name: platform-gateway}]
    runners: [{name: r, features: [features/shared.feature]}]
  - name: latest-policies
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: r, features: [features/shared.feature]}]
`), registry)
		require.NoError(t, err)
	})

	t.Run("bundled policies on SQLite", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: bundled
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, features: [features/shared.feature]}]
`), registry)
		require.NoError(t, err)
	})

	t.Run("source-built policies on SQLite", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: latest-policies
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api], addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: dp-to-cp, features: [features/shared.feature]}]
`), registry)
		require.NoError(t, err)
	})

	t.Run("bundled and source-built policies on SQLite", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: bundled
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, features: [features/shared.feature]}]
  - name: latest-policies
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api], addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: dp-to-cp, features: [features/shared.feature]}]
`), registry)
		require.NoError(t, err)
	})

	t.Run("database variants alongside a source-built policy block", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: platform-api-sqlite
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, tags: gateway-version>=1.2.0, features: [features/shared.feature]}]
  - name: platform-api-postgres
    components: [{name: platform-api, db: postgres}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, tags: gateway-version>=1.2.0, features: [features/shared.feature]}]
  - name: platform-api-sqlserver
    components: [{name: platform-api, db: sqlserver}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, tags: gateway-version>=1.2.0, features: [features/shared.feature]}]
  - name: latest-policies
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: dp-to-cp, tags: gateway-version>=1.2.0, features: [features/shared.feature]}]
`), registry)
		require.NoError(t, err)
	})

	t.Run("database variants alongside another bundled block", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: platform-api-sqlite
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, tags: gateway-version>=1.2.0, features: [features/shared.feature]}]
  - name: platform-api-postgres
    components: [{name: platform-api, db: postgres}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, tags: gateway-version>=1.2.0, features: [features/shared.feature]}]
  - name: platform-api-sqlserver
    components: [{name: platform-api, db: sqlserver}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, tags: gateway-version>=1.2.0, features: [features/shared.feature]}]
  - name: another-bundled
    components: [{name: platform-gateway}]
    runners: [{name: dp-to-cp, tags: gateway-version>=1.2.0, features: [features/shared.feature]}]
`), registry)
		require.ErrorContains(t, err, `feature "features/shared.feature" is bound to 4 runners`)
	})

	t.Run("distinct policy sources", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: first-source
    components: [{name: platform-gateway, addPoliciesFrom: policies}]
    runners: [{name: r, features: [features/shared.feature]}]
  - name: second-source
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: r, features: [features/shared.feature]}]
`), registry)
		require.NoError(t, err)
	})

	t.Run("duplicate within one policy source spelled differently", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: first-latest
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: r, features: [features/shared.feature]}]
  - name: second-latest
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies/}]
    runners: [{name: r, features: [features/shared.feature]}]
`), registry)
		require.ErrorContains(t, err,
			`feature "features/shared.feature" is bound to 2 runners (first-latest/r, second-latest/r)`)
	})

	t.Run("duplicate within the bundled policies", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: first-bundled
    components: [{name: platform-gateway}]
    runners: [{name: r, features: [features/shared.feature]}]
  - name: second-bundled
    components: [{name: platform-gateway}]
    runners: [{name: r, features: [features/shared.feature]}]
  - name: latest-policies
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: r, features: [features/shared.feature]}]
`), registry)
		require.ErrorContains(t, err,
			`feature "features/shared.feature" is bound to 2 runners (first-bundled/r, second-bundled/r)`)
	})

	t.Run("duplicate within the bundled policies on SQLite", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: first-bundled
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, features: [features/shared.feature]}]
  - name: second-bundled
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api]}]
    runners: [{name: dp-to-cp, features: [features/shared.feature]}]
`), registry)
		require.ErrorContains(t, err,
			`feature "features/shared.feature" is bound to 2 runners (first-bundled/dp-to-cp, second-bundled/dp-to-cp)`)
	})

	t.Run("duplicate within one policy source", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: bundled
    components: [{name: platform-gateway}]
    runners: [{name: r, features: [features/shared.feature]}]
  - name: first-latest
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: r, features: [features/shared.feature]}]
  - name: second-latest
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: r, features: [features/shared.feature]}]
`), registry)
		require.ErrorContains(t, err,
			`feature "features/shared.feature" is bound to 2 runners (first-latest/r, second-latest/r)`)
	})

	t.Run("duplicate within one policy source on SQLite", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: first-latest
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api], addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: dp-to-cp, features: [features/shared.feature]}]
  - name: second-latest
    components: [{name: platform-api, db: sqlite}, {name: platform-gateway, dependsOn: [platform-api], addPoliciesFrom: ../gateway-controllers/policies}]
    runners: [{name: dp-to-cp, features: [features/shared.feature]}]
`), registry)
		require.ErrorContains(t, err,
			`feature "features/shared.feature" is bound to 2 runners (first-latest/dp-to-cp, second-latest/dp-to-cp)`)
	})

	t.Run("overlapping version ranges within one policy source", func(t *testing.T) {
		_, err := Load([]byte(`
suite: policy-sources
blocks:
  - name: latest-policies
    components: [{name: platform-gateway, addPoliciesFrom: ../gateway-controllers/policies}]
    runners:
      - {name: first, tags: gateway-version>=1.2.0, features: [features/shared.feature]}
      - {name: second, tags: gateway-version<=1.2.0, features: [features/shared.feature]}
`), registry)
		require.ErrorContains(t, err, `feature "features/shared.feature" is bound to 2 runners`)
	})
}

func TestGatewayVersionSelectorRequiresPlatformGateway(t *testing.T) {
	_, err := load(t, `
suite: gateway-compatibility
blocks:
  - name: incorrect
    components: [{name: mock-jwks}]
    runners:
      - name: runner
        tags: gateway-version>1.2.0
        features: [features/example.feature]
`)
	require.ErrorContains(t, err, "gateway-version requires a platform-gateway component")
}

func TestCloudEnvironmentSelectionOverride(t *testing.T) {
	var flags Selection
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.Flags(fs)
	require.NoError(t, fs.Parse([]string{"-cloud-env=staging"}))
	require.Equal(t, "staging", flags.CloudEnvironment)

	original := &components.Definition{
		Name: "cloud-console", Alias: "cloud-console",
		External: &components.ExternalSpec{
			Endpoints:          []components.ExternalEndpoint{{Name: "api"}},
			RequiredParameters: []string{"environment"},
			Resolve: func(string, map[string]string) (map[string]string, error) {
				return map[string]string{"api": "https://example.com"}, nil
			},
		},
	}
	suite := &Resolved{Blocks: []ResolvedBlock{{
		Name:       "cloud",
		Components: []ResolvedComponent{{Def: original}},
	}}}

	got, err := flags.Apply(suite)
	require.NoError(t, err)
	component := got.Blocks[0].Components[0]
	require.Equal(t, "staging", component.ExternalParameters["environment"])
	require.Equal(t, "environment", original.External.RequiredParameters[0], "the catalog definition must not be mutated")
}

func TestCloudEnvironmentIsRequiredForExternalComponents(t *testing.T) {
	suite := &Resolved{Blocks: []ResolvedBlock{{
		Name: "cloud",
		Components: []ResolvedComponent{{
			Def: &components.Definition{
				Name: "cloud-console", Alias: "cloud-console",
				External: &components.ExternalSpec{
					Endpoints:          []components.ExternalEndpoint{{Name: "api"}},
					RequiredParameters: []string{"environment"},
					Resolve: func(string, map[string]string) (map[string]string, error) {
						return map[string]string{"api": "https://example.com"}, nil
					},
				},
			},
		}},
	}}}
	_, err := (Selection{Blocks: []string{"cloud"}}).Apply(suite)
	require.ErrorContains(t, err, `external component "cloud-console" in block "cloud" requires -cloud-env`)

	// Naming the external component opts in as naming the block does.
	_, err = (Selection{Components: []string{"cloud-console"}}).Apply(suite)
	require.ErrorContains(t, err, `external component "cloud-console" in block "cloud" requires -cloud-env`)
}

func TestExternalBlocksAreOptInWithoutCloudEnvironment(t *testing.T) {
	cloud := &components.Definition{
		Name: "cloud-console", Alias: "cloud-console",
		External: &components.ExternalSpec{
			Endpoints:          []components.ExternalEndpoint{{Name: "api"}},
			RequiredParameters: []string{"environment"},
			Resolve: func(string, map[string]string) (map[string]string, error) {
				return map[string]string{"api": "https://example.com"}, nil
			},
		},
	}
	suite := &Resolved{Blocks: []ResolvedBlock{{
		Name: "cloud", Components: []ResolvedComponent{{Def: cloud}},
	}}}
	_, err := (Selection{}).Apply(suite)
	require.ErrorContains(t, err, "selection matched no blocks")
}

func TestCloudEnvironmentIsNotRequiredForExcludedExternalBlocks(t *testing.T) {
	local := &components.Definition{
		Name: "local", Alias: "local", Image: components.ImageRef{Ref: "local:test"},
	}
	cloud := &components.Definition{
		Name: "cloud-console", Alias: "cloud-console",
		External: &components.ExternalSpec{
			Endpoints:          []components.ExternalEndpoint{{Name: "api"}},
			RequiredParameters: []string{"environment"},
			Resolve: func(string, map[string]string) (map[string]string, error) {
				return map[string]string{"api": "https://example.com"}, nil
			},
		},
	}
	suite := &Resolved{Blocks: []ResolvedBlock{
		{Name: "local", Components: []ResolvedComponent{{Def: local}}},
		{Name: "cloud", Components: []ResolvedComponent{{Def: cloud}}},
	}}
	got, err := (Selection{Blocks: []string{"local"}}).Apply(suite)
	require.NoError(t, err)
	require.Len(t, got.Blocks, 1)
	require.Equal(t, "local", got.Blocks[0].Name)
}

func TestGatewayVersionCannotBeCombinedWithCoverage(t *testing.T) {
	_, err := (Selection{GatewayVersion: "1.1.0", Coverage: true}).Apply(matrixSuite())
	require.ErrorContains(t, err, "cannot be combined with -coverage")
}

func TestApplyDoesNotMutateTheInput(t *testing.T) {
	suite := matrixSuite()

	_, err := Selection{Tags: "@smoke", Parallel: 1}.Apply(suite)
	require.NoError(t, err)

	require.Equal(t, 3, suite.Parallel, "the original suite's parallelism must be untouched")
	require.Len(t, suite.Blocks, 4)
	require.Equal(t, "@multigateway", suite.Blocks[3].Runners[0].Tags,
		"the original runner tags must be untouched")
}

func TestApplyCopiesNestedTopologyData(t *testing.T) {
	suite := matrixSuite()
	suite.Blocks[0].Components = []ResolvedComponent{{
		Def:       &components.Definition{Name: "component", DependsOn: []string{"dependency"}},
		DependsOn: []string{"block-dependency"},
	}}

	got, err := (Selection{}).Apply(suite)
	require.NoError(t, err)
	got.Blocks[0].Runners[0].Features[0] = "changed.feature"
	got.Blocks[0].Components[0].DependsOn[0] = "changed-dependency"

	require.Equal(t, "features/api_deploy.feature", suite.Blocks[0].Runners[0].Features[0])
	require.Equal(t, "block-dependency", suite.Blocks[0].Components[0].DependsOn[0])
}

func TestSummarize(t *testing.T) {
	suite := matrixSuite()
	suite.Blocks[0].Components = []ResolvedComponent{
		{Def: &components.Definition{Name: "platform-gateway"}, DB: components.SQLite, Replicas: 1},
		{Def: &components.Definition{Name: "testbench"}, Replicas: 2},
	}

	got := Summarize(suite)
	require.Len(t, got, 4)

	first := got[0]
	require.Equal(t, "gateway-core/sqlite", first.Name)
	require.Equal(t, "sqlite", first.DB)
	require.Contains(t, first.Components, "platform-gateway [sqlite]")
	require.Contains(t, first.Components, "testbench x2",
		"replica count belongs in the summary — it is a real cost")
	require.Len(t, first.Runners, 1)
}

func TestEffectiveParallelGuardsAgainstZero(t *testing.T) {
	b := ResolvedBlock{Parallel: 0}
	require.Equal(t, 1, b.EffectiveParallel())

	b.Parallel = 4
	require.Equal(t, 4, b.EffectiveParallel())
}

// matchesGodogTags mirrors godog v0.16's tag filter (internal/tags/tag_filter.go): the filter is
// an OR of ","-separated alternatives, each an AND of "&&"-separated tags, with "~" negating one.
func matchesGodogTags(filter string, scenarioTags []string) bool {
	has := func(tag string) bool {
		for _, t := range scenarioTags {
			if strings.TrimPrefix(t, "@") == tag {
				return true
			}
		}
		return false
	}
	for _, alternative := range strings.Split(filter, ",") {
		matched := alternative != ""
		for _, tag := range strings.Split(alternative, "&&") {
			tag = strings.ReplaceAll(strings.TrimSpace(tag), "@", "")
			if strings.HasPrefix(tag, "~") {
				matched = !has(tag[1:]) && matched
				continue
			}
			matched = has(tag) && matched
		}
		if matched {
			return true
		}
	}
	return false
}

func TestCombinedTagsSelectSomething(t *testing.T) {
	filter := combineTags("~@needs-settle-primitive", "@basic-ratelimit,@ratelimit")

	require.NotContains(t, filter, "(",
		"godog has no grouping operator, so a parenthesis becomes part of the tag literal and "+
			"the expression silently matches nothing")

	require.True(t, matchesGodogTags(filter, []string{"@basic-ratelimit"}),
		"a scenario in a selected feature, not excluded by the runner, must run")
	require.True(t, matchesGodogTags(filter, []string{"@ratelimit"}),
		"the selection is an OR across features")
	require.False(t, matchesGodogTags(filter, []string{"@basic-ratelimit", "@needs-settle-primitive"}),
		"the runner's exclusion must still apply inside a selected feature")
	require.False(t, matchesGodogTags(filter, []string{"@cors"}),
		"a feature outside the selection must not run")
}

func TestCombinedTagsKeepTheRunnerExclusionForEverySelectedTag(t *testing.T) {
	filter := combineTags("~@known-issue", "@A,@B,@C")

	for _, tag := range []string{"@A", "@B", "@C"} {
		require.True(t, matchesGodogTags(filter, []string{tag}), tag)
		require.False(t, matchesGodogTags(filter, []string{tag, "@known-issue"}),
			"%s: a selection after the first comma must not escape the runner's exclusion", tag)
	}
	require.False(t, matchesGodogTags(filter, []string{"@D"}))
}

func TestCombinedTagsPairEveryRunnerAlternativeWithEverySelection(t *testing.T) {
	filter := combineTags("@x,@y && ~@slow", " @A , @B ")

	require.Equal(t, "@x && @A,@x && @B,@y && ~@slow && @A,@y && ~@slow && @B", filter)
	require.True(t, matchesGodogTags(filter, []string{"@x", "@B"}))
	require.True(t, matchesGodogTags(filter, []string{"@y", "@A"}))
	require.False(t, matchesGodogTags(filter, []string{"@y", "@A", "@slow"}))
	require.False(t, matchesGodogTags(filter, []string{"@x"}), "the selection still applies")
	require.False(t, matchesGodogTags(filter, []string{"@A"}), "the runner's tags still apply")
	require.Equal(t, "@A,@B", combineTags("", "@A,@B"))
}

// scenariosGodogRuns runs an in-memory feature through godog with the tag filter and returns the
// names of the scenarios it selected, so the filter is checked against godog itself.
func scenariosGodogRuns(t *testing.T, tags string) []string {
	t.Helper()
	var ran []string
	status := godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			sc.Step(`^it runs$`, func() {})
			sc.Before(func(ctx context.Context, scenario *godog.Scenario) (context.Context, error) {
				ran = append(ran, scenario.Name)
				return ctx, nil
			})
		},
		Options: &godog.Options{Format: "progress", Output: io.Discard, Tags: tags, FeatureContents: []godog.Feature{{
			Name: "selection.feature",
			Contents: []byte("Feature: selection\n" +
				"  @A\n  Scenario: A\n    Given it runs\n" +
				"  @B @known-issue\n  Scenario: B known issue\n    Given it runs\n" +
				"  @B\n  Scenario: B\n    Given it runs\n"),
		}}},
	}.Run()
	require.Zero(t, status, "godog run with tags %q", tags)
	sort.Strings(ran)
	return ran
}

func TestCombinedTagsAgreeWithGodog(t *testing.T) {
	require.Equal(t, []string{"A", "B", "B known issue"}, scenariosGodogRuns(t, "~@known-issue && @A,@B"),
		"godog binds a bare && to the adjacent alternative only")
	require.Equal(t, []string{"A", "B"}, scenariosGodogRuns(t, combineTags("~@known-issue", "@A,@B")))
	require.Equal(t, []string{"B"}, scenariosGodogRuns(t, combineTags("~@known-issue", "@B")))
}

func TestUncombinedRunnerTagsStillExclude(t *testing.T) {
	filter := combineTags("~@needs-settle-primitive", "")

	require.True(t, matchesGodogTags(filter, []string{"@basic-ratelimit"}))
	require.False(t, matchesGodogTags(filter, []string{"@needs-settle-primitive"}))
}

func TestAllowDatabaseVariantFeatureOwners(t *testing.T) {
	owner := func(runner string, dbs ...components.DBType) featureOwner {
		set := make(map[components.DBType]bool, len(dbs))
		for _, db := range dbs {
			set[db] = true
		}
		return featureOwner{runner: runner, databases: set}
	}

	cases := []struct {
		name   string
		owners map[string]featureOwner
		want   bool
	}{
		{
			name: "distinct databases across sources",
			owners: map[string]featureOwner{
				"a/r": owner("r", components.SQLite),
				"b/r": owner("r", components.Postgres),
			},
			want: true,
		},
		{
			name: "matrices overlapping on one database",
			owners: map[string]featureOwner{
				"a/r": owner("r", components.SQLite, components.Postgres),
				"b/r": owner("r", components.Postgres, components.SQLServer),
			},
			want: false,
		},
		{
			name: "disjoint matrices",
			owners: map[string]featureOwner{
				"a/r": owner("r", components.SQLite, components.Postgres),
				"b/r": owner("r", components.SQLServer),
			},
			want: true,
		},
		{
			name: "different runner names",
			owners: map[string]featureOwner{
				"a/one": owner("one", components.SQLite),
				"b/two": owner("two", components.Postgres),
			},
			want: false,
		},
		{
			name:   "a single owner",
			owners: map[string]featureOwner{"a/r": owner("r", components.SQLite)},
			want:   false,
		},
		{
			name: "an owner with no database",
			owners: map[string]featureOwner{
				"a/r": owner("r"),
				"b/r": owner("r", components.Postgres),
			},
			want: false,
		},
		{
			name: "an unusable database",
			owners: map[string]featureOwner{
				"a/r": owner("r", components.DBType("")),
				"b/r": owner("r", components.Postgres),
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, allowDatabaseVariantFeatureOwners(tc.owners))
		})
	}
}

// shapedWiring selects a second service for the shaped test component.
type shapedWiring struct {
	Second bool   `yaml:"second"`
	Fail   string `yaml:"fail"`
}

// shapedRegistry registers a compose-backed component whose wiring can add a service that
// needs a PostgreSQL store, and replace the definition in malformed ways.
func shapedRegistry(t *testing.T) *components.Registry {
	t.Helper()
	def := &components.Definition{
		Name: "shaped", Alias: "shaped",
		Compose: &components.ComposeSpec{
			ComposeFile: "shaped.yaml", PrimaryService: "first", Services: []string{"first"},
		},
		Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
		DB: &components.DBContract{
			Supported:    []components.DBType{components.SQLite, components.Postgres},
			SelfMigrates: []components.DBType{components.SQLite, components.Postgres},
			Env:          func(components.DSN) map[string]string { return nil },
		},
		Wiring: components.TypedWiring[shapedWiring](),
	}
	def.ApplyWiring = func(in *components.Definition, wiring any) (*components.Definition, error) {
		w := wiring.(*shapedWiring)
		out := *in
		switch w.Fail {
		case "error":
			return nil, errors.New("refused")
		case "nil":
			return nil, nil
		case "rename":
			out.Name = "other"
			return &out, nil
		case "invalid":
			out.Endpoints = nil
			return &out, nil
		}
		if !w.Second {
			return in, nil
		}
		compose := *in.Compose
		compose.Services = append(append([]string(nil), in.Compose.Services...), "second")
		out.Compose = &compose
		db := *in.DB
		db.Supported = []components.DBType{components.Postgres}
		db.SelfMigrates = []components.DBType{components.Postgres}
		out.DB = &db
		return &out, nil
	}
	r := components.NewRegistry()
	require.NoError(t, r.Register(def))
	require.NoError(t, r.Register(&components.Definition{
		Name: "mock-jwks", Image: components.ImageRef{Ref: "j:test"}, Alias: "mock-jwks",
		Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
	}))
	require.NoError(t, r.Validate())
	return r
}

func TestApplyWiringSelectsTheDefinition(t *testing.T) {
	block := func(db, wiring string) string {
		return `
suite: s
blocks:
  - name: b
    components: [{name: shaped, db: ` + db + `}]
` + wiring + `
    runners: [{name: r, features: [f.feature]}]
`
	}
	registered, ok := shapedRegistry(t).Lookup("shaped")
	require.True(t, ok)

	t.Run("wiring that changes the definition reaches the resolved component", func(t *testing.T) {
		r, err := Load([]byte(block("postgres", "    wiring: {shaped: {second: true}}")), shapedRegistry(t))
		require.NoError(t, err)
		got := r.Blocks[0].Components[0]
		require.Equal(t, []string{"first", "second"}, got.Def.Compose.Services)
		require.Equal(t, components.Postgres, got.DB)
		require.Equal(t, []string{"first"}, registered.Compose.Services, "the registered definition must not change")
	})

	t.Run("no wiring and wiring that keeps the definition leave it as registered", func(t *testing.T) {
		for _, wiring := range []string{"", "    wiring: {shaped: {second: false}}"} {
			r, err := Load([]byte(block("sqlite", wiring)), shapedRegistry(t))
			require.NoError(t, err, wiring)
			require.Equal(t, []string{"first"}, r.Blocks[0].Components[0].Def.Compose.Services, wiring)
		}
	})

	t.Run("the selected definition decides the supported engines", func(t *testing.T) {
		_, err := Load([]byte(block("sqlite", "    wiring: {shaped: {second: true}}")), shapedRegistry(t))
		require.ErrorContains(t, err, `does not support db "sqlite"`)
	})

	for fail, want := range map[string]string{
		"error":   "wiring for \"shaped\": refused",
		"nil":     "selected no definition",
		"rename":  `renamed the component to "other"`,
		"invalid": "endpoints",
	} {
		t.Run("a hook that answers "+fail+" is rejected", func(t *testing.T) {
			_, err := Load([]byte(block("postgres", "    wiring: {shaped: {fail: "+fail+"}}")), shapedRegistry(t))
			require.ErrorContains(t, err, want)
		})
	}
}

func TestPlatformGatewayPolicySource(t *testing.T) {
	gateway := &components.Definition{Name: "platform-gateway"}
	other := &components.Definition{Name: "testbench"}
	block := func(components ...ResolvedComponent) *ResolvedBlock {
		return &ResolvedBlock{Components: components}
	}
	latest := filepath.FromSlash("../gateway-controllers/policies")

	cases := []struct {
		name  string
		block *ResolvedBlock
		want  string
	}{
		{name: "no block", block: nil, want: ""},
		{name: "no components", block: block(), want: ""},
		{name: "a component without a definition", block: block(ResolvedComponent{}), want: ""},
		{
			name:  "a policy source on another component",
			block: block(ResolvedComponent{Def: other, AddPoliciesFrom: "policies"}),
			want:  "",
		},
		{name: "bundled policies", block: block(ResolvedComponent{Def: gateway}), want: ""},
		{
			name: "a policy source",
			block: block(ResolvedComponent{Def: other},
				ResolvedComponent{Def: gateway, AddPoliciesFrom: "../gateway-controllers/policies"}),
			want: latest,
		},
		{
			name:  "a trailing separator",
			block: block(ResolvedComponent{Def: gateway, AddPoliciesFrom: "../gateway-controllers/policies/"}),
			want:  latest,
		},
		{
			name:  "a current-directory segment",
			block: block(ResolvedComponent{Def: gateway, AddPoliciesFrom: "../gateway-controllers/./policies"}),
			want:  latest,
		},
		{
			name:  "a doubled separator",
			block: block(ResolvedComponent{Def: gateway, AddPoliciesFrom: "../gateway-controllers//policies"}),
			want:  latest,
		},
		{
			name:  "a parent-directory segment",
			block: block(ResolvedComponent{Def: gateway, AddPoliciesFrom: "../gateway-controllers/policies/extra/.."}),
			want:  latest,
		},
		{
			name:  "a leading current-directory segment",
			block: block(ResolvedComponent{Def: gateway, AddPoliciesFrom: "./policies"}),
			want:  "policies",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, platformGatewayPolicySource(tc.block))
		})
	}
}

func TestTopologyVariantsPermitRepeatedFeatureBindings(t *testing.T) {
	suite := func(firstRunner, secondRunner, secondWiring string) string {
		return `
suite: s
blocks:
  - name: one
    components: [{name: shaped, db: {matrix: [sqlite, postgres]}}]
    runners: [{name: ` + firstRunner + `, features: [features/shared.feature]}]
  - name: two
    components: [{name: shaped, db: postgres}]
` + secondWiring + `
    runners: [{name: ` + secondRunner + `, features: [features/shared.feature]}]
`
	}

	r, err := Load([]byte(suite("r", "r", "    wiring: {shaped: {second: true}}")), shapedRegistry(t))
	require.NoError(t, err)
	require.Len(t, r.Blocks, 3)

	for name, src := range map[string]string{
		"same topology":                         suite("r", "r", ""),
		"same topology, wiring changes nothing": suite("r", "r", "    wiring: {shaped: {second: false}}"),
		"different runner names":                suite("r", "other", "    wiring: {shaped: {second: true}}"),
	} {
		_, err := Load([]byte(src), shapedRegistry(t))
		require.ErrorContains(t, err, `feature "features/shared.feature" is bound to 2 runners`, name)
	}
}

func TestTopologySignature(t *testing.T) {
	compose := func(services ...string) *components.Definition {
		return &components.Definition{Name: "c", Compose: &components.ComposeSpec{Services: services}}
	}
	block := func(cs ...ResolvedComponent) *ResolvedBlock { return &ResolvedBlock{Components: cs} }
	plain := &components.Definition{Name: "p"}

	require.Equal(t, "c[a,b] p", topologySignature(block(ResolvedComponent{Def: plain}, ResolvedComponent{Def: compose("b", "a")})))
	require.Equal(t, "px2", topologySignature(block(ResolvedComponent{Def: plain, Replicas: 2})))
	require.Equal(t, "", topologySignature(block(ResolvedComponent{})))
	require.Equal(t, "", topologySignature(block()))
	require.NotEqual(t, topologySignature(block(ResolvedComponent{Def: compose("a")})),
		topologySignature(block(ResolvedComponent{Def: compose("a", "b")})))
	require.False(t, allowTopologyVariantFeatureOwners(nil))
	require.False(t, allowTopologyVariantFeatureOwners(map[string]featureOwner{"b/r": {runner: "r", topologies: map[string]bool{"x": true}}}))
	require.False(t, allowTopologyVariantFeatureOwners(map[string]featureOwner{
		"a/r": {runner: "r", topologies: map[string]bool{"x": true, "y": true}},
		"b/r": {runner: "r", topologies: map[string]bool{"z": true}},
	}))
}

func TestFeatureOwnersByPolicySource(t *testing.T) {
	owner := func(source string) featureOwner {
		return featureOwner{runner: "r", policySource: source}
	}

	cases := []struct {
		name   string
		owners map[string]featureOwner
		want   map[string][]string
	}{
		{name: "no owners", owners: nil, want: map[string][]string{}},
		{name: "an empty owner set", owners: map[string]featureOwner{}, want: map[string][]string{}},
		{
			name:   "bundled policies only",
			owners: map[string]featureOwner{"a/r": owner(""), "b/r": owner("")},
			want:   map[string][]string{"": {"a/r", "b/r"}},
		},
		{
			name: "bundled policies and a policy source",
			owners: map[string]featureOwner{
				"a/r": owner(""),
				"b/r": owner(""),
				"c/r": owner("../gateway-controllers/policies"),
			},
			want: map[string][]string{"": {"a/r", "b/r"}, "../gateway-controllers/policies": {"c/r"}},
		},
		{
			name: "distinct policy sources",
			owners: map[string]featureOwner{
				"a/r": owner("policies"),
				"b/r": owner("../gateway-controllers/policies"),
			},
			want: map[string][]string{"policies": {"a/r"}, "../gateway-controllers/policies": {"b/r"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := featureOwnersByPolicySource(tc.owners)
			require.Len(t, got, len(tc.want))
			for source, want := range tc.want {
				group, ok := got[source]
				require.True(t, ok, "no group for policy source %q", source)
				names := make([]string, 0, len(group))
				for name, owner := range group {
					require.Equal(t, source, owner.policySource, "owner %q grouped under the wrong source", name)
					names = append(names, name)
				}
				require.ElementsMatch(t, want, names)
			}
		})
	}
}

func writePolicyTree(t *testing.T, root, policy, descriptor string, features ...string) {
	t.Helper()
	integration := filepath.Join(root, "policies", policy, policyIntegrationDir)
	require.NoError(t, os.MkdirAll(integration, 0o755))
	if descriptor != "" {
		require.NoError(t, os.WriteFile(filepath.Join(integration, policyDescriptorFile), []byte(descriptor), 0o600))
	}
	for _, feature := range features {
		path := filepath.Join(integration, filepath.FromSlash(feature))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("Feature: f\n"), 0o600))
	}
}

func policyRunnersSuite(version string) *Resolved {
	platformGateway := &components.Definition{Name: "platform-gateway", Image: components.ImageRef{Ref: "pg:test"}}
	return &Resolved{Blocks: []ResolvedBlock{{
		Name: "policies", Source: "policies", RunnersFrom: RunnersFromPolicies,
		Components: []ResolvedComponent{{
			Def: platformGateway, Version: version, BuildFromSource: version == "",
			AddPoliciesFrom: "policies",
		}},
	}}}
}

func selectedRunnerNames(block ResolvedBlock) []string {
	names := make([]string, 0, len(block.Runners))
	for _, runner := range block.Runners {
		names = append(names, runner.Name)
	}
	return names
}

func TestRunnersFromLoadsAndRejectsInvalidDeclarations(t *testing.T) {
	registry := gatewayVersionRegistry(t)
	resolved, err := Load([]byte(`
suite: s
blocks:
  - name: policies
    runnersFrom: policies
    components:
      - name: platform-gateway
        addPoliciesFrom: ../gateway-controllers/policies
`), registry)
	require.NoError(t, err)
	require.Equal(t, RunnersFromPolicies, resolved.Blocks[0].RunnersFrom)
	require.Empty(t, resolved.Blocks[0].Runners)

	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "unsupported source",
			body: "    runnersFrom: elsewhere\n    components: [{name: platform-gateway, addPoliciesFrom: p}]\n",
			want: `unsupported runnersFrom "elsewhere"`,
		},
		{
			name: "static runners",
			body: "    runnersFrom: policies\n    components: [{name: platform-gateway, addPoliciesFrom: p}]\n" +
				"    runners: [{name: r, features: [f.feature]}]\n",
			want: "runnersFrom cannot be combined with runners",
		},
		{
			name: "no policy tree",
			body: "    runnersFrom: policies\n    components: [{name: platform-gateway}]\n",
			want: "requires a platform-gateway component with addPoliciesFrom",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load([]byte("suite: s\nblocks:\n  - name: policies\n"+tc.body), registry)
			require.ErrorContains(t, err, tc.want)
		})
	}

	_, err = Load([]byte(`
suite: s
blocks:
  - name: first
    runnersFrom: policies
    components: [{name: platform-gateway, addPoliciesFrom: p}]
  - name: second
    runnersFrom: policies
    components: [{name: platform-gateway, addPoliciesFrom: p/}]
`), registry)
	require.ErrorContains(t, err, `both take runners from policy tree "p"`)
}

func TestPolicySelectionExpandsDescriptors(t *testing.T) {
	root := t.TempDir()
	writePolicyTree(t, root, "alpha", `
policy: alpha
runners:
  - name: main
    features: [features/alpha.feature]
  - name: modern
    tags: "gateway-version>=1.2.0"
    features: [features/modern.feature]
`, "features/alpha.feature", "features/modern.feature")
	writePolicyTree(t, root, "beta", `
policy: beta
runners:
  - name: main
    tags: "@smoke"
    features: [features/beta.feature]
`, "features/beta.feature")
	writePolicyTree(t, root, "gamma", "")

	t.Run("every policy with a descriptor by default", func(t *testing.T) {
		got, err := Selection{RepoRoot: root}.Apply(policyRunnersSuite(""))
		require.NoError(t, err)
		require.Equal(t, []string{"alpha/main", "alpha/modern", "beta/main"}, selectedRunnerNames(got.Blocks[0]))
		require.Empty(t, got.SkippedRunners)
		runner := got.Blocks[0].Runners[0]
		require.Equal(t, filepath.Join(root, "policies", "alpha", "it", "features", "alpha.feature"), runner.Features[0])
		require.Equal(t, "@smoke", got.Blocks[0].Runners[2].Tags)
		require.NoError(t, ValidateFeatureFiles(got, ""))
	})

	t.Run("only the requested policies", func(t *testing.T) {
		got, err := Selection{RepoRoot: root, Policies: []string{"beta", "beta"}}.Apply(policyRunnersSuite(""))
		require.NoError(t, err)
		require.Equal(t, []string{"beta/main"}, selectedRunnerNames(got.Blocks[0]))
	})

	t.Run("a policy without a descriptor is reported, not run", func(t *testing.T) {
		got, err := Selection{RepoRoot: root, Policies: []string{"beta", "gamma"}}.Apply(policyRunnersSuite(""))
		require.NoError(t, err)
		require.Equal(t, []string{"beta/main"}, selectedRunnerNames(got.Blocks[0]))
		require.Len(t, got.SkippedRunners, 1)
		require.Equal(t, "gamma", got.SkippedRunners[0].Runner)
		require.Contains(t, got.SkippedRunners[0].Reason, "no integration descriptor")
	})

	t.Run("version gating applies to descriptor runners", func(t *testing.T) {
		got, err := Selection{RepoRoot: root, Policies: []string{"alpha"}}.Apply(policyRunnersSuite("1.1.0"))
		require.NoError(t, err)
		require.Equal(t, []string{"alpha/main"}, selectedRunnerNames(got.Blocks[0]))
		require.Len(t, got.SkippedRunners, 1)
		require.Equal(t, "alpha/modern", got.SkippedRunners[0].Runner)
	})

	t.Run("nothing to run when every policy lacks a descriptor", func(t *testing.T) {
		_, err := Selection{RepoRoot: root, Policies: []string{"gamma"}}.Apply(policyRunnersSuite(""))
		require.ErrorIs(t, err, ErrNothingToRun)
		require.ErrorContains(t, err, "gamma")
	})

	t.Run("nothing to run when every runner is version gated", func(t *testing.T) {
		writePolicyTree(t, root, "delta", `
policy: delta
runners:
  - name: modern
    tags: "gateway-version>=1.2.0"
    features: [features/delta.feature]
`, "features/delta.feature")
		_, err := Selection{RepoRoot: root, Policies: []string{"delta"}}.Apply(policyRunnersSuite("1.1.0"))
		require.ErrorIs(t, err, ErrNothingToRun)
		require.ErrorContains(t, err, "delta/modern")
	})

	t.Run("unknown and malformed policy names are errors", func(t *testing.T) {
		_, err := Selection{RepoRoot: root, Policies: []string{"missing"}}.Apply(policyRunnersSuite(""))
		require.ErrorContains(t, err, `policy "missing" is not in policies`)
		_, err = Selection{RepoRoot: root, Policies: []string{"../alpha"}}.Apply(policyRunnersSuite(""))
		require.ErrorContains(t, err, `invalid policy name "../alpha"`)
	})

	t.Run("policies without a policy-driven block are an error", func(t *testing.T) {
		static := &Resolved{Blocks: []ResolvedBlock{{
			Name: "gateway", Source: "gateway", Components: []ResolvedComponent{{Def: &components.Definition{Name: "x"}}},
			Runners: []Runner{{Name: "r", Features: []string{"f.feature"}}},
		}}}
		_, err := Selection{Policies: []string{"alpha"}}.Apply(static)
		require.ErrorContains(t, err, "no selected block takes its runners from a policy tree")
	})

	t.Run("a policy block needs the repository root", func(t *testing.T) {
		_, err := Selection{}.Apply(policyRunnersSuite(""))
		require.ErrorContains(t, err, "needs Selection.RepoRoot")
	})

	t.Run("a missing policy tree is an error", func(t *testing.T) {
		_, err := Selection{RepoRoot: t.TempDir()}.Apply(policyRunnersSuite(""))
		require.ErrorContains(t, err, "reading policy tree")
	})

	t.Run("a skipped block never reads the policy tree", func(t *testing.T) {
		suite := policyRunnersSuite("")
		other := ResolvedBlock{
			Name: "other", Source: "other", Components: []ResolvedComponent{{Def: &components.Definition{Name: "x"}}},
			Runners: []Runner{{Name: "r", Features: []string{"f.feature"}}},
		}
		suite.Blocks = append(suite.Blocks, other)
		got, err := Selection{RepoRoot: t.TempDir(), SkipBlocks: []string{"policies"}}.Apply(suite)
		require.NoError(t, err)
		require.Len(t, got.Blocks, 1)
		require.Equal(t, "other", got.Blocks[0].Name)
	})
}

func TestPolicyDescriptorRejectsInvalidDeclarations(t *testing.T) {
	cases := []struct {
		name       string
		descriptor string
		features   []string
		want       string
	}{
		{name: "wrong policy", descriptor: "policy: other\nrunners: [{name: r, features: [a.feature]}]", features: []string{"a.feature"}, want: `descriptor names policy "other"`},
		{name: "no runners", descriptor: "policy: p\nrunners: []", want: "declares no runners"},
		{name: "unnamed runner", descriptor: "policy: p\nrunners: [{features: [a.feature]}]", features: []string{"a.feature"}, want: "a runner has no name"},
		{name: "duplicate runner", descriptor: "policy: p\nrunners: [{name: r, features: [a.feature]}, {name: r, features: [a.feature]}]", features: []string{"a.feature"}, want: `duplicate runner name "r"`},
		{name: "no features", descriptor: "policy: p\nrunners: [{name: r}]", want: "declares no features"},
		{name: "escaping feature", descriptor: "policy: p\nrunners: [{name: r, features: [../../x.feature]}]", want: "must be a path inside the it directory"},
		{name: "absolute feature", descriptor: "policy: p\nrunners: [{name: r, features: [/etc/x.feature]}]", want: "must be a path inside the it directory"},
		{name: "not a feature", descriptor: "policy: p\nrunners: [{name: r, features: [a.txt]}]", features: []string{"a.txt"}, want: "is not a .feature file"},
		{name: "missing feature", descriptor: "policy: p\nrunners: [{name: r, features: [a.feature]}]", want: `feature "a.feature" does not exist`},
		{name: "unknown field", descriptor: "policy: p\nprofile: x\nrunners: [{name: r, features: [a.feature]}]", features: []string{"a.feature"}, want: "field profile not found"},
		{name: "two documents", descriptor: "policy: p\nrunners: [{name: r, features: [a.feature]}]\n---\npolicy: p", features: []string{"a.feature"}, want: "single YAML document"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writePolicyTree(t, root, "p", tc.descriptor, tc.features...)
			_, err := Selection{RepoRoot: root, Policies: []string{"p"}}.Apply(policyRunnersSuite(""))
			require.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("symlinked feature", func(t *testing.T) {
		root := t.TempDir()
		writePolicyTree(t, root, "p", "policy: p\nrunners: [{name: r, features: [a.feature]}]")
		outside := filepath.Join(root, "outside.feature")
		require.NoError(t, os.WriteFile(outside, []byte("Feature: f\n"), 0o600))
		require.NoError(t, os.Symlink(outside, filepath.Join(root, "policies", "p", policyIntegrationDir, "a.feature")))
		_, err := Selection{RepoRoot: root, Policies: []string{"p"}}.Apply(policyRunnersSuite(""))
		require.ErrorContains(t, err, "must be a regular file")
	})
}

func TestPoliciesFlagAccumulates(t *testing.T) {
	var flags Selection
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.Flags(fs)
	require.NoError(t, fs.Parse([]string{"-policies=a, b", "-policies=c"}))
	require.Equal(t, []string{"a", "b", "c"}, flags.Policies)
}

// "latest" selects the images published nightly from main: they are pulled like a release
// from the chosen repository, but they carry the current contract, so runners are matched as
// they are for a source build and no release configuration profile is looked up.
func TestGatewayVersionLatestPullsPublishedImagesWithTheCurrentContract(t *testing.T) {
	atLeast, err := parseGatewayVersionConstraint("gateway-version>=1.2.0")
	require.NoError(t, err)
	below, err := parseGatewayVersionConstraint("gateway-version<1.2.0")
	require.NoError(t, err)
	original := &components.Definition{
		Name:  "platform-gateway",
		Image: components.ImageRef{Ref: "ghcr.io/wso2/api-platform/gateway-controller:1.2.0-SNAPSHOT"},
		Compose: &components.ComposeSpec{Env: map[string]string{
			"PG_CONTROLLER_IMAGE": "ghcr.io/wso2/api-platform/gateway-controller:1.2.0-SNAPSHOT",
			"PG_RUNTIME_IMAGE":    "ghcr.io/wso2/api-platform/gateway-runtime:1.2.0-SNAPSHOT",
		}},
		Config: &components.ConfigInjection{
			Versioned: map[string]components.ConfigProfile{"1.1.0": {}, "1.2.0": {}},
		},
	}
	newSuite := func() *Resolved {
		return &Resolved{Blocks: []ResolvedBlock{{
			Name:       "policies",
			Components: []ResolvedComponent{{Def: original, BuildFromSource: true, AddPoliciesFrom: "policies"}},
			Runners: []Runner{
				{Name: "current", GatewayVersion: &atLeast},
				{Name: "legacy", GatewayVersion: &below},
				{Name: "any"},
			},
		}}}
	}

	for _, spelling := range []string{"latest", "LATEST", " latest "} {
		selected, err := (Selection{
			GatewayVersion: spelling,
			GatewayHost:    "registry.example/test-gateway",
		}).Apply(newSuite())
		require.NoError(t, err, spelling)

		component := selected.Blocks[0].Components[0]
		require.Equal(t, "latest", component.Version)
		require.False(t, component.BuildFromSource, "latest is pulled, never built from gateway source")
		require.Equal(t, "registry.example/test-gateway/gateway-controller:latest", component.Def.Compose.Env["PG_CONTROLLER_IMAGE"])
		require.Equal(t, "registry.example/test-gateway/gateway-runtime:latest", component.Def.Compose.Env["PG_RUNTIME_IMAGE"])
		require.Equal(t, "ghcr.io/wso2/api-platform/gateway-controller:1.2.0-SNAPSHOT", original.Compose.Env["PG_CONTROLLER_IMAGE"])

		var names []string
		for _, runner := range selected.Blocks[0].Runners {
			names = append(names, runner.Name)
		}
		require.Equal(t, []string{"current", "any"}, names, "matched as the current source contract")
		require.Len(t, selected.SkippedRunners, 1)
		require.Equal(t, "legacy", selected.SkippedRunners[0].Runner)
		require.Contains(t, selected.SkippedRunners[0].Reason, "current source build")
	}
}

// replicaWiring names replicas, so the loader checks it against the block's replica count.
type replicaWiring struct {
	Replica int `yaml:"replica"`
}

func (w *replicaWiring) ValidateReplicas(replicas int) error {
	if w.Replica > replicas {
		return fmt.Errorf("replica %d is not run", w.Replica)
	}
	return nil
}

func TestWiringIsCheckedAgainstTheReplicaCount(t *testing.T) {
	registry := components.NewRegistry()
	require.NoError(t, registry.Register(&components.Definition{
		Name: "replicated", Image: components.ImageRef{Ref: "r:test"}, Alias: "replicated",
		Endpoints: []components.Endpoint{{Name: "http", Port: 8080, Scheme: "http"}},
		Wiring:    components.TypedWiring[replicaWiring](),
	}))
	block := func(replicas, replica int) []byte {
		return []byte(fmt.Sprintf(`
suite: s
blocks:
  - name: b
    components: [{name: replicated, replicas: %d}]
    wiring: {replicated: {replica: %d}}
    runners: [{name: r, features: [f.feature]}]
`, replicas, replica))
	}
	_, err := Load(block(2, 2), registry)
	require.NoError(t, err)
	_, err = Load(block(2, 3), registry)
	require.ErrorContains(t, err, `component "replicated" wiring: replica 3 is not run`)
}
