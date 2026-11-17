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

package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/moby/moby/api/types/container"
	dockernet "github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/wso2/api-platform/tests/framework/core/assets"
	"github.com/wso2/api-platform/tests/framework/core/components"
	"github.com/wso2/api-platform/tests/framework/core/logcapture"
)

const (
	labelBlock          = "io.wso2.apip.it.block"
	labelComponent      = "io.wso2.apip.it.component"
	labelFramework      = "io.wso2.apip.it"
	frameworkLabelValue = "integration-v2"

	// defaultStartTimeout bounds container startup when no override is provided.
	defaultStartTimeout = 5 * time.Minute
	// maxOutputBytes bounds command output retained in memory for diagnostics.
	maxOutputBytes int64 = 1 << 20
	// maxLogBytes bounds one container's log read. Steps that read what a service logged after
	// a request count bytes from the start of the log, so a block whose runners share a stack
	// must read all of it.
	maxLogBytes int64 = 64 << 20
)

// Options contains the resolved values used to start one component instance.
type Options struct {
	// Network is the block's private network. Required.
	Network *Network

	// Ordinal and Replicas position this instance among its component's replicas.
	Ordinal  int
	Replicas int

	// InstanceSuffix names a compose instance's services in place of the suffix its ordinal
	// gives, for an instance started beside the block's own.
	InstanceSuffix string

	// Partition is the block's testbench partition (its PartitionKey), substituted into a
	// compose instance's staged files as ${BLOCK}, the name config overlays use for it.
	Partition string

	// Env is merged over the definition's static Env. This is where a resolved DSN
	// and any wiring-derived values arrive.
	Env map[string]string

	// ConfigContent is the assembled configuration file. When non-nil it is copied to
	// the definition's ConfigInjection.ContainerPath before start, because the
	// products read configuration once at boot.
	ConfigContent []byte

	// Files are extra host files to copy in, resolved to absolute paths already.
	Files []components.FileMount

	// RepoRoot resolves the relative paths in the definition's Files.
	RepoRoot string

	// StartTimeout overrides defaultStartTimeout.
	StartTimeout time.Duration

	// Arch overrides the detected architecture, for testing image substitution.
	Arch string

	// StableHostPorts publishes endpoints on explicitly selected host ports. It is required
	// for components that may be attached to multiple networks during their lifetime.
	StableHostPorts bool

	// LogWriter, when non-nil, receives this container's stdout/stderr for the whole
	// container lifetime, tagged with the component's name. Nil in a default run — the
	// suite decides whether container output is being collected at all.
	LogWriter *logcapture.Writer

	// SharedLogs, when non-nil, is the run-scoped sink LaunchShared writes a shared
	// component's output to. A shared component outlives every block, so LogWriter — which
	// belongs to one block — is the wrong destination for it.
	SharedLogs *logcapture.Sink
}

// Container is a started component: its Instance for addressing, plus the handle needed
// to stop it and read its logs.
type Container struct {
	Instance  *components.Instance
	container testcontainers.Container
	def       *components.Definition
	// stoppedAt holds the exit time Docker recorded when Halt last stopped the container on
	// purpose, so only an exit that differs from it is reported. Empty when none is recorded.
	stoppedAt atomic.Value
}

// Launch starts one instance and waits for its container-level readiness strategy.
func Launch(ctx context.Context, def *components.Definition, opts Options) (*Container, error) {
	if ctx == nil {
		return nil, fmt.Errorf("runtime: launch requires a context")
	}
	if def == nil {
		return nil, fmt.Errorf("runtime: definition is required")
	}
	if opts.Network == nil {
		return nil, fmt.Errorf("runtime: %s needs a network", def)
	}
	replicas := opts.Replicas
	if replicas <= 0 {
		replicas = 1
	}

	alias, err := components.AliasFor(def, opts.Ordinal, replicas)
	if err != nil {
		return nil, err
	}

	arch := opts.Arch
	if arch == "" {
		arch = runtime.GOARCH
	}

	req, err := buildRequest(def, opts, alias, arch, replicas)
	if err != nil {
		return nil, err
	}

	started, err := startWithPortRetry(ctx, def, opts, alias, arch, replicas, req)
	if err != nil {
		if started != nil {
			cleanupErr := started.Terminate(context.Background())
			return nil, fmt.Errorf("runtime: starting %s: %w", def, errors.Join(err, cleanupErr))
		}
		return nil, fmt.Errorf("runtime: starting %s: %w", def, err)
	}

	inst, err := buildInstance(ctx, def, started, opts.Ordinal, replicas)
	if err != nil {
		cleanupErr := started.Terminate(context.Background())
		return nil, errors.Join(err, cleanupErr)
	}

	return &Container{Instance: inst, container: started, def: def}, nil
}

