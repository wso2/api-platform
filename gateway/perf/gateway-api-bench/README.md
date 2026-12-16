# Gateway API throughput: WSO2 API Platform Gateway

Scripts that run the WSO2 API Platform Gateway as a Gateway API implementation on a
single-node cluster (kind on a laptop, or k3s on a cloud VM) and measure its maximum
throughput, latency and CPU. The method follows the
[traffic test](https://github.com/howardjohn/gateway-api-bench/blob/main/README.md#traffic-test)
of [gateway-api-bench](https://github.com/howardjohn/gateway-api-bench) (the same backend,
Gateway API resources and load generator), with CPU pinning, repeated runs and per-process
CPU accounting added. Everything here is written for this repository;
gateway-api-bench itself is not copied (it has no license file).

To run it on a cloud VM in six steps, see [QUICKSTART.md](QUICKSTART.md).

To run the same test without Kubernetes, with the gateway in Docker containers on the VM and
the two routes deployed as APIs through the gateway controller's REST API, see
[QUICKSTART-docker.md](QUICKSTART-docker.md). Only the deployment differs; the load, steps,
CPU measurements and result files are the same (see [Docker approach](#docker-approach)).

## Layout

| Path | Purpose |
|---|---|
| `install/kind-cluster.sh` | Single-node kind cluster with MetalLB, so the Gateway gets an address the load generator reaches directly. `CPU_MANAGER=static` for CPU pinning; `--delete` removes it. |
| `install/k3s-node.sh` | Turns one cloud VM into the single-node cluster: k3s with the static CPU manager, without Traefik, ServiceLB and k3s's bundled Gateway API CRDs. |
| `install/install.sh` | Gateway API CRDs (experimental channel), metrics-server, and the WSO2 gateway with its Gateway. |
| `install/gateways.yaml` | The `wso2` Gateway: plain HTTP on port 80, routes from every namespace. |
| `install/wso2.sh` | cert-manager, the gateway operator and the `wso2-api-platform` GatewayClass. Released images by default; every image, chart and value can be overridden. |
| `install/wso2-local-build.sh` | Builds gateway-controller, gateway-runtime and the operator from an api-platform checkout, loads them into kind, and serves the gateway chart from a local OCI registry. |
| `install/publish-images.sh` | Builds the WSO2 images for linux/amd64 and linux/arm64 and the two charts, and pushes them to a public registry a cloud node can pull from. |
| `install/pin.sh` | Gives the gateway runtime whole CPUs (requests equal to limits) and sets its Service type. |
| `install/loadgen.sh` | fortio as a pod with whole CPUs, and a DaemonSet that reads pod CPU from each node's cgroups, for `LOADGEN=pod`. |
| `install/values/` | Gateway chart values the tests apply (access logs off). |
| `lib.sh` | The Gateway under test (`GATEWAYS`), where the load generator runs (`LOADGEN`), and helpers for a Gateway's address and a status check. |
| `tests/setup-routes.sh` | The backend, and two HTTPRoutes per Gateway: `/` with no filters, `/headers` with a `RequestHeaderModifier`. |
| `tests/throughput.sh` | fortio at fixed connection counts, with a warm-up, repeated runs and CPU accounting. |
| `tests/run-matrix.sh` | Reinstalls the WSO2 gateway with the tests' settings and runs `throughput.sh`, optionally once per CPU size (`CPUS`). |
| `tests/summarize.py` | Medians across runs into `summary.csv` and a Markdown table. |
| `tests/plot.py` | Throughput against connections for every CPU size, as `throughput.svg`. |
| `docker/compose.yaml` | The Docker approach: gateway-controller, gateway-runtime, the backend, fortio and a cgroup reader, each on its own CPU set. |
| `docker/config.toml` | Gateway configuration for the Docker approach: analytics off, access logs set from `WSO2_ACCESS_LOGS`. |
| `docker/apis/` | The two test routes as RestApi definitions: `root.yaml` (`GET /`, no policy) and `headers.yaml` (`GET /headers`, `set-headers`). |
| `docker/env.sh` | Images, CPU placement (whole physical cores per container) and helpers for the Docker approach. |
| `docker/up.sh` | Generates the credential, certificate and key, starts the containers and deploys the two APIs through the REST API. |
| `docker/run.sh` | The throughput test for the Docker approach, once per CPU size (`CPUS`), with the same steps and result files as `tests/throughput.sh`. |
| `docker/down.sh` | Removes the Docker approach's containers and data volume. |
| `results/<date>/` | Raw results: fortio JSON and CPU samples per run, `env.txt`, `summary.csv`. |

## Why two routes

`/` has no filters. A route without policies skips the policy engine, so this measures the
gateway's Envoy routing alone. `/headers` sets one request header with a
`RequestHeaderModifier` filter, which the WSO2 gateway maps to its `set-headers` policy. That
policy runs in the policy engine over ext_proc: the cost every route with a policy pays, and
most API-management traffic has policies.

## Method

- **Load:** `fortio/fortio:1.77.0` with no rate limit (`-qps 0`). With `LOADGEN=docker` (the
  default) it runs in a container on the Docker host network and calls the Gateway's MetalLB
  address; with `LOADGEN=pod` it runs as a pod and calls the Gateway's Service by its cluster
  DNS name.
- **Pinned:** with `CPUS` set, the gateway runtime gets that many whole CPUs. On a node whose
  kubelet runs the static CPU manager, the gateway, fortio and the backend each get cores of
  their own, so the load generator and backend sharing the node cannot take CPU from the
  gateway. The runtime sizes Envoy's workers from its CPU limit.
- **Access logs off:** the gateway writes a JSON access log line per request by default. The
  tests turn it off (`WSO2_ACCESS_LOGS=off`), so the numbers measure request handling alone;
  `WSO2_ACCESS_LOGS=on` measures the default.
- **Steps:** at each connection count, a warm-up, then `RUNS` timed runs (default 3 x 30 s).
  The summary gives the median run, and the min-max across runs.
- **CPU by pod:** each pod's cgroup `cpu.stat`, read on its node before and after every run
  (on the kind node with `docker exec`, or with `CPU_READER=daemonset` in the node's
  `cgroup-reader` pod). Exact on short runs, unlike `kubectl top`.
- **CPU by process:** Envoy and the policy engine share the gateway-runtime container, so
  the CPU ticks of each process are also read from `/proc` before and after each run.
- **Record:** `env.txt` in each results directory holds the image digests, node size and
  settings of the run.

Absolute numbers depend on the host: compare results from the same machine. Without pinning,
the load generator and the gateway compete for the same CPUs and the numbers are noisy. With
pinning they do not, but traffic still never leaves the node (no NIC in the path), and the
pods share the CPU's caches and memory bandwidth; a result published from this setup should
say so. A cloud vCPU is usually one hyperthread, about half a physical core, so the gateway
needs roughly twice as many cloud vCPUs as laptop cores for the same throughput.

### Docker approach

[QUICKSTART-docker.md](QUICKSTART-docker.md) runs the same method without Kubernetes:

- **Gateway:** `docker/up.sh` starts gateway-controller and gateway-runtime with Docker
  Compose, then deploys `docker/apis/root.yaml` and `docker/apis/headers.yaml` with
  `POST /api/management/v1/rest-apis`. These are the same two routes: `/` has no policy and
  skips the policy engine, and `/headers` runs `set-headers` in the policy engine.
- **Pinned:** each container gets a CPU set and a CPU limit of the same size, in whole
  physical cores, in place of the kubelet's static CPU manager. `docker/run.sh` restarts the
  gateway-runtime container for each size in `CPUS`.
- **Load and CPU:** fortio runs in its own container and calls the gateway inside the Compose
  network. CPU by container comes from each container's cgroup `cpu.stat`, and CPU by
  process from `/proc` in the gateway-runtime container, as above.
- **Record:** `env.txt` says `deployment: docker compose` and lists each container's image
  digest and CPU set.

## Running

Requirements: Docker, kind, kubectl, helm, jq, python3. The commands run from this directory.

Released images:

```sh
./install/kind-cluster.sh
./install/install.sh
./tests/setup-routes.sh
LABEL=baseline PATHS="/ /headers" ./tests/throughput.sh
python3 -I tests/summarize.py results/$(date +%Y-%m-%d)
```

A local build of this checkout instead of released images:

```sh
TAG=dev ./install/wso2-local-build.sh   # prints the environment for install/wso2.sh
# export the printed variables, then:
./install/install.sh
./tests/setup-routes.sh
DURATION=20s ./tests/run-matrix.sh      # reinstalls the gateway with the tests' settings, then runs
```

The runtime build rewrites `gateway/build-manifest.yaml` in the checkout it builds; do not
commit that change.

## Running on a cloud node

One VM runs everything, with the gateway, fortio and the backend pinned to their own cores.
[QUICKSTART.md](QUICKSTART.md) has the same steps in short.

**Machine.** One compute-optimized VM: 64 vCPU recommended, 48 at least, for example AWS
`c7i.16xlarge` or Azure `Standard_F64s_v2` (`c7i.12xlarge` / `Standard_F48s_v2` at 48). Ubuntu
24.04, 100 GB disk, outbound internet to pull images, SSH in; no other inbound ports. The
images are multi-arch, so an arm64 VM (AWS Graviton, Azure Cobalt) works too. Stop or delete
it between test sessions.

At 64 vCPU, with four kept for the system: the gateway is tested at 4, 8 and 16 vCPU, fortio
gets 24 and the backend 12.

**Images.** Two builds of the WSO2 gateway from `main` are public on Docker Hub for
linux/amd64 and linux/arm64: tag `main-363d301` (commit `363d30113`, the latest) and tag
`main-27d1192` (commit `27d1192b7`, which the published results below use). The images are
`docker.io/sampathrajapakse/apip-perf-gateway-runtime`, `apip-perf-gateway-controller` and
`apip-perf-gateway-operator`, with the charts at
`oci://registry-1.docker.io/sampathrajapakse/gateway` and `.../gateway-operator`, version
`0.0.0-<tag>`. To use them, set `<user>` below to `sampathrajapakse` and skip to the VM.

To build and publish another commit, from a checkout that has this kit, with Docker
(buildx), make, git and helm. Building the architecture your machine is not needs QEMU:
Docker Desktop and Rancher Desktop include it; on Linux run
`docker run --privileged --rm tonistiigi/binfmt --install all`, or build one architecture with
`PLATFORMS=linux/amd64`.

```sh
K=gateway/perf/gateway-api-bench
TAG=main-$(git rev-parse --short=7 HEAD)
TAG=$TAG $K/install/publish-images.sh build
docker login && helm registry login registry-1.docker.io
REGISTRY=docker.io/<user> TAG=$TAG $K/install/publish-images.sh push
```

The script refuses WSO2's own registries and `wso2` namespaces: these are test builds, not
releases. A new Docker Hub repository is public by default; check that each one is before the
run.

**On the VM**, as a user with sudo: install helm, jq and python3 (k3s brings kubectl), clone
`https://github.com/wso2/api-platform` (until #4687 merges, the kit is on that pull request:
`git fetch origin pull/4687/head && git checkout FETCH_HEAD`), and run from this directory:

```sh
sudo ./install/k3s-node.sh                             # k3s, static CPU manager, CPUs 0-3 reserved
mkdir -p ~/.kube && sudo cat /etc/rancher/k3s/k3s.yaml > ~/.kube/config && chmod 600 ~/.kube/config
export KUBECONFIG=$HOME/.kube/config

export LOADGEN=pod CPU_READER=daemonset GATEWAY_SERVICE_TYPE=ClusterIP
export WSO2_GW_REGISTRY=docker.io/<user> WSO2_GW_IMAGE_PREFIX=apip-perf-
export WSO2_OPERATOR_CHART=oci://registry-1.docker.io/<user>/gateway-operator WSO2_OPERATOR_VERSION=0.0.0-main-363d301
export WSO2_OPERATOR_IMAGE=docker.io/<user>/apip-perf-gateway-operator:main-363d301
export WSO2_GW_CHART=oci://registry-1.docker.io/<user>/gateway
export WSO2_GW_TAG=main-363d301 WSO2_GW_CHART_VERSION=0.0.0-main-363d301

./install/install.sh
LOADGEN_CPUS=24 ./install/loadgen.sh
BACKEND_CPUS=12 ./tests/setup-routes.sh
CPUS="4 8 16" DURATION=20s ./tests/run-matrix.sh
```

Each CPU size takes about 10 minutes with `DURATION=20s` (two paths, four connection counts,
three runs each), so the three sizes take about half an hour. Results land in
`results/<date>/cpu<N>/`, with `summary.csv` per size; copy them back and commit them. If
Docker Hub's anonymous pull limit stops an image pull, add credentials for `docker.io` in
`/etc/rancher/k3s/registries.yaml` and restart k3s.

The same pinned layout runs locally: `CPU_MANAGER=static ./install/kind-cluster.sh`, then the
commands above with smaller sizes (for example `LOADGEN_CPUS=4`, `BACKEND_CPUS=2`, `CPUS=2`).

## Results

Measured on 15 Dec 2026 on one AWS `c7i.16xlarge` (64 vCPU Intel Xeon Platinum 8488C,
Ubuntu 24.04, k3s v1.37.3), with the gateway runtime pinned to 4, 8 and 16 vCPU, fortio to 24
and the backend to 12. The WSO2 API Platform Gateway was built from `main` at `27d1192b7`,
with access logs off. 3 runs of 20 s at each point; every request returned 200.

![WSO2 API Platform Gateway throughput by connection count](results/2026-12-15/throughput.svg)

Highest median requests per second across the connection counts, with p99 latency at that
point:

| vCPU | `/`, without the policy engine | `/headers`, with the policy engine |
|---|---|---|
| 4 | 56,458 (p99 6.8 ms) | 10,772 (p99 40.2 ms) |
| 8 | 109,245 (p99 7.0 ms) | 20,405 (p99 45.8 ms) |
| 16 | 203,274 (p99 4.0 ms) | 35,498 (p99 33.0 ms) |

- **Throughput scales with vCPUs.** From 4 to 16 vCPU the highest rate grew 3.6x on `/` and
  3.3x on `/headers`. Past 256 connections, more connections add little.
- **`/`: Envoy alone.** The route skips the policy engine, which used no CPU; at 16 vCPU and
  512 connections Envoy used 15.5 cores.
- **`/headers`: a round trip to the policy engine per request.** At 16 vCPU and 512
  connections the policy engine used 5.5 cores and Envoy 8.1.
- **Access logs:** in a separate run on the same machine the same day, with the gateway's
  default access log on, the highest rates at 16 vCPU were 180,110 on `/` and 33,487 on
  `/headers`.

`results/2026-12-15/cpu<N>/summary.csv` has every point, with min-max across runs, p50, p90
and p99, and CPU by pod and by process; `env.txt` records the image digests and settings. To
redraw the chart: `python3 -I tests/plot.py results/2026-12-15`.

## Coverage compared with gateway-api-bench

gateway-api-bench tests far more than traffic. This kit covers its traffic test only:

| gateway-api-bench test | What it checks | In this kit |
|---|---|---|
| Feature coverage | Gateway API conformance: which optional features are implemented | No |
| Architecture | Control and data plane split, a deployment per Gateway, isolation between Gateways | No |
| Route scale | Control and data plane CPU and memory with 100 and 5,000 routes, during changes and after cleanup | No |
| ListenerSet scale | 2,500 ListenerSets and 40,000 routes | No |
| Route propagation | Time for a new route to serve, one at a time and in a burst of 3,000 | No |
| Route modification | Non-200 responses while a route is edited | No |
| Deployment changes | Non-200 responses during a backend or gateway rollout | No |
| Invalid configuration | Whether one invalid route blocks later valid ones | No |
| Attached routes | How the Gateway's attached route count is updated | No |
| Traffic | Throughput at several connection counts | Yes, with CPU pinning, repeated runs and a route with a policy |

To run gateway-api-bench's own tests against the WSO2 gateway, install it with
`install/wso2.sh`, apply the Gateway in `install/gateways.yaml`, and set that repository's
`GATEWAYS` to `wso2/wso2`.
