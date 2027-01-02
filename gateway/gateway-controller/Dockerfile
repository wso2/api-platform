# Copyright (c) 2025-2027, Choreo Labs LLC. (https://choreolabs.com).
#
# Choreo Labs licenses this file to you under the Apache License,
# Version 2.0 (the "License"); you may not use this file except
# in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

# Stage 1: Build the Go application
# Using Debian-based image for better cross-compilation support
FROM --platform=$BUILDPLATFORM golang:1.26.11-bookworm AS builder
ARG TARGETARCH
ARG VERSION=0.0.1-SNAPSHOT
ARG GIT_COMMIT=unknown

# Coverage build argument - set to "true" for coverage-instrumented builds
ARG ENABLE_COVERAGE=false
ARG COVERAGE_PACKAGES=""

# Debug build argument - set to "true" for debug builds with dlv support (disables optimizations)
ARG ENABLE_DEBUG=false

# The build tree mirrors the repository layout so that every `replace` directive
# in go.mod resolves to a distinct path — `../../common` (root common) and
# `../common` (gateway/common) would otherwise collapse onto the same directory.
WORKDIR /gateway/gateway-controller

# Install build dependencies for SQLite (CGO) and cross-compilation toolchains
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && apt-get install -y --no-install-recommends \
    gcc \
    libc6-dev \
    libsqlite3-dev \
    && if [ "$TARGETARCH" = "amd64" ]; then \
        apt-get install -y --no-install-recommends gcc-x86-64-linux-gnu libc6-dev-amd64-cross; \
    elif [ "$TARGETARCH" = "arm64" ]; then \
        apt-get install -y --no-install-recommends gcc-aarch64-linux-gnu libc6-dev-arm64-cross; \
    fi

# Copy go mod files for dependencies (needed for go.mod replace directive)
# Copying only the mod files first ensures that the go mod download cache 
# is only invalidated when dependencies change, not when source code changes.
COPY --from=sdk-core go.mod /sdk/core/
COPY --from=common go.mod go.sum /common/
COPY --from=gateway-common go.mod /gateway/common/
COPY --from=httpkit go.mod go.sum /httpkit/

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY --from=sdk-core . /sdk/core
COPY --from=common . /common
COPY --from=gateway-common . /gateway/common
COPY --from=httpkit . /httpkit
COPY . ./

# Build with CGO (required for SQLite), set CC for cross-compilation, add -cover/-gcflags if enabled
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    if [ "$TARGETARCH" = "amd64" ]; then \
        export CC=x86_64-linux-gnu-gcc; \
    elif [ "$TARGETARCH" = "arm64" ]; then \
        export CC=aarch64-linux-gnu-gcc; \
    else \
        export CC=gcc; \
    fi && \
	if [ "$ENABLE_COVERAGE" = "true" ]; then \
		COVER_FLAG="-cover -covermode=atomic"; \
		if [ -n "$COVERAGE_PACKAGES" ]; then COVER_FLAG="$COVER_FLAG -coverpkg=$COVERAGE_PACKAGES"; fi; \
    else \
        COVER_FLAG=""; \
    fi && \
    export CGO_ENABLED=1 && \
    export GOOS=linux && \
    export GOARCH=${TARGETARCH} && \
    BUILD_DATE=$(date -u +%Y-%m-%dT%H:%M:%SZ) && \
    VERSION_PKG=github.com/wso2/api-platform/gateway/gateway-controller/pkg/version && \
    LDFLAGS="-X ${VERSION_PKG}.Version=${VERSION} -X ${VERSION_PKG}.FunctionalityType=regular -X ${VERSION_PKG}.GitCommit=${GIT_COMMIT} -X ${VERSION_PKG}.BuildDate=${BUILD_DATE}" && \
    if [ "$ENABLE_DEBUG" = "true" ]; then \
        go build $COVER_FLAG \
        -gcflags "all=-N -l" \
        -ldflags "$LDFLAGS" \
        -o controller ./cmd/controller; \
    else \
        go build $COVER_FLAG \
        -ldflags "$LDFLAGS" \
        -o controller ./cmd/controller; \
    fi

# Stage: debug (select with --target debug; NOT part of the default build)
# Full Go image needed to install dlv via go install; acceptable for dev-only use.
# Runs as root — dlv requires ptrace; container security settings handle isolation.
FROM golang:1.26.11-bookworm AS debug
WORKDIR /app

# Install dlv (Delve debugger)
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go install github.com/go-delve/delve/cmd/dlv@v1.26.0

# Copy debug-compiled binary and required runtime assets
COPY --from=builder /gateway/gateway-controller/controller .
COPY --from=build-manifest build-manifest.yaml /app/build-manifest.yaml
COPY --from=policies . /app/default-policies
COPY --from=target LICENSE /app/LICENSE
COPY lua /app/lua
COPY default-llm-provider-templates /app/default-llm-provider-templates

RUN mkdir -p /app/data /var/run/api-platform

EXPOSE 2345 9090 18000

# Run controller under dlv in headless mode, waiting for debugger attach on :2345
ENTRYPOINT ["/go/bin/dlv", "exec", "/app/controller", \
            "--listen=:2345", "--headless=true", \
            "--api-version=2", "--accept-multiclient", "--"]

# Stage 2: Runtime image (Ubuntu LTS for glibc compatibility and newer runtime packages)
FROM ubuntu:24.04 AS production

# Re-declare ARGs after FROM to use them in this stage
ARG VERSION=0.0.1-SNAPSHOT
ARG ENABLE_COVERAGE=false

RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    apt-get update && \
    apt-get upgrade -y && \
    apt-get install -y --no-install-recommends \
    ca-certificates \
    wget && \
    rm -rf /var/lib/apt/lists/*

WORKDIR /app
# Copy build manifest
COPY --from=build-manifest build-manifest.yaml /app/build-manifest.yaml

COPY --from=builder /gateway/gateway-controller/controller .
COPY --from=policies . /app/default-policies
COPY --from=target LICENSE /app/LICENSE
COPY lua /app/lua
COPY default-llm-provider-templates /app/default-llm-provider-templates

RUN mkdir -p /app/data /var/run/api-platform && \
    if [ "$ENABLE_COVERAGE" = "true" ]; then mkdir -p /coverage; fi

# Writable paths are owned by the root group with group perms matching the owner,
# so OpenShift's arbitrary UID (always in GID 0) can write to them.
RUN groupadd -r -g 10001 wso2 && \
    useradd -r -u 10001 -g wso2 -s /usr/sbin/nologin -c "WSO2 Application User" wso2 && \
    chown -R wso2:0 /app/data /var/run/api-platform && \
    chmod -R 775 /app/data /var/run/api-platform && \
    if [ "$ENABLE_COVERAGE" = "true" ]; then \
        chown -R wso2:0 /coverage && \
        chmod -R 775 /coverage; \
    fi

# Set GOCOVERDIR for coverage data collection (only effective when binary is built with -cover)
ENV GOCOVERDIR=/coverage

USER wso2

EXPOSE 9090 18000

# Metadata labels
LABEL org.opencontainers.image.title="API Platform Gateway Controller"
LABEL org.opencontainers.image.description="API Platform Gateway Controller with xDS control plane"
LABEL org.opencontainers.image.vendor="WSO2"
LABEL org.opencontainers.image.version="${VERSION}"

ENTRYPOINT ["/app/controller"]