func buildRequest(
	def *components.Definition, opts Options, alias, arch string, replicas int,
) (*testcontainers.ContainerRequest, error) {
	exposed := make([]string, 0, len(def.Endpoints))
	var awaited []wait.Strategy
	bindings := dockernet.PortMap{}
	for _, e := range def.Endpoints {
		spec := strconv.Itoa(e.Port) + "/tcp"
		exposed = append(exposed, spec)
		if opts.StableHostPorts {
			hostPort, perr := freeHostPort()
			if perr != nil {
				return nil, fmt.Errorf("runtime: choosing a stable host port for %s/%s: %w",
					def.Name, e.Name, perr)
			}
			port, perr := dockernet.ParsePort(spec)
			if perr != nil {
				return nil, fmt.Errorf("runtime: parsing port %q for %s: %w", spec, def.Name, perr)
			}
			bindings[port] = []dockernet.PortBinding{{
				HostIP:   netip.AddrFrom4([4]byte{0, 0, 0, 0}),
				HostPort: strconv.Itoa(hostPort),
			}}
		}
		if e.AwaitListening {
			awaited = append(awaited, wait.ForListeningPort(spec))
		}
	}

	env := make(map[string]string, len(def.Env)+len(opts.Env))
	for k, v := range def.Env {
		env[k] = v
	}
	for k, v := range opts.Env {
		env[k] = v // block-resolved values win over static definition values
	}

	files, err := resolveFiles(def, opts)
	if err != nil {
		return nil, err
	}

	timeout := opts.StartTimeout
	if timeout <= 0 {
		timeout = defaultStartTimeout
	}

	var strategy wait.Strategy
	if len(awaited) > 0 {
		strategy = wait.ForAll(awaited...).WithStartupTimeout(timeout)
	}

	image := def.Image.Resolve(arch)
	req := &testcontainers.ContainerRequest{
		Image:           image,
		AlwaysPullImage: isFloatingImageTag(image),
		ExposedPorts:    exposed,
		Env:             env,
		Networks:        []string{opts.Network.Name()},
		NetworkAliases:  map[string][]string{opts.Network.Name(): networkAliases(def, alias, replicas)},
		Files:           files,
		WaitingFor:      strategy,
		Labels: map[string]string{
			labelFramework: frameworkLabelValue,
			labelBlock:     opts.Network.Block(),
			labelComponent: def.Name,
		},
	}
	if len(bindings) > 0 {
		chainHostConfig(req, func(hc *container.HostConfig) {
			hc.PortBindings = bindings
		})
		// Keep the permanent home network as the gateway when block networks are
		// attached or detached. A gateway change recreates published port forwarding,
		// briefly refusing requests even when the host port numbers stay the same.
		req.EndpointSettingsModifier = func(endpoints map[string]*dockernet.EndpointSettings) {
			if settings := endpoints[opts.Network.Name()]; settings != nil {
				settings.GwPriority = 1
			}
		}
	}
	if len(def.Cmd) > 0 {
		req.Cmd = def.Cmd
	}
	if replicas > 1 {
		req.Labels[labelComponent] = fmt.Sprintf("%s#%d", def.Name, opts.Ordinal+1)
	}

	applyLimits(req, def.Limits)
	if opts.LogWriter != nil {
		consumer := opts.LogWriter.Consumer(def.Name)
		req.LogConsumerCfg = &testcontainers.LogConsumerConfig{Consumers: []testcontainers.LogConsumer{consumer}}
	}
	return req, nil
}

