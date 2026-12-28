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

package cloud_test

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/stretchr/testify/require"

	frameworkbuilder "github.com/wso2/api-platform/tests/framework/core/builder"
	"github.com/wso2/api-platform/tests/framework/core/catalog"
	"github.com/wso2/api-platform/tests/framework/core/catalog/shared"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	frameworkruntime "github.com/wso2/api-platform/tests/framework/core/runtime"
	"github.com/wso2/api-platform/tests/framework/core/topology"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
	cloudsteps "github.com/wso2/api-platform/tests/framework/suites/cloud/steps/cloudconsole"
)

var selection topology.Selection

func TestMain(m *testing.M) {
	selection.Flags(flag.CommandLine)
	flag.Parse()

	coverageMode := "false"
	if selection.Coverage {
		coverageMode = "true"
	}
	if err := os.Setenv(shared.EnvCoverageMode, coverageMode); err != nil {
		fmt.Fprintln(os.Stderr, "setting coverage mode:", err)
		os.Exit(1)
	}

	if blocks, runners, ok := suiteShape(); ok {
		if to, raised := frameworkruntime.EnsureParallelBudget(blocks, runners); raised {
			fmt.Fprintln(os.Stderr, frameworkruntime.ParallelBudgetNotice(runtime.GOMAXPROCS(0), to))
		}
	}

	os.Exit(m.Run())
}

func suiteShape() (blocks, maxRunners int, ok bool) {
	dir, err := os.Getwd()
	if err != nil {
		return 0, 0, false
	}
	return suiteShapeAt(dir, selection)
}

func suiteShapeAt(dir string, selected topology.Selection) (blocks, maxRunners int, ok bool) {
	registry, err := catalog.Registry()
	if err != nil {
		return 0, 0, false
	}
	resolved, err := topology.LoadFile(filepath.Join(dir, "cloud-suite.yaml"), registry)
	if err != nil {
		return 0, 0, false
	}
	narrowed, err := selected.Apply(resolved)
	if err != nil {
		return 0, 0, false
	}
	for i := range narrowed.Blocks {
		if p := narrowed.Blocks[i].EffectiveParallel(); p > maxRunners {
			maxRunners = p
		}
	}
	return len(narrowed.Blocks), maxRunners, true
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("locating the working directory: %v", err)
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Skip("could not locate the repository root")
	return ""
}

// TestCloudSuite runs the externally hosted cloud suite declared in YAML.
// staleGatewaySweepBudget bounds the end-of-run sweep of gateways earlier runs left; a later run
// removes what it could not.
const staleGatewaySweepBudget = 5 * time.Minute

// staleAPISweepBudget bounds the end-of-run sweep of APIs earlier runs left in the suite's
// projects; a later run removes what it could not.
const staleAPISweepBudget = 5 * time.Minute

