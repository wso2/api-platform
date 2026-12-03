#!/bin/sh

# --------------------------------------------------------------------
# Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
#
# WSO2 LLC. licenses this file to you under the Apache License,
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
# --------------------------------------------------------------------

# Kept for image builds outside this repository that copy the portal source and
# still start /app/docker-entrypoint.sh. The Dockerfile here does not use it: its
# image starts `node src/server.js` directly, and this file is not in the binary zip.
#
# It starts the portal the same way. The base config is APIP_AP_CONFIG_PATH,
# /app/configs/config.toml when unset; extra `--config <path>` arguments passed to
# the container are layered on top of it. The app itself checks the TLS
# certificate before it opens the database.

set -e

export APIP_AP_CONFIG_PATH="${APIP_AP_CONFIG_PATH:-/app/configs/config.toml}"

exec node src/server.js "$@"