// resolveFiles collects the definition's static file mounts plus the assembled config.
func resolveFiles(def *components.Definition, opts Options) ([]testcontainers.ContainerFile, error) {
	var files []testcontainers.ContainerFile

	appendMount := func(m components.FileMount) error {
		if (m.HostPath == "" && len(m.Content) == 0) || m.ContainerPath == "" {
			return fmt.Errorf("runtime: %s has a file mount missing a path", def)
		}
		mode := m.Mode
		if mode == 0 {
			mode = 0o644
		}
		file := testcontainers.ContainerFile{ContainerFilePath: m.ContainerPath, FileMode: mode}
		if len(m.Content) > 0 {
			file.Reader = bytes.NewReader(m.Content)
		} else {
			file.HostFilePath = absPath(opts.RepoRoot, m.HostPath)
		}
		files = append(files, file)
		return nil
	}

	for _, m := range def.Files {
		if err := appendMount(m); err != nil {
			return nil, err
		}
	}
	for _, m := range opts.Files {
		if err := appendMount(m); err != nil {
			return nil, err
		}
	}

	if opts.ConfigContent != nil {
		if def.Config == nil {
			return nil, fmt.Errorf("runtime: %s was given config content but declares no config injection", def)
		}
		files = append(files, testcontainers.ContainerFile{
			Reader:            bytesReader(opts.ConfigContent),
			ContainerFilePath: def.Config.ContainerPath,
			FileMode:          0o644,
		})
	}

	return files, nil
}

// buildInstance records the host ports assigned to a started container.
func buildInstance(
	ctx context.Context, def *components.Definition, c testcontainers.Container, ordinal, replicas int,
) (*components.Instance, error) {
	host, err := c.Host(ctx)
	if err != nil {
		return nil, fmt.Errorf("runtime: resolving host for %s: %w", def, err)
	}

	mapped := make(map[int]int, len(def.Endpoints))
	for _, e := range def.Endpoints {
		p, err := c.MappedPort(ctx, strconv.Itoa(e.Port)+"/tcp")
		if err != nil {
			continue
		}
		mapped[e.Port] = int(p.Num())
	}

	return components.NewInstance(def, ordinal, replicas, host, mapped)
}

// startWithPortRetry retries startup after a host-port conflict.
func startWithPortRetry(
	ctx context.Context, def *components.Definition, opts Options,
	alias, arch string, replicas int, req *testcontainers.ContainerRequest,
) (testcontainers.Container, error) {
	const attempts = 4

	var started testcontainers.Container
	var err error
	for attempt := range attempts {
		started, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: *req,
			Started:          true,
		})
		if err == nil || !opts.StableHostPorts || !isPortConflict(err) || attempt == attempts-1 {
			return started, err
		}
		if started != nil {
			_ = started.Terminate(ctx)
			started = nil
		}
		req, err = buildRequest(def, opts, alias, arch, replicas)
		if err != nil {
			return nil, err
		}
	}
	return started, err
}

// isPortConflict reports whether an error indicates a host-port conflict.
func isPortConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "address already in use") ||
		strings.Contains(msg, "port is already allocated") ||
		strings.Contains(msg, "failed programming external connectivity")
}

// freeHostPort asks the OS to assign an unused local port.
func freeHostPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Stop terminates the container. It is safe to call repeatedly.
func (c *Container) Stop(ctx context.Context) error {
	if c == nil || c.container == nil {
		return nil
	}
	inner := c.container
	warnIfExited(ctx, c.def.Name, inner, recorded(&c.stoppedAt))
	if err := inner.Terminate(ctx); err != nil {
		return fmt.Errorf("runtime: terminating %s: %w", c.def, err)
	}
	c.container = nil
	return nil
}

// exitTime is the exit time Docker records for the container's latest execution, or "" when it
// cannot be read. Recording "" leaves nothing to match, so a later exit is reported, not hidden.
func exitTime(ctx context.Context, c testcontainers.Container) string {
	state, err := c.State(ctx)
	if err != nil {
		return ""
	}
	return state.FinishedAt
}

// recorded returns the exit time a deliberate stop stored in v, or "" when none was stored.
func recorded(v *atomic.Value) string {
	s, _ := v.Load().(string)
	return s
}