func TestCloudSuite(t *testing.T) {
	if selection.CloudEnvironment == "" {
		t.Skip("cloud suite requires -cloud-env; external cloud coverage is opt-in")
	}
	root := repoRoot(t)
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("locating the suite directory: %v", err)
	}

	registry, err := catalog.Registry()
	if err != nil {
		t.Fatalf("building the component registry: %v", err)
	}
	resolved, err := topology.LoadFile(filepath.Join(dir, "cloud-suite.yaml"), registry)
	if err != nil {
		t.Fatalf("loading the suite: %v", err)
	}
	if err := topology.ValidateFeatureFiles(resolved, dir); err != nil {
		t.Fatalf("validating feature files: %v", err)
	}
	narrowed, err := selection.Apply(resolved)
	if err != nil {
		t.Fatalf("applying the selection: %v", err)
	}
	for _, skipped := range narrowed.SkippedRunners {
		t.Logf("skipped runner %s/%s: %s", skipped.Block, skipped.Runner, skipped.Reason)
	}
	for _, skipped := range narrowed.SkippedBlocks {
		t.Logf("skipped block %s: %s", skipped.Block, skipped.Reason)
	}
	if err := catalog.BuildSources(context.Background(), narrowed, root, frameworkbuilder.ExecRunner{}, selection.Coverage); err != nil {
		t.Fatalf("building source images: %v", err)
	}

	finalizer := cloudsteps.NewFinalizer()
	// The starter makes sure the organisation holds the projects the runners work in first (creating
	// one it lacks), and checks the rest of what the organisation holds when a scenario first needs
	// it, so a run of apip-basic alone checks the gateway (reading its project's pipeline binding to
	// do so) and never looks at the organisation's portals or other environments.
	starter, err := cloudsteps.NewStarter()
	if err != nil {
		t.Fatalf("creating the cloud run starter: %v", err)
	}
	// Cleanup runs after every runner has finished, also when a scenario failed or a runner
	// panicked. The starter says which scenarios the organisation could not support and fails the
	// run for what it tried to prepare and could not; the finalizer removes what the per-scenario
	// cleanup left in the shared organisation.
	t.Cleanup(func() {
		for _, line := range starter.Report() {
			t.Logf("cloud run starter: %s", line)
		}
		if err := starter.Failures(); err != nil {
			t.Errorf("cloud run starter could not prepare the organisation: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		removed, err := finalizer.Finalize(ctx)
		for _, resource := range removed {
			t.Logf("cloud run finalizer removed a leftover: %s", resource)
		}
		if err != nil {
			t.Errorf("cloud run finalizer left resources in the organisation: %v", err)
		}
		// After the finalizer has unpublished the run's listings, the portal administrator removes
		// what every run left on the shared portal. A leftover it cannot remove is reported, and
		// does not fail the run.
		swept, err := starter.SweepPortal(ctx, finalizer.Owns)
		for _, resource := range swept {
			t.Logf("cloud run portal sweep removed a leftover: %s", resource)
		}
		if err != nil {
			t.Logf("cloud run portal sweep could not remove every leftover: %v", err)
		}
		// A run that was interrupted never reached its finalizer, so the gateways its scenarios
		// requested stay in the organisation. Any later run removes them once they are old enough to
		// be no running run's. It runs last, with a budget of its own, so refused deletes cannot take
		// the time of the sweeps above. A gateway it cannot remove is reported, and does not fail the
		// run.
		gatewayCtx, cancelGateways := context.WithTimeout(context.Background(), staleGatewaySweepBudget)
		defer cancelGateways()
		stale, err := finalizer.SweepStaleGateways(gatewayCtx, time.Now())
		for _, resource := range stale {
			t.Logf("cloud run gateway sweep removed a gateway an earlier run left: %s", resource)
		}
		if err != nil {
			t.Logf("cloud run gateway sweep could not remove every stale gateway: %v", err)
		}
		// The same holds for the APIs its scenarios created in the suite's projects. This sweep has
		// a budget of its own too, and an API it cannot remove is reported and does not fail the run.
		apiCtx, cancelAPIs := context.WithTimeout(context.Background(), staleAPISweepBudget)
		defer cancelAPIs()
		staleAPIs, err := finalizer.SweepStaleAPIs(apiCtx, time.Now())
		for _, resource := range staleAPIs {
			t.Logf("cloud run API sweep removed an API an earlier run left: %s", resource)
		}
		if err != nil {
			t.Logf("cloud run API sweep could not remove every stale API: %v", err)
		}
	})

	frameworkruntime.Run(t, narrowed, frameworkruntime.Deps{
		RepoRoot:    root,
		FeatureRoot: dir,
		Steps: func(topo *frameworkruntime.Topology) (frameworkruntime.StepRegistrar, error) {
			// The organisation must hold what the scenarios rely on, such as a gateway, before
			// any runner starts; the first runner prepares it and the others share the result.
			prepare, cancelPrepare := context.WithTimeout(context.Background(), 20*time.Minute)
			defer cancelPrepare()
			if err := starter.Start(prepare, topo); err != nil {
				return nil, fmt.Errorf("preparing the cloud organisation: %w", err)
			}
			timeout := topo.PropagationTimeout
			if timeout <= 0 {
				timeout = retry.PropagationCeiling
			}
			client := httpx.NewClient(httpx.Options{
				Timeout:    timeout,
				MaxRetries: 3,
				RetryDelay: 2 * time.Second,
			})
			funnel := httpx.NewFunnel(client, 3, 2*time.Second)
			return func(sc *godog.ScenarioContext) {
				finalizer.Register(sc, topo, funnel)
				starter.Register(sc)
			}, nil
		},
		CleanupDeleters: func(reg *cleanup.Registry, topo *frameworkruntime.Topology) {
			if err := cloudsteps.RegisterDeleters(reg, topo); err != nil {
				t.Fatalf("registering cloud cleanup handlers: %v", err)
			}
		},
	})
}

func TestSuiteShapeReturnsResolvedBlockAndRunnerCounts(t *testing.T) {
	dir := t.TempDir()
	fixture := `
suite: fixture-suite

blocks:
  - name: apip-cloud
    components:
      - name: cloud-console
    runners:
      - name: apip-basic
        features: [features/apip_basic.feature]
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cloud-suite.yaml"), []byte(fixture), 0o644))

	blocks, maxRunners, ok := suiteShapeAt(dir, topology.Selection{CloudEnvironment: "development"})
	require.True(t, ok)
	require.Equal(t, 1, blocks)
	require.Equal(t, 1, maxRunners)
}

func TestCloudSuiteUsesFrameworkTimeoutDefaults(t *testing.T) {
	dir, err := os.Getwd()
	require.NoError(t, err)
	registry, err := catalog.Registry()
	require.NoError(t, err)
	resolved, err := topology.LoadFile(filepath.Join(dir, "cloud-suite.yaml"), registry)
	require.NoError(t, err)
	require.Equal(t, 5*time.Minute, resolved.Timeouts.Boot)
	require.Equal(t, 60*time.Second, resolved.Timeouts.Propagation)
}

func TestSuiteShapeRejectsMissingSuiteFile(t *testing.T) {
	blocks, maxRunners, ok := suiteShapeAt(t.TempDir(), topology.Selection{CloudEnvironment: "development"})
	require.False(t, ok)
	require.Zero(t, blocks)
	require.Zero(t, maxRunners)
}

func TestRepoRootFindsWorkspaceRoot(t *testing.T) {
	root := repoRoot(t)
	_, err := os.Stat(filepath.Join(root, "go.work"))
	require.NoError(t, err)
}
