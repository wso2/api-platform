#!/bin/bash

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

# Unit tests for detect_mem_limit_bytes and configure_go_gc in docker-entrypoint.sh.
#
#   bash tests/gc-tuning-test.sh

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENTRYPOINT="${SCRIPT_DIR}/../docker-entrypoint.sh"

bash -n "${ENTRYPOINT}"

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT

# Extract the real function definitions directly from docker-entrypoint.sh so
# the tests exercise production code without duplicating logic.
FUNCS_FILE="${WORK_DIR}/gc_funcs.sh"
sed -n '/^detect_mem_limit_bytes() {/,/^}/p; /^configure_go_gc() {/,/^}/p' "${ENTRYPOINT}" > "${FUNCS_FILE}"
# shellcheck source=/dev/null
source "${FUNCS_FILE}"

# Host MemTotal fixture: 16 GiB (16777216 kB)
MEMINFO="${WORK_DIR}/meminfo"
printf 'MemTotal:       16777216 kB\n' > "${MEMINFO}"

FAIL=0
PASS=0

run_case() {
    local name="$1"
    local v2_content="$2"
    local v1_content="$3"
    local init_memlimit="$4"
    local init_gogc="$5"
    local exp_memlimit="$6"
    local exp_gogc="$7"

    local v2_file="${WORK_DIR}/v2_memory_max"
    local v1_file="${WORK_DIR}/v1_memory_limit"
    rm -f "${v2_file}" "${v1_file}"
    if [ "${v2_content}" != "__MISSING__" ]; then
        printf '%s\n' "${v2_content}" > "${v2_file}"
    fi
    if [ "${v1_content}" != "__MISSING__" ]; then
        printf '%s\n' "${v1_content}" > "${v1_file}"
    fi

    local result
    result=$(
        CGROUP_MEMORY_MAX_PATH="${v2_file}" \
        CGROUP_V1_MEMORY_LIMIT_PATH="${v1_file}" \
        PROC_MEMINFO_PATH="${MEMINFO}" \
        bash -c '
            source "$1"
            unset GOMEMLIMIT GOGC
            if [ "$2" != "__UNSET__" ]; then export GOMEMLIMIT="$2"; fi
            if [ "$3" != "__UNSET__" ]; then export GOGC="$3"; fi
            configure_go_gc
            printf "%s|%s\n" "${GOMEMLIMIT-__UNSET__}" "${GOGC-__UNSET__}"
        ' _ "${FUNCS_FILE}" "${init_memlimit}" "${init_gogc}"
    )

    local got_memlimit="${result%%|*}"
    local got_gogc="${result#*|}"
    if [ "${got_memlimit}" = "${exp_memlimit}" ] && [ "${got_gogc}" = "${exp_gogc}" ]; then
        echo "PASS: ${name} -> GOMEMLIMIT=${got_memlimit} GOGC=${got_gogc}"
        PASS=$((PASS + 1))
    else
        echo "FAIL: ${name} -> got GOMEMLIMIT=${got_memlimit} GOGC=${got_gogc}, expected GOMEMLIMIT=${exp_memlimit} GOGC=${exp_gogc}" >&2
        FAIL=$((FAIL + 1))
    fi
}

# 1. cgroup v2 2 GiB -> 1024MiB / 400
run_case "cgroup v2 2GiB" "2147483648" "__MISSING__" "__UNSET__" "__UNSET__" "1024MiB" "400"
# 2. cgroup v2 4 GiB -> 2048MiB / 400
run_case "cgroup v2 4GiB" "4294967296" "__MISSING__" "__UNSET__" "__UNSET__" "2048MiB" "400"
# 3. cgroup v2 512 MiB (floor) -> 256MiB / 400
run_case "cgroup v2 512MiB" "536870912" "__MISSING__" "__UNSET__" "__UNSET__" "256MiB" "400"
# 4. cgroup v2 256 MiB (below 512 MiB floor) -> both unset
run_case "cgroup v2 256MiB below floor" "268435456" "__MISSING__" "__UNSET__" "__UNSET__" "__UNSET__" "__UNSET__"
# 5. cgroup v2 max (unlimited) -> both unset
run_case "cgroup v2 max" "max" "__MISSING__" "__UNSET__" "__UNSET__" "__UNSET__" "__UNSET__"
# 6a. cgroup v1 unlimited sentinel -> both unset
run_case "cgroup v1 unlimited sentinel" "__MISSING__" "9223372036854771712" "__UNSET__" "__UNSET__" "__UNSET__" "__UNSET__"
# 6b. cgroup v1 >= host MemTotal (16 GiB) -> both unset
run_case "cgroup v1 equals host MemTotal" "__MISSING__" "17179869184" "__UNSET__" "__UNSET__" "__UNSET__" "__UNSET__"
# 6c. cgroup v1 finite 2 GiB -> 1024MiB / 400
run_case "cgroup v1 2GiB" "__MISSING__" "2147483648" "__UNSET__" "__UNSET__" "1024MiB" "400"
# 7. Explicit operator overrides preserved verbatim
run_case "operator explicit overrides" "2147483648" "__MISSING__" "768MiB" "200" "768MiB" "200"
# 8. Explicit GOMEMLIMIT=off does not raise GOGC
run_case "operator GOMEMLIMIT=off" "2147483648" "__MISSING__" "off" "__UNSET__" "off" "__UNSET__"
# 9. Explicit GOMEMLIMIT on unlimited host enables default GOGC=400
run_case "operator GOMEMLIMIT on unlimited host" "max" "__MISSING__" "768MiB" "__UNSET__" "768MiB" "400"
# 10. Explicit empty GOMEMLIMIT is preserved (distinguished from unset)
run_case "operator explicit empty GOMEMLIMIT" "2147483648" "__MISSING__" "" "__UNSET__" "" "__UNSET__"
# 11. Explicit empty GOGC with active GOMEMLIMIT is preserved (distinguished from unset)
run_case "operator explicit empty GOGC with GOMEMLIMIT" "2147483648" "__MISSING__" "768MiB" "" "768MiB" ""

echo "Summary: ${PASS} passed, ${FAIL} failed"
[ "${FAIL}" -eq 0 ]