// warnIfExited logs a container that is no longer running, with its exit code and whether it
// was killed for running out of memory, unless its exit is the deliberate stop whose exit time
// is deliberate. Without it, a container that died mid-run leaves only connection errors in the
// scenarios that called it. A container whose state cannot be read is not reported, and it
// returns whether the state could be read.
func warnIfExited(ctx context.Context, name string, c testcontainers.Container, deliberate string) bool {
	state, err := c.State(ctx)
	if err != nil {
		return false
	}
	if state.Running || deliberate != "" && state.FinishedAt == deliberate {
		return true
	}
	slog.Warn("container had exited before teardown", "container", name, "status", state.Status,
		"exitCode", state.ExitCode, "oomKilled", state.OOMKilled, "finishedAt", state.FinishedAt, "error", state.Error)
	return true
}

// Halt stops the container's processes without removing the container, so Resume can start
// it again with its filesystem intact. The container stays owned by the block and is still
// removed at teardown.
func (c *Container) Halt(ctx context.Context) error {
	if c == nil || c.container == nil {
		return fmt.Errorf("runtime: no container to halt")
	}
	// Stopping an already exited container succeeds, so an exit of its own is reported before
	// the deliberate stop is recorded over it.
	readBefore := warnIfExited(ctx, c.def.Name, c.container, recorded(&c.stoppedAt))
	if err := c.container.Stop(ctx, nil); err != nil {
		return fmt.Errorf("runtime: halting %s: %w", c.def, err)
	}
	// When the state before the stop could not be read, the container may already have exited
	// on its own, so the stop is not recorded and the earlier record, if any, stands.
	if readBefore {
		c.stoppedAt.Store(exitTime(ctx, c.container))
	}
	return nil
}

// Resume starts a halted container, waits for its readiness strategy and re-reads its host
// ports, which Docker may reassign when a container starts again.
func (c *Container) Resume(ctx context.Context) error {
	if c == nil || c.container == nil {
		return fmt.Errorf("runtime: no container to resume")
	}
	if err := c.container.Start(ctx); err != nil {
		return fmt.Errorf("runtime: resuming %s: %w", c.def, err)
	}
	if c.Instance == nil || c.def == nil {
		return nil
	}
	mapped := make(map[int]int, len(c.def.Endpoints))
	for _, e := range c.def.Endpoints {
		p, err := c.container.MappedPort(ctx, strconv.Itoa(e.Port)+"/tcp")
		if err != nil {
			// Publishing a map without this port would make later calls to it fail with a
			// misleading missing-port error.
			return fmt.Errorf("runtime: resolving port %d of resumed %s: %w", e.Port, c.def, err)
		}
		mapped[e.Port] = int(p.Num())
	}
	c.Instance.RefreshPorts(mapped)
	return nil
}

// Pause freezes every process in the container. Open connections stay established but get no
// answer until Unpause.
func (c *Container) Pause(ctx context.Context) error { return c.setPaused(ctx, true) }

// Unpause thaws a container frozen by Pause.
func (c *Container) Unpause(ctx context.Context) error { return c.setPaused(ctx, false) }

func (c *Container) setPaused(ctx context.Context, paused bool) error {
	verb := "unpause"
	if paused {
		verb = "pause"
	}
	if c == nil || c.container == nil {
		return fmt.Errorf("runtime: no container to %s", verb)
	}
	docker, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		return fmt.Errorf("runtime: docker client to %s %s: %w", verb, c.def, err)
	}
	defer func() { _ = docker.Close() }()

	id := c.container.GetContainerID()
	if paused {
		_, err = docker.ContainerPause(ctx, id, client.ContainerPauseOptions{})
	} else {
		_, err = docker.ContainerUnpause(ctx, id, client.ContainerUnpauseOptions{})
	}
	if err != nil {
		return fmt.Errorf("runtime: %s %s: %w", verb, c.def, err)
	}
	return nil
}

// Exec runs a command inside the container and returns its combined output.
func (c *Container) Exec(ctx context.Context, cmd []string) (string, error) {
	if c == nil || c.container == nil {
		return "", fmt.Errorf("runtime: no container to exec in")
	}
	code, reader, err := c.container.Exec(ctx, cmd, tcexec.Multiplexed())
	out := ""
	var readErr error
	if reader != nil {
		out, readErr = readAllString(reader)
	}
	if err != nil {
		if readErr != nil {
			return out, errors.Join(fmt.Errorf("runtime: exec in %s: %w", c.def, err),
				fmt.Errorf("runtime: reading exec output: %w", readErr))
		}
		return out, fmt.Errorf("runtime: exec in %s: %w", c.def, err)
	}
	if readErr != nil {
		return out, fmt.Errorf("runtime: reading exec output: %w", readErr)
	}
	if code != 0 {
		return out, fmt.Errorf("runtime: exec in %s exited %d", c.def, code)
	}
	return out, nil
}

