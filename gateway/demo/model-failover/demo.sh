#!/usr/bin/env bash
# Driver for the model-failover demo.
#
#   ./demo.sh up          start the stack and deploy every scenario's API
#   ./demo.sh same-vendor two models on one provider
#   ./demo.sh cross-vendor a fallback on another vendor
#   ./demo.sh circuit     suspension, then half-open recovery
#   ./demo.sh exhaustion  every target down
#   ./demo.sh provider-same   failover on an LlmProvider, same vendor
#   ./demo.sh provider-cross  failover on an LlmProvider, across vendors
#   ./demo.sh global      failover declared once in globalPolicies
#   ./demo.sh unknown     a target naming a provider the proxy lacks
#   ./demo.sh all         every scenario, in order
#   ./demo.sh logs        the policy's own decisions, formatted
#   ./demo.sh logs-raw    the same lines, unformatted
#   ./demo.sh logs-all    the whole gateway-runtime log
#   ./demo.sh logs-providers  what each provider was sent
#   ./demo.sh logs-otel   OTLP traces and transaction records
#   ./demo.sh reset       providers healthy, dashboard cleared
#   ./demo.sh down        stop the stack
#
# Each scenario narrates itself onto the dashboard as it runs, so the page is
# readable on its own without the terminal.

set -euo pipefail

cd "$(dirname "$0")"

