#!/usr/bin/env bash
# Prints the newest update-level (U2) tag of a Gateway release (such as 1.2.0.5 for 1.2.0) that
# the controller, runtime and builder images all carry in the registry.
#
# Usage: HARBOR_REGISTRY_USERNAME=... HARBOR_REGISTRY_PASSWORD=... latest-u2-tag.sh <release>
# Optional: HARBOR_REGISTRY_HOST (registry.wso2.com), HARBOR_REGISTRY_NAMESPACE (wso2-api-platform),
# U2_LOOKUP=probe to skip the tag listing.
#
# The tags are read from the registry's tag list. When that fails, for example because the account
# cannot list tags, the script probes <release>.1, <release>.2, ... with `docker manifest inspect`,
# which needs only pull access and the docker login of the job.
set -euo pipefail

registry="${HARBOR_REGISTRY_HOST:-registry.wso2.com}"
namespace="${HARBOR_REGISTRY_NAMESPACE:-wso2-api-platform}"
images=(gateway-controller gateway-runtime gateway-builder)
max_misses=10 # Consecutive missing update levels that end the probing.

die() { echo "latest-u2-tag: $*" >&2; exit 1; }

release="${1:-}"
[[ "$release" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "usage: latest-u2-tag.sh <release, for example 1.2.0>"
[ -n "${HARBOR_REGISTRY_USERNAME:-}" ] || die "HARBOR_REGISTRY_USERNAME is not set"
[ -n "${HARBOR_REGISTRY_PASSWORD:-}" ] || die "HARBOR_REGISTRY_PASSWORD is not set"

# Credentials go to curl on stdin, not in its arguments.
curl_authenticated() {
	local user="${HARBOR_REGISTRY_USERNAME//\\/\\\\}" secret="${HARBOR_REGISTRY_PASSWORD//\\/\\\\}"
	user="${user//\"/\\\"}"
	secret="${secret//\"/\\\"}"
	printf 'user = "%s:%s"\n' "$user" "$secret" | curl --fail --silent --show-error --max-time 60 --config - "$@"
}

# Prints every tag of a repository, following pagination.
list_tags() {
	local repository="$1" url challenge realm service token headers body next status
	url="https://${registry}/v2/${repository}/tags/list?n=1000"

	headers="$(mktemp)"
	status="$(curl --silent --max-time 60 --dump-header "$headers" --output /dev/null \
		--write-out '%{http_code}' "$url" || true)"
	challenge="$(tr -d '\r' <"$headers" | sed -n 's/^[Ww][Ww][Ww]-[Aa]uthenticate: *//p')"
	realm="$(sed -n 's/.*realm="\([^"]*\)".*/\1/p' <<<"$challenge")"
	service="$(sed -n 's/.*service="\([^"]*\)".*/\1/p' <<<"$challenge")"
	if [ -z "$realm" ]; then
		# Show what answered in place of the registry, such as a Cloudflare challenge.
		echo "latest-u2-tag: GET ${url} returned HTTP ${status:-000}; response headers:" >&2
		tr -d '\r' <"$headers" | grep -iE '^(HTTP|server|content-type|cf-mitigated|cf-ray|retry-after):' | sed 's/^/  /' >&2 || true
		rm -f "$headers"
		die "the registry did not offer a token endpoint for ${repository}"
	fi
	# Send credentials only to the registry's own host.
	case "$realm" in
		"https://${registry}/"*) ;;
		*) rm -f "$headers"; die "the registry's token endpoint is not on ${registry}" ;;
	esac

	token="$(curl_authenticated --get --data-urlencode "service=${service}" \
		--data-urlencode "scope=repository:${repository}:pull" "$realm" | jq -r '.token // empty')" ||
		{ rm -f "$headers"; die "the registry refused the credentials for ${repository}"; }
	[ -n "$token" ] || { rm -f "$headers"; die "the registry returned no token for ${repository}"; }

	while [ -n "$url" ]; do
		body="$(curl --fail --silent --show-error --max-time 60 --dump-header "$headers" \
			--header "Authorization: Bearer ${token}" "$url")" || {
			rm -f "$headers"
			die "could not list the tags of ${repository}"
		}
		# This function runs under `||`, so set -e does not apply: a page that is not valid JSON
		# must fail the listing explicitly, or the caller would take a partial list as complete.
		jq -r '.tags[]?' <<<"$body" || { rm -f "$headers"; die "could not read the tags of ${repository}"; }
		next="$(tr -d '\r' <"$headers" | sed -n 's/^[Ll]ink: *<\([^>]*\)>; *rel="next".*/\1/p')"
		case "$next" in
			"") url="" ;;
			/*) url="https://${registry}${next}" ;;
			*) url="$next" ;;
		esac
	done
	rm -f "$headers"
}

# Newest tag found on every image by reading the tag lists. <release>.0 is the GA image, not an
# update, so only positive update levels count.
resolve_by_listing() {
	command -v jq >/dev/null || die "jq is required"
	local pattern="^${release//./\\.}\\.[1-9][0-9]*\$" common="" first=1 image all_tags tags
	for image in "${images[@]}"; do
		all_tags="$(list_tags "${namespace}/${image}")" || exit 1
		tags="$(grep -E "$pattern" <<<"$all_tags" | sort -u || true)"
		[ -n "$tags" ] || die "${namespace}/${image} has no ${release}.N update tag"
		# An empty intersection stays empty: it must not be refilled from the next image.
		if [ "$first" -eq 1 ]; then
			common="$tags"
			first=0
		else
			common="$(comm -12 <(printf '%s\n' "$common") <(printf '%s\n' "$tags"))"
		fi
	done
	[ -n "$common" ] || die "no ${release}.N tag exists on every Gateway image"
	printf '%s\n' "$common" | sort -t. -k4,4n | tail -n 1
}

# Returns 0 when the image exists, 1 when its tag does not, and 2 on any other failure. A failure
# other than a missing tag, such as a timeout of the registry's token endpoint, is retried.
image_state() {
	local out attempt=1 attempts=4
	while :; do
		if out="$(docker manifest inspect "$1" 2>&1 >/dev/null)"; then return 0; fi
		if grep -qiE 'no such manifest|manifest unknown|not found|name unknown' <<<"$out"; then return 1; fi
		if [ "$attempt" -ge "$attempts" ]; then break; fi
		echo "latest-u2-tag: cannot read $1 (attempt ${attempt}/${attempts}), retrying: ${out:0:200}" >&2
		sleep $((attempt * 5))
		attempt=$((attempt + 1))
	done
	echo "latest-u2-tag: cannot read $1: $out" >&2
	return 2
}

# Newest tag found on every image by probing <release>.1, <release>.2, ... Update levels are
# sparse and the images skip different ones, so it scans the controller until max_misses levels in
# a row are missing, then takes the newest level the other images carry too.
resolve_by_probing() {
	command -v docker >/dev/null || die "docker is required"
	local levels=() misses=0 n=1 state i image ok
	while [ "$misses" -lt "$max_misses" ]; do
		state=0
		image_state "${registry}/${namespace}/${images[0]}:${release}.${n}" || state=$?
		case "$state" in
			0) levels+=("$n"); misses=0 ;;
			1) misses=$((misses + 1)) ;;
			*) exit 1 ;;
		esac
		n=$((n + 1))
	done
	for ((i = ${#levels[@]} - 1; i >= 0; i--)); do
		ok=1
		for image in "${images[@]:1}"; do
			state=0
			image_state "${registry}/${namespace}/${image}:${release}.${levels[i]}" || state=$?
			case "$state" in
				0) ;;
				1) ok=0; break ;;
				*) exit 1 ;;
			esac
		done
		if [ "$ok" -eq 1 ]; then
			printf '%s\n' "${release}.${levels[i]}"
			return 0
		fi
	done
	die "no ${release}.N tag exists on every Gateway image"
}

if [ "${U2_LOOKUP:-}" = probe ]; then
	tag="$(resolve_by_probing)" || exit 1
elif ! tag="$(resolve_by_listing)"; then
	echo "latest-u2-tag: the tag listing failed, probing the tags with docker instead" >&2
	tag="$(resolve_by_probing)" || exit 1
fi
printf '%s\n' "$tag"