// Logs returns the container's log output, for diagnosing a boot or health failure.
func (c *Container) Logs(ctx context.Context) (string, error) {
	if c == nil || c.container == nil {
		return "", fmt.Errorf("runtime: no container to read logs from")
	}
	rc, err := c.container.Logs(ctx)
	if err != nil {
		return "", fmt.Errorf("runtime: reading logs for %s: %w", c.def, err)
	}
	defer func() { _ = rc.Close() }()
	return readLimitedString(rc, maxLogBytes)
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

func readAllString(r io.Reader) (string, error) { return readLimitedString(r, maxOutputBytes) }

func readLimitedString(r io.Reader, limit int64) (string, error) {
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, io.LimitReader(r, limit+1)); err != nil {
		return "", err
	}
	if int64(buf.Len()) > limit {
		return string(buf.Bytes()[:limit]), fmt.Errorf(
			"runtime: output exceeds the %d-byte limit", limit)
	}
	return buf.String(), nil
}

// absPath resolves a repo-relative path against the repository root. An already
// absolute path is returned untouched, so a caller that has resolved paths itself is
// not second-guessed.
func absPath(repoRoot, p string) string {
	return assets.Resolve(repoRoot, p)
}

// floatingImageRepository is testbench.imgTestbenchRepository, the one image this framework
// republishes under a moving :latest tag. Matched by full repository, not just the tag: an
// operator's env-var image override (shared.Image) is indistinguishable from the framework's
// own default once resolved, and could itself be a local build conventionally tagged :latest.
const floatingImageRepository = "ghcr.io/wso2/api-platform/testbench"

// isFloatingImageTag reports whether ref is the framework's own rolling testbench release.
func isFloatingImageTag(ref string) bool {
	tag := "latest" // Docker's implicit tag when a ref carries none
	repo := ref
	if idx := strings.LastIndex(ref, ":"); idx > strings.LastIndex(ref, "/") {
		repo, tag = ref[:idx], ref[idx+1:]
	}
	return repo == floatingImageRepository && tag == "latest"
}

// applyLimits caps the container's host resources.
func applyLimits(req *testcontainers.ContainerRequest, limits components.ResourceLimits) {
	if limits.CPUs <= 0 && limits.MemoryMB <= 0 {
		return
	}
	chainHostConfig(req, func(hc *container.HostConfig) {
		if limits.MemoryMB > 0 {
			hc.Memory = limits.MemoryMB * 1024 * 1024
		}
		if limits.CPUs > 0 {
			// Docker expresses a fractional CPU as a quota over a fixed period.
			const period = 100_000
			hc.CPUPeriod = period
			hc.CPUQuota = int64(limits.CPUs * period)
		}
	})
}

// chainHostConfig composes a host-config mutation with any existing mutation.
func chainHostConfig(req *testcontainers.ContainerRequest, add func(*container.HostConfig)) {
	prev := req.HostConfigModifier
	req.HostConfigModifier = func(hc *container.HostConfig) {
		if prev != nil {
			prev(hc)
		}
		add(hc)
	}
}

// Shared components are started once and attached to each block network as needed.
var (
	sharedMu   sync.Mutex
	sharedHome *Network
	sharedRun  = map[string]*Container{}
	sharedLogs = map[string]*logcapture.Writer{}
)

// homeNetwork returns the network used to start shared components.
func homeNetwork(ctx context.Context) (*Network, error) {
	if sharedHome != nil {
		return sharedHome, nil
	}
	nw, err := NewNetwork(ctx, "shared")
	if err != nil {
		return nil, fmt.Errorf("runtime: creating the shared home network: %w", err)
	}
	sharedHome = nw
	return sharedHome, nil
}

