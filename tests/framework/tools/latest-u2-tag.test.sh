#!/usr/bin/env bash
# Tests latest-u2-tag.sh against a fake registry: a stand-in `curl` serves the tag lists and a
# stand-in `docker` answers `manifest inspect`, both from the FAKE_*_TAGS variables below.
#
# Usage: latest-u2-tag.test.sh        (needs bash and jq)
# Set LATEST_U2_TAG to test another copy of the script.
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
script="${LATEST_U2_TAG:-$here/latest-u2-tag.sh}"
command -v jq >/dev/null || { echo "jq is required" >&2; exit 2; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin"

cat >"$work/bin/curl" <<'EOF'
#!/usr/bin/env bash
# Fake registry. The script makes three kinds of calls: an unauthenticated probe for the token
# endpoint (--output), a token request (--config), and an authenticated tag listing.
args=("$@")
url="${args[$((${#args[@]} - 1))]}"
header_file="" has_output=0 has_config=0
for ((i = 0; i < ${#args[@]}; i++)); do
	case "${args[i]}" in
		--dump-header) header_file="${args[i + 1]}" ;;
		--output) has_output=1 ;;
		--config) has_config=1 ;;
	esac
done
if [ "$has_config" -eq 1 ]; then
	cat >/dev/null
	echo '{"token":"fake"}'
	exit 0
fi
if [ "$has_output" -eq 1 ]; then
	if [ -n "${FAKE_LISTING_BLOCKED:-}" ]; then
		printf 'HTTP/2 403\r\nserver: cloudflare\r\n\r\n' >"$header_file"
		printf 403
	else
		printf 'HTTP/2 401\r\nwww-authenticate: Bearer realm="https://registry.wso2.com/service/token",service="harbor-registry"\r\n\r\n' >"$header_file"
		printf 401
	fi
	exit 0
fi
case "$url" in
	*/gateway-controller/tags/list*) tags="$FAKE_CONTROLLER_TAGS" ;;
	*/gateway-runtime/tags/list*) tags="$FAKE_RUNTIME_TAGS" ;;
	*/gateway-builder/tags/list*) tags="$FAKE_BUILDER_TAGS" ;;
	*) exit 22 ;;
esac
: >"$header_file"
if [ -n "${FAKE_BAD_SECOND_PAGE:-}" ]; then
	# Page one carries only the first tag and links to page two, which is truncated JSON.
	case "$url" in
		*last=*) printf '{"name":"fake","tags":['; exit 0 ;;
	esac
	printf 'link: <%s&last=a>; rel="next"\r\n' "/${url#https://*/}" >"$header_file"
	tags="${tags%% *}"
fi
printf '{"name":"fake","tags":['
sep=""
for t in $tags; do
	printf '%s"%s"' "$sep" "$t"
	sep=","
done
printf ']}'
EOF

cat >"$work/bin/docker" <<'EOF'
#!/usr/bin/env bash
[ "$1 $2" = "manifest inspect" ] || exit 1
ref="$3"
tag="${ref##*:}"
image="${ref%:*}"
image="${image##*/}"
case "$image" in
	gateway-controller) tags="$FAKE_CONTROLLER_TAGS" ;;
	gateway-runtime) tags="$FAKE_RUNTIME_TAGS" ;;
	gateway-builder) tags="$FAKE_BUILDER_TAGS" ;;
	*) exit 1 ;;
esac
for t in $tags; do
	[ "$t" = "$tag" ] && exit 0
done
echo "no such manifest: $ref" >&2
exit 1
EOF
chmod +x "$work/bin/curl" "$work/bin/docker"

failures=0

# check <name> <expected tag, or "none" when the script must fail and print nothing> <release>
# <controller tags> <runtime tags> <builder tags> [VAR=value ...]
check() {
	local name="$1" expected="$2" release="$3" controller="$4" runtime="$5" builder="$6" out status
	shift 6
	out="$(env PATH="$work/bin:$PATH" \
		HARBOR_REGISTRY_USERNAME=user HARBOR_REGISTRY_PASSWORD=secret \
		FAKE_CONTROLLER_TAGS="$controller" FAKE_RUNTIME_TAGS="$runtime" FAKE_BUILDER_TAGS="$builder" \
		"$@" bash "$script" "$release" 2>/dev/null)"
	status=$?
	if [ "$expected" = none ]; then
		if [ "$status" -ne 0 ] && [ -z "$out" ]; then
			echo "ok   $name"
		else
			echo "FAIL $name: expected a failure with no output, got status $status and '$out'"
			failures=$((failures + 1))
		fi
	elif [ "$status" -eq 0 ] && [ "$out" = "$expected" ]; then
		echo "ok   $name"
	else
		echo "FAIL $name: expected '$expected', got status $status and '$out'"
		failures=$((failures + 1))
	fi
}

# Reading the tag lists.
check "newest shared tag, numerically" 1.2.0.10 1.2.0 \
	"1.2.0.2 1.2.0.9 1.2.0.10" "1.2.0.2 1.2.0.9 1.2.0.10" "1.2.0.2 1.2.0.9 1.2.0.10" env
check "newest tag one image lacks is skipped" 1.2.0.3 1.2.0 \
	"1.2.0.3 1.2.0.5" "1.2.0.3 1.2.0.5" "1.2.0.3" env
check "other releases and suffixed tags are ignored" 1.2.0.4 1.2.0 \
	"1.2.0.4 1.3.0.9 1.2.0.40-snapshot latest" "1.2.0.4 1.3.0.9 1.2.0.40-snapshot" "1.2.0.4 1.3.0.9" env
check "GA tag is not an update when an update exists" 1.2.0.5 1.2.0 \
	"1.2.0.0 1.2.0.5" "1.2.0.0 1.2.0.5" "1.2.0.0 1.2.0.5" env
check "GA tag alone is not a U2 tag" none 1.2.0 \
	"1.2.0 1.2.0.0" "1.2.0 1.2.0.0" "1.2.0 1.2.0.0" env
check "tags no single image set shares are refused" none 1.2.0 \
	"1.2.0.1" "1.2.0.2" "1.2.0.3" env

# Probing the tags, which needs only pull access.
check "probing skips levels an image lacks" 1.2.0.4 1.2.0 \
	"1.2.0.1 1.2.0.4 1.2.0.5" "1.2.0.1 1.2.0.4 1.2.0.5" "1.2.0.1 1.2.0.4" U2_LOOKUP=probe
check "probing refuses tags no image set shares" none 1.2.0 \
	"1.2.0.1" "1.2.0.2" "1.2.0.3" U2_LOOKUP=probe
check "probing finds nothing when only GA exists" none 1.2.0 \
	"1.2.0 1.2.0.0" "1.2.0 1.2.0.0" "1.2.0 1.2.0.0" U2_LOOKUP=probe

# A registry that blocks the tag listing falls back to probing.
check "a blocked tag listing falls back to probing" 1.2.0.7 1.2.0 \
	"1.2.0.3 1.2.0.7" "1.2.0.3 1.2.0.7" "1.2.0.3 1.2.0.7" FAKE_LISTING_BLOCKED=1

# A tag page that cannot be read must not leave a partial list behind: page one holds only 1.2.0.3.
check "an unreadable later tag page falls back to probing" 1.2.0.7 1.2.0 \
	"1.2.0.3 1.2.0.7" "1.2.0.3 1.2.0.7" "1.2.0.3 1.2.0.7" FAKE_BAD_SECOND_PAGE=1

if [ "$failures" -ne 0 ]; then
	echo "$failures check(s) failed" >&2
	exit 1
fi
echo "all checks passed"
