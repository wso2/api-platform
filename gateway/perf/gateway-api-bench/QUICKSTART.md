# Quick start: benchmark the WSO2 API Platform Gateway

Six steps to measure the WSO2 API Platform Gateway, built from `main`, on one cloud VM with
the traffic test from gateway-api-bench. The gateway, the load generator and the backend each
get dedicated cores, and the gateway is tested at 4, 8 and 16 vCPU. [README.md](README.md) explains the method and every setting.

**You need:** one VM with 64 vCPU and Ubuntu 24.04 (AWS `c7i.16xlarge` or Azure
`Standard_F64s_v2`), 100 GB disk, SSH with sudo and outbound internet access. To build your
own images you also need a machine with Docker, make, git and helm, and a Docker Hub account.

Until [#4687](https://github.com/wso2/api-platform/pull/4687) is merged, this kit is not on
`main`. After each `git clone` below, get it with
`git fetch origin pull/4687/head && git checkout FETCH_HEAD`.

## 1. Prepare the VM

```sh
sudo snap install helm --classic
git clone https://github.com/wso2/api-platform.git
cd api-platform/gateway/perf/gateway-api-bench
sudo ./install/k3s-node.sh
mkdir -p ~/.kube && sudo cat /etc/rancher/k3s/k3s.yaml > ~/.kube/config && chmod 600 ~/.kube/config
echo 'export KUBECONFIG=$HOME/.kube/config' >> ~/.bashrc && export KUBECONFIG=$HOME/.kube/config
kubectl get nodes
```

`k3s-node.sh` installs single-node Kubernetes with the static CPU manager and keeps CPUs 0-3
for the system. The `KUBECONFIG` line matters: without it, k3s's `kubectl` reads a file only
root can read. The node should show `Ready`. Run every later step on the VM from this
directory.

## 2. Choose the images

**Option A: the published images** of `main` at commit `363d30113` (public, amd64 and
arm64). On the VM:

```sh
cat > wso2.env <<'EOF'
export WSO2_GW_REGISTRY=docker.io/sampathrajapakse WSO2_GW_IMAGE_PREFIX=apip-perf-
export WSO2_GW_TAG=main-363d301 WSO2_GW_CHART_VERSION=0.0.0-main-363d301
export WSO2_GW_CHART=oci://registry-1.docker.io/sampathrajapakse/gateway
export WSO2_OPERATOR_CHART=oci://registry-1.docker.io/sampathrajapakse/gateway-operator
export WSO2_OPERATOR_VERSION=0.0.0-main-363d301
export WSO2_OPERATOR_IMAGE=docker.io/sampathrajapakse/apip-perf-gateway-operator:main-363d301
EOF
```

**Option B: build the latest `main` yourself.** On the build machine, from the root of an
api-platform checkout that has this kit:

```sh
git fetch https://github.com/wso2/api-platform.git main
git worktree add --detach ../apip-main FETCH_HEAD
TAG=main-$(git -C ../apip-main rev-parse --short=7 HEAD)
K=gateway/perf/gateway-api-bench
docker login && helm registry login registry-1.docker.io
API_PLATFORM_DIR=../apip-main TAG=$TAG $K/install/publish-images.sh build
REGISTRY=docker.io/<your-user> API_PLATFORM_DIR=../apip-main TAG=$TAG \
  $K/install/publish-images.sh push | tee push.log
grep '^export' push.log > wso2.env
```

The build takes 15 to 30 minutes. Check on Docker Hub that the new repositories are public,
then copy `wso2.env` into the kit directory on the VM.

## 3. Load the settings

```sh
source wso2.env
export LOADGEN=pod CPU_READER=daemonset GATEWAY_SERVICE_TYPE=ClusterIP
```

Repeat this in every new shell.

## 4. Install the gateway, load generator and backend

```sh
./install/install.sh
LOADGEN_CPUS=24 ./install/loadgen.sh
BACKEND_CPUS=12 ./tests/setup-routes.sh
```

The last command prints `200` for `/` and `/headers`. Anything else means the gateway is not
serving yet; run it again after a minute.

## 5. Run the benchmark

Run it in `tmux`, so it keeps going if SSH drops (`tmux attach -t bench` to come back):

```sh
tmux new -s bench
source wso2.env && export LOADGEN=pod CPU_READER=daemonset GATEWAY_SERVICE_TYPE=ClusterIP
CPUS="4 8 16" DURATION=20s ./tests/run-matrix.sh 2>&1 | tee run.log
```

The gateway runs with its Envoy access logs off, so the numbers measure request handling
alone. Add `WSO2_ACCESS_LOGS=on` to measure it with its default access log.

Each size takes about 10 minutes, so about half an hour for all three. After each size, the
log shows a results table with requests per second, latency and CPU for each route and
connection count.

## 6. Collect the results and stop the VM

```sh
ls results/                                          # one folder per run date
python3 -I tests/summarize.py results/<date>/cpu16    # the table again, for one size
```

Copy `results/<date>/` to your machine (`scp -r`). Each size's `wso2` folder has the raw
fortio output, the CPU samples and `env.txt` with the image digests and node size. To draw
the chart: `python3 -I tests/plot.py results/<date>`. Stop or delete
the VM when you are done.

## If something goes wrong

| Symptom | Fix |
|---|---|
| The build fails at `apt-get update` with `Mirror sync in progress?` | The Ubuntu package mirror was updating while the image was built. Wait a few minutes, then run the `build` command again. |
| An image pull fails with `toomanyrequests` | Docker Hub limits anonymous pulls. Add your Docker Hub login to `/etc/rancher/k3s/registries.yaml` and run `sudo systemctl restart k3s`. |
| A pod stays `Pending` with `Insufficient cpu` | The sizes add up to more than the node has. Lower `LOADGEN_CPUS`, `BACKEND_CPUS` or the largest value in `CPUS`. |
| The run stops while the gateway is reinstalled | Check `kubectl get pods -n wso2` and `kubectl get gateway -n wso2`, then run `./tests/run-matrix.sh` again: it rolls back a gateway release left mid-upgrade. |
| You want to try it on a laptop first | `CPU_MANAGER=static ./install/kind-cluster.sh`, then steps 2 to 5 with `LOADGEN_CPUS=4`, `BACKEND_CPUS=2` and `CPUS=2`. |