// LaunchShared starts a shared component once and returns the existing container thereafter.
func LaunchShared(
	ctx context.Context, def *components.Definition, opts Options,
) (*Container, error) {
	if def == nil {
		return nil, fmt.Errorf("runtime: definition is required")
	}

	sharedMu.Lock()
	defer sharedMu.Unlock()

	if c, ok := sharedRun[def.Name]; ok {
		return c, nil
	}

	home, err := homeNetwork(ctx)
	if err != nil {
		return nil, err
	}

	opts.Network = home
	opts.StableHostPorts = true
	// The caller's LogWriter belongs to whichever block happened to start this component
	// first, and is closed when that block ends - leaving the rest of the run's output
	// unrecorded. Write to the run-scoped sink instead, for the container's whole life.
	opts.LogWriter = sharedLogWriter(def.Name, opts.SharedLogs)
	c, err := Launch(ctx, def, opts)
	if err != nil {
		return c, err
	}

	sharedRun[def.Name] = c
	return c, nil
}

// sharedLogWriter returns the run-scoped writer for a shared component, opening it on first
// use. Callers hold sharedMu. A sink that cannot produce a file leaves the component
// uncaptured rather than failing the run: log capture is a diagnostic, not a prerequisite.
func sharedLogWriter(name string, sink *logcapture.Sink) *logcapture.Writer {
	if sink == nil {
		return nil
	}
	if w, ok := sharedLogs[name]; ok {
		return w
	}
	path, err := sink.SharedFileFor(name)
	if err != nil {
		slog.Warn("log capture disabled for shared component", "component", name, "error", err)
		return nil
	}
	w, err := logcapture.NewWriter(path)
	if err != nil {
		slog.Warn("log capture disabled for shared component", "component", name, "error", err)
		return nil
	}
	sharedLogs[name] = w
	return w
}

// CloseSharedLogs flushes and closes every shared component's log writer. Shared containers
// outlive all blocks and are reaped at process exit, so nothing else closes these files -
// the suite calls this once the run is over.
func CloseSharedLogs() {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	for name, w := range sharedLogs {
		w.Close()
		if dropped := w.Dropped(); dropped > 0 {
			slog.Warn("log capture dropped lines", "component", name, "dropped", dropped)
		}
		delete(sharedLogs, name)
	}
}

// networkAliases is the container's alias, then the definition's extra aliases. Topology
// loading refuses extra aliases on a replicated component, so they never reach one; a replica
// still gets only its own alias.
func networkAliases(def *components.Definition, alias string, replicas int) []string {
	if replicas > 1 {
		return []string{alias}
	}
	return append([]string{alias}, def.ExtraAliases...)
}

// AttachTo connects a shared container to a block network under its alias and the definition's
// extra aliases.
func (c *Container) AttachTo(ctx context.Context, nw *Network, alias string) error {
	if c == nil || c.container == nil {
		return fmt.Errorf("runtime: no container to attach")
	}
	if nw == nil || nw.inner == nil {
		return fmt.Errorf("runtime: no network to attach %s to", c.def)
	}

	provider, err := testcontainers.NewDockerProvider()
	if err != nil {
		return fmt.Errorf("runtime: docker provider for attaching %s: %w", c.def, err)
	}
	defer func() { _ = provider.Close() }()

	_, err = provider.Client().NetworkConnect(ctx, nw.inner.ID, client.NetworkConnectOptions{
		Container:      c.container.GetContainerID(),
		EndpointConfig: &dockernet.EndpointSettings{Aliases: networkAliases(c.def, alias, 1)},
	})
	if err != nil {
		return fmt.Errorf("runtime: attaching %s to network %q: %w", c.def, nw.Name(), err)
	}
	return nil
}

// DetachFrom disconnects a shared container from a block network.
func (c *Container) DetachFrom(ctx context.Context, nw *Network) error {
	if c == nil || c.container == nil || nw == nil || nw.inner == nil {
		return nil
	}

	provider, err := testcontainers.NewDockerProvider()
	if err != nil {
		return fmt.Errorf("runtime: docker provider for detaching %s: %w", c.def, err)
	}
	defer func() { _ = provider.Close() }()

	if _, err := provider.Client().NetworkDisconnect(ctx, nw.inner.ID, client.NetworkDisconnectOptions{
		Container: c.container.GetContainerID(),
	}); err != nil {
		return fmt.Errorf("runtime: detaching %s from network %q: %w", c.def, nw.Name(), err)
	}
	return nil
}