GW=${GW:-http://localhost:8080}
CTRL=${CTRL:-http://localhost:9090/api/management/v1}
DASH=${DASH:-http://localhost:8091}
AUTH=${AUTH:-admin:admin}

PRIMARY=${PRIMARY:-http://localhost:19080}
SECONDARY=${SECONDARY:-http://localhost:19081}
ANTHROPIC=${ANTHROPIC:-http://localhost:19082}

bold()  { printf '\033[1m%s\033[0m\n' "$*"; }
dim()   { printf '\033[2m%s\033[0m\n' "$*"; }
green() { printf '\033[32m%s\033[0m\n' "$*"; }
red()   { printf '\033[31m%s\033[0m\n' "$*"; }

# note posts a caption to the dashboard so the page explains itself.
note() {
  curl -s -X POST "$DASH/note" -H 'Content-Type: application/json' \
    -d "$(printf '{"scenario":%s,"note":%s}' "$(json "$1")" "$(json "$2")")" >/dev/null || true
  dim "   · $2"
}

# json quotes a string for embedding in a JSON document.
json() { printf '%s' "$1" | python3 -c 'import json,sys; print(json.dumps(sys.stdin.read()))'; }

# health sets a provider's behaviour. health <base-url> <json-body>
health() { curl -s -X POST "$1/__control" -H 'Content-Type: application/json' -d "$2" >/dev/null; }

# call sends one request through the gateway and reports it to the dashboard.
# call <scenario> <label> <context-path> [model]
call() {
  local scenario="$1" label="$2" path="$3" model="${4:-gpt-4o}" op="${5:-/chat/completions}"
  local tmp status attempts body

  tmp=$(mktemp)
  # -D keeps the headers so x-envoy-attempt-count can be read: the one piece of
  # failover evidence the CLIENT itself receives.
  status=$(curl -s -o "$tmp" -D "$tmp.h" -w '%{http_code}' \
    -X POST "$GW$path$op" \
    -H 'Content-Type: application/json' \
    -d "{\"model\":\"$model\",\"messages\":[{\"role\":\"user\",\"content\":\"Hello\"}]}")

  # The header is ABSENT on an exhausted chain: that response is authored by the
  # policy, so Envoy never stamps an attempt count on it. Under `set -o pipefail`
  # a non-matching grep would end the whole run, hence the guard.
  attempts=$(grep -i '^x-envoy-attempt-count:' "$tmp.h" 2>/dev/null | tr -d '\r' | awk '{print $2}' || true)
  [ -z "$attempts" ] && attempts=0
  body=$(cat "$tmp")
  rm -f "$tmp" "$tmp.h"

  curl -s -X POST "$DASH/client" -H 'Content-Type: application/json' \
    -d "$(printf '{"scenario":%s,"label":%s,"status":%s,"attempts":%s,"body":%s}' \
        "$(json "$scenario")" "$(json "$label")" "$status" "$attempts" "$(json "$body")")" >/dev/null || true

  if [ "$status" = "200" ]; then
    green "   -> $status after $attempts attempt(s)"
  else
    red   "   -> $status after $attempts attempt(s)"
  fi
  printf '      %s\n' "$(printf '%s' "$body" | head -c 160)"
}

reset_providers() {
  for p in "$PRIMARY" "$SECONDARY" "$ANTHROPIC"; do
    curl -s -X POST "$p/__reset" >/dev/null || true
  done
}

cmd_up() {
  bold "Starting the demo stack…"
  docker compose -f docker-compose.demo.yaml up -d --build

  bold "Waiting for the gateway to be ready…"
  for _ in $(seq 1 60); do
    if curl -sf "$CTRL/llm-providers" -u "$AUTH" >/dev/null 2>&1; then break; fi
    sleep 2
  done

  bold "Deploying providers and scenario APIs…"
  for f in apis/00-providers.yaml apis/05-provider-same-vendor.yaml apis/06-provider-cross-vendor.yaml; do
    deploy "$f" llm-providers
  done
  for f in apis/01-same-vendor.yaml apis/02-cross-vendor.yaml apis/03-circuit.yaml \
           apis/04-exhaustion.yaml apis/07-global-policy.yaml apis/08-unknown-provider.yaml; do
    deploy "$f" llm-proxies
  done

  dim "Giving the gateway a moment to apply the new routes…"
  sleep 6
  reset_providers
  curl -s -X POST "$DASH/reset" >/dev/null || true

  echo
  green "Ready."
  echo "  dashboard   $DASH"
  echo "  jaeger      http://localhost:16686"
  echo "  gateway     $GW"
  echo
  echo "Run:  ./demo.sh all"
}

# deploy posts each YAML document in a file to an endpoint.
#
# Split into separate files first rather than streaming: a multi-document file is
# one resource per document, and the controller takes one at a time.
deploy() {
  local file="$1" endpoint="$2" dir f name code
  dir=$(mktemp -d)
  python3 - "$file" "$dir" <<'SPLIT'
import pathlib, sys
src, out = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
def is_resource(doc):
    # A comment-only chunk -- what a leading '---' leaves behind -- is not a
    # resource, and posting it would be a confusing 400 rather than a no-op.
    return any(not l.lstrip().startswith('#') and l.strip() for l in doc.splitlines())

docs = [d for d in src.read_text().split('\n---\n') if is_resource(d)]
for i, d in enumerate(docs):
    (out / f"{i:02d}.yaml").write_text(d.strip() + "\n")
SPLIT
  for f in "$dir"/*.yaml; do
    name=$(grep -m1 '^  name:' "$f" | awk '{print $2}')
    code=$(curl -s -o /dev/null -w '%{http_code}' \
      -X POST "$CTRL/$endpoint" -u "$AUTH" \
      -H 'Content-Type: application/yaml' --data-binary @"$f")
    case "$code" in
      201) green "   created $name" ;;
      409) dim   "   exists  $name (reusing)" ;;
      *)   red   "   FAILED  $name -> HTTP $code" ;;
    esac
  done
  rm -rf "$dir"
}

cmd_same_vendor() {
  bold "── Same-vendor failover ────────────────────────────────────"
  note "same-vendor" "Two models on ONE provider: gpt-4o falls back to gpt-4o-mini. Both members resolve to the same cluster."
  reset_providers

  dim "Failing only gpt-4o on the primary; gpt-4o-mini stays healthy."
  health "$PRIMARY" '{"failModels":["gpt-4o"]}'

  call "same-vendor" "gpt-4o is failing, gpt-4o-mini is not" "/demo/same-vendor"
  note "same-vendor" "Attempt 2 asked for a DIFFERENT model on the SAME cluster. That is the per-attempt chain rewriting the payload — nothing else changed."
}

cmd_cross_vendor() {
  bold "── Cross-vendor failover ───────────────────────────────────"
  note "cross-vendor" "The fallback is a different vendor. Model, wire shape and credential all have to change — for attempt 2 only."
  reset_providers

  dim "Baseline: everything healthy, so the primary answers on the first try."
  call "cross-vendor" "Baseline — primary healthy" "/demo/cross-vendor"

  dim "Now the whole primary is down."
  health "$PRIMARY" '{"failing":true,"status":503}'
  call "cross-vendor" "Primary down — rescued on another vendor" "/demo/cross-vendor"
  note "cross-vendor" "Attempt 2 arrived in ANTHROPIC shape with Anthropic's own credential, and the client still received OpenAI shape. The response half of that transform is the unwind."
}

cmd_circuit() {
  bold "── Suspension and recovery ─────────────────────────────────"
  note "circuit" "Two consecutive failures suspend the primary for 30s. Watch the attempt count drop from 2 to 1 once it is suspended."
  reset_providers
  health "$PRIMARY" '{"failing":true,"status":503}'

  call "circuit" "Failure 1 of 2 — still dialled, still fails over" "/demo/circuit"
  call "circuit" "Failure 2 of 2 — this one suspends it" "/demo/circuit"

  note "circuit" "The primary is now suspended. The next request should go STRAIGHT to the fallback — one attempt, not two."
  call "circuit" "Suspended — not dialled at all" "/demo/circuit"

  note "circuit" "Bringing the primary back. The suspension window still has to expire before anything changes."
  health "$PRIMARY" '{"failing":false}'
  call "circuit" "Healthy again, but still inside the window" "/demo/circuit"

  bold "Waiting 30s for the suspension window to end…"
  sleep 32

  note "circuit" "Window over. The target is NOT restored to full traffic — it is admitted one request at a time until 2 succeed in a row."
  call "circuit" "Half-open probe 1" "/demo/circuit"
  call "circuit" "Half-open probe 2 — recovered" "/demo/circuit"
  call "circuit" "Back in normal rotation" "/demo/circuit"
}

cmd_exhaustion() {
  bold "── Chain exhaustion ────────────────────────────────────────"
  note "exhaustion" "Every target down. The client gets the GATEWAY's error, not the last provider's."
  reset_providers
  health "$PRIMARY"   '{"failing":true,"status":503}'
  health "$ANTHROPIC" '{"failing":true,"status":503}'

  call "exhaustion" "Both targets down" "/demo/exhaustion"
  note "exhaustion" "Note what the body does NOT contain: no provider name, no upstream message, no count of what was tried."
  reset_providers
}

cmd_provider_same() {
  bold "── Failover on a PROVIDER, same vendor ─────────────────────"
  note "provider" "No proxy. The provider declares its own upstreams and chains two models on one of them."
  reset_providers
  dim "Failing only gpt-4o."
  health "$PRIMARY" '{"failModels":["gpt-4o"]}'
  call "provider" "Provider-level chain, one upstream" "/demo/prov-same"
  note "provider" "Attempt 2 asked for gpt-4o-mini on the same upstream. Both members name the definition explicitly here, but they no longer have to — see the README."
}

cmd_provider_cross() {
  bold "── Failover on a PROVIDER, across vendors ──────────────────"
  note "provider" "The fallback names a second upstreamDefinition. Routing and model substitution work."
  reset_providers
  health "$PRIMARY" '{"failing":true,"status":503}'
  call "provider" "Fallback on another upstream definition" "/demo/prov-cross"
  note "provider" "But an UpstreamDefinition carries no transformer and no auth — see the wire shape and the empty credential. That is why cross-vendor belongs on a PROXY."
}

cmd_global() {
  bold "── Failover as a GLOBAL policy ─────────────────────────────"
  note "global" "One declaration in globalPolicies covers EVERY operation. No per-path block."
  reset_providers
  health "$PRIMARY" '{"failing":true,"status":503}'
  call "global" "/chat/completions — exact chain for gpt-4o" "/demo/global"
  call "global" "/embeddings — the \"*\" catch-all" "/demo/global" "text-embedding-3-small" "/embeddings"
  note "global" "Both rescued from one declaration — and each operation still keeps its OWN circuit in the health store."
}

cmd_unknown() {
  bold "── A target naming a provider the proxy does not have ──────"
  note "unknown" "The chain lists gemini, which is not in providers[]. The deployment was NOT rejected."
  reset_providers
  health "$PRIMARY" '{"failing":true,"status":503}'
  call "unknown" "gemini dropped; chain is 2, not 3" "/demo/unknown"
  note "unknown" "Dropped at deploy time, reported as dropped_targets at request time. An environment mismatch must not block a GitOps deploy."
}

cmd_all() {
  cmd_same_vendor;  echo
  cmd_cross_vendor; echo
  cmd_exhaustion;   echo
  cmd_provider_same; echo
  cmd_provider_cross; echo
  cmd_global;        echo
  cmd_unknown;       echo
  cmd_circuit
  echo; green "Done. The dashboard has the whole run: $DASH"
}

cmd_logs() {
  # The policy's own narration. One record per request, at a level that matches the
  # outcome, so the level is kept: DEBUG = served first try, INFO = rescued,
  # WARN = exhausted or nothing attempted.
  bold "Gateway — model-failover decisions (Ctrl-C to stop)"
  dim  "  DEBUG served first try   INFO rescued   WARN exhausted / all suspended"
  echo
  docker compose -f docker-compose.demo.yaml logs -f --since 10m gateway-runtime 2>/dev/null \
    | grep --line-buffered "ModelFailover" \
    | sed -u -e 's/^mf-demo-runtime  *| //' \
             -e 's/\[pol\] time=[0-9-]*T\([0-9:]*\)\.[0-9]*Z /\1  /' \
             -e 's/level=\([A-Z]*\)  *msg="ModelFailover: /\1  "/' \
             -e 's/cluster=upstream_[A-Za-z]*_[0-9a-f-]*_/cluster=/'
}

cmd_logs_raw() {
  # Untouched lines, just narrowed to this policy. What the gateway really wrote.
  bold "Gateway — model-failover lines, raw (Ctrl-C to stop)"
  docker compose -f docker-compose.demo.yaml logs -f --since 10m gateway-runtime 2>/dev/null \
    | grep --line-buffered "ModelFailover"
}

cmd_logs_all() {
  bold "Gateway — everything (Ctrl-C to stop)"
  docker compose -f docker-compose.demo.yaml logs -f gateway-runtime
}

cmd_logs_providers() {
  bold "Providers — what each one was actually sent (Ctrl-C to stop)"
  docker compose -f docker-compose.demo.yaml logs -f \
    openai-primary openai-secondary anthropic-fallback
}

cmd_logs_otel() {
  # The collector prints every OTLP record it receives. Traces land in Jaeger too;
  # the analytics transaction records only appear here.
  bold "OTel collector — traces and transaction records (Ctrl-C to stop)"
  docker compose -f docker-compose.demo.yaml logs -f otel-collector
}

cmd_reset() {
  reset_providers
  curl -s -X POST "$DASH/reset" >/dev/null || true
  green "Providers healthy, dashboard cleared."
}

cmd_down() { docker compose -f docker-compose.demo.yaml down -v; }

case "${1:-}" in
  up)           cmd_up ;;
  same-vendor)  cmd_same_vendor ;;
  cross-vendor) cmd_cross_vendor ;;
  circuit)      cmd_circuit ;;
  exhaustion)   cmd_exhaustion ;;
  provider-same)  cmd_provider_same ;;
  provider-cross) cmd_provider_cross ;;
  global)       cmd_global ;;
  unknown)      cmd_unknown ;;
  all)          cmd_all ;;
  logs)         cmd_logs ;;
  logs-raw)     cmd_logs_raw ;;
  logs-all)     cmd_logs_all ;;
  logs-providers) cmd_logs_providers ;;
  logs-otel)    cmd_logs_otel ;;
  reset)        cmd_reset ;;
  down)         cmd_down ;;
  *)            sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//' ;;
esac
