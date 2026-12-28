# Quick start (Docker): benchmark the WSO2 API Platform Gateway without Kubernetes

An alternative to [QUICKSTART.md](QUICKSTART.md). The test is the same: the traffic test from
gateway-api-bench, on one VM, with the gateway at 4, 8 and 16 vCPU. Only the deployment
differs. Here the gateway runs as two Docker containers started by Docker Compose, with no
Kubernetes and no gateway operator, and the two test routes are two APIs deployed through
the gateway controller's REST API.

| | Kubernetes approach ([QUICKSTART.md](QUICKSTART.md)) | Docker approach (this page) |
|---|---|---|
| Gateway | Gateway operator and Helm chart, from a `Gateway` resource | `gateway-controller` and `gateway-runtime` containers ([docker/compose.yaml](docker/compose.yaml)) |
| Route `/`, no policy | HTTPRoute with no filters | RestApi [docker/apis/root.yaml](docker/apis/root.yaml): `GET /` |
| Route `/headers`, one policy | HTTPRoute with a `RequestHeaderModifier`, which the gateway runs as its `set-headers` policy | RestApi [docker/apis/headers.yaml](docker/apis/headers.yaml): `GET /headers` with the `set-headers` policy (`x-bench: 1`) |
| CPU pinning | kubelet static CPU manager | a CPU set and CPU limit per container, in whole physical cores |
| Load generator and backend | fortio and `hyper-server` pods | the same images as containers |

The connection counts, warm-up, repeated runs, CPU measurements and result files are the
same in both approaches, so `tests/summarize.py` and `tests/plot.py` work for either.

**You need:** one VM with 64 vCPU and Ubuntu 24.04 (AWS `c7i.16xlarge` or Azure
`Standard_F64s_v2`), 100 GB disk, SSH with sudo and outbound internet access.

Until [#4687](https://github.com/wso2/api-platform/pull/4687) is merged, this kit is not on
`main`. After `git clone` below, get it with
`git fetch origin pull/4687/head && git checkout FETCH_HEAD`.

## 1. Prepare the VM

```sh
curl -fsSL https://get.docker.com | sudo sh
sudo usermod -aG docker $USER
```

Log out and back in, so your user can run `docker`. Then:

```sh
docker compose version        # must be 2.30 or later
git clone https://github.com/wso2/api-platform.git
cd api-platform/gateway/perf/gateway-api-bench
```

The script installs Docker Engine and Docker Compose from Docker's repository. Ubuntu's own
`docker-compose-v2` package is too old for the Compose file. Run every later step on the VM
from this directory.

## 2. Choose the images

**Option A: the published images** of `main` at commit `363d30113` (public, amd64 and
arm64):

```sh
cat > wso2.env <<'EOF'
export WSO2_GW_REGISTRY=docker.io/sampathrajapakse WSO2_GW_IMAGE_PREFIX=apip-perf-
export WSO2_GW_TAG=main-363d301
EOF
```

**Option B: build the latest `main` yourself**, exactly as in step 2, Option B of
[QUICKSTART.md](QUICKSTART.md), and copy the resulting `wso2.env` here. Only its
`WSO2_GW_REGISTRY`, `WSO2_GW_IMAGE_PREFIX` and `WSO2_GW_TAG` lines are used.

## 3. Load the settings

```sh
source wso2.env
```

Repeat this in every new shell.

## 4. Start the gateway and deploy the two APIs

```sh
./docker/up.sh
```

`up.sh` does the following:

1. Generates the controller's admin credential, the HTTPS listener certificate and the
   at-rest encryption key in `docker/.state/`, as the gateway's `scripts/setup.sh` does.
   Only you can read the folder. The password is in `docker/.state/admin-password`.
2. Writes the gateway configuration from [docker/config.toml](docker/config.toml), with
   Envoy access logs off. Analytics is off, as in the Kubernetes approach.
3. Starts the containers on their CPU sets.
4. Deploys both APIs with `POST /api/management/v1/rest-apis`.
5. Waits until both routes answer.

It ends with:

```text
>> API gwbench-headers: HTTP 201
>> API gwbench-root: HTTP 201
>> waiting for both routes through the gateway
   /: 200
   /headers: 200
>> ready: gateway-runtime has 4 CPUs (...), access logs off
```

To check by hand: `curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8080/headers`.

On a 64 vCPU machine the CPUs are split as follows. CPUs are handed out by whole physical
core, so no two containers share a core.

| Container | vCPUs | Setting |
|---|---|---|
| OS and Docker | 4 | `RESERVED_CPUS` |
| gateway-controller | 2 | `CONTROLLER_CPUS` |
| fortio | 24 | `LOADGEN_CPUS` |
| backend | 12 | `BACKEND_CPUS` |
| gateway-runtime | 4, 8 or 16 | `CPUS` in step 5 |

## 5. Run the benchmark

Run it in `tmux`, so it keeps going if SSH drops (`tmux attach -t bench` to come back):

```sh
tmux new -s bench
source wso2.env
CPUS="4 8 16" DURATION=20s ./docker/run.sh 2>&1 | tee run.log
```

For each size, `run.sh` restarts the gateway-runtime container with that many CPUs. Its
Envoy workers and policy engine size themselves from the CPU limit. The script then runs the
test on `/` and `/headers` at 16, 64, 256 and 512 connections, with a warm-up and 3 timed
runs each.

Each size takes about 10 minutes, so about half an hour for all three. After each size, the
log shows a results table with requests per second, latency and CPU for each route and
connection count.

To measure the gateway with its default access log, start it with
`WSO2_ACCESS_LOGS=on ./docker/up.sh`, then run step 5 again.

## 6. Collect the results and clean up

```sh
ls results/                                          # one folder per run date
python3 -I tests/summarize.py results/<date>/cpu16    # the table again, for one size
python3 -I tests/plot.py results/<date>               # the chart, results/<date>/throughput.svg
./docker/down.sh                                     # remove the containers
```

Copy `results/<date>/` to your machine (`scp -r`). Each size's `wso2` folder has the raw
fortio output, the CPU readings, and `env.txt`. `env.txt` records the deployment, the image
digests and each container's CPU set. Stop or delete the VM when you are done.

## If something goes wrong

| Symptom | Fix |
|---|---|
| `needs N CPUs ..., the host has M` | The sizes add up to more than the machine has. Lower `LOADGEN_CPUS`, `BACKEND_CPUS` or the largest value in `CPUS`. |
| `needs Docker Compose 2.30 or later` | Install Docker from Docker's repository (step 1), not Ubuntu's `docker.io` package. |
| An image pull fails with `toomanyrequests` | Docker Hub limits anonymous pulls. Run `docker login`, then step 4 again. |
| `port is already allocated` | Port 9090 or 8080 is in use on the host. Set `CONTROLLER_PORT` or `GATEWAY_HTTP_PORT` to free ports, then run step 4 again. |
| An API fails to deploy | `docker/.state/deploy.out` holds the controller's response. Run `./docker/down.sh`, then step 4 again. |
| You want to try it on a laptop first | Docker with at least 12 CPUs: `export RESERVED_CPUS=2 CONTROLLER_CPUS=1 LOADGEN_CPUS=4 BACKEND_CPUS=2`, then `./docker/up.sh 2` and `CPUS=2 ./docker/run.sh`. |
