# Quickstart: Global Backends on a local gateway

This walkthrough runs the gateway from this checkout with Docker Compose. It shows:

- the 400 for an API whose upstream names a Backend that does not exist yet;
- creating the Backend, after which the API deploys and routes to it;
- a Backend change that the API follows with no redeploy;
- the 409 when deleting a Backend that a deployed API names.

It uses only the management API and an upstream reference, so it needs no dynamic-endpoint v1.1.0
build.

**Prerequisites**: Docker with buildx, `make`, `curl`, `openssl`, a Go toolchain that matches the
modules' `go` directive (1.26.11), and this repository checked out at the feature's code. The
build runs the Go unit tests and code generation on the host, and the setup script needs `openssl`.

## 1. Build the images

The policy engine pins `sdk/core v0.5.6-alpha`, which lacks the Backend SDK, until `sdk/core`
v0.6.0 is tagged. Until then, point it at the local SDK for this build only, with a temporary
replace. The step first saves a copy of `go.mod` in the Git directory, once: running the step
again keeps the first copy and leaves the same single replace. The cleanup puts that copy back,
so `go.mod` ends up exactly as it was, including any replace of your own. Both refuse, and keep
the copy, if `go.mod` has changed in any other way since step 1. Go prefers a replace for an exact
version, so if your `go.mod` replaces `sdk/core v0.5.6-alpha`, remove that replace before this
step:

```bash
cd gateway
(cd gateway-runtime/policy-engine &&
  saved=$(git rev-parse --git-path quickstart-policy-engine-go.mod) &&
  if [ ! -f "$saved" ]; then cp go.mod "$saved.tmp" && mv "$saved.tmp" "$saved"; fi &&
  expected=$(mktemp) || exit 1
  ok=1
  if cp "$saved" "$expected" &&
     go mod edit -replace=github.com/wso2/api-platform/sdk/core=../../../sdk/core "$expected"; then
    if cmp -s go.mod "$saved" || cmp -s go.mod "$expected"; then
      tmp=$(mktemp go.mod.XXXXXX) &&
        { cp -p go.mod "$tmp" && cat "$expected" > "$tmp" && mv "$tmp" go.mod && ok=0; } ||
        rm -f "$tmp"
    else
      echo "go.mod has changed since step 1 saved a copy at $saved: see \"If go.mod has changed\" below" >&2
    fi
  fi
  rm -f "$expected"; exit $ok) &&
make build        # tags ghcr.io/wso2/api-platform/gateway-*:$(cat VERSION), as docker-compose.yaml expects
```

If `make build` stops on a flaky unit test (`TestServer_StartAndStop`), it stops at the first
image, the runtime, so the builder and controller images aren't built either. Keep the temporary
replace, build the runtime without its tests, then the other two:

```bash
make -C gateway-runtime build -o test VERSION=$(cat VERSION)
make build-gateway-builder build-controller
```

Once all three images are built, put `go.mod` back as it was before step 1:

```bash
(cd gateway-runtime/policy-engine &&
  saved=$(git rev-parse --git-path quickstart-policy-engine-go.mod) || exit 1
  [ -f "$saved" ] || exit 0
  expected=$(mktemp) || exit 1
  ok=1
  if cp "$saved" "$expected" &&
     go mod edit -replace=github.com/wso2/api-platform/sdk/core=../../../sdk/core "$expected"; then
    if cmp -s go.mod "$saved" || cmp -s go.mod "$expected"; then
      tmp=$(mktemp go.mod.XXXXXX) &&
        { cp -p go.mod "$tmp" && cat "$saved" > "$tmp" && mv "$tmp" go.mod &&
          rm -f "$saved" && ok=0; } || rm -f "$tmp"
    else
      echo "go.mod has changed since step 1 saved a copy at $saved: see \"If go.mod has changed\" below" >&2
    fi
  fi
  rm -f "$expected"; exit $ok)
```

### If `go.mod` has changed

Both blocks write `go.mod` through a new temporary file next to it, which keeps its
permissions, so a failed copy never leaves it half written. If either block stops because `go.mod` has changed since step 1, compare it with the
saved copy:

```bash
cd gateway-runtime/policy-engine
saved=$(git rev-parse --git-path quickstart-policy-engine-go.mod)
diff "$saved" go.mod
```

Then either put the saved copy back, so `go.mod` is exactly as it was before step 1:

```bash
tmp=$(mktemp go.mod.XXXXXX) &&
  { cp -p go.mod "$tmp" && cat "$saved" > "$tmp" && mv "$tmp" go.mod && rm "$saved"; } ||
  { rm -f "$tmp"; false; }
```

or keep `go.mod` as it is now, dropping the local SDK replace yourself if you no longer want it:

```bash
rm "$saved"
```

Then go back to the repository root with `cd ../../..`, and run step 1 again if you still need
to build.

## 2. Start the gateway

```bash
./scripts/setup.sh            # prints the admin password once
docker compose up             # leave it running; use a second terminal below
```

```bash
export ADMIN_USERNAME=admin
export ADMIN_PASSWORD='<the password setup.sh printed>'
export MGMT=http://localhost:9090/api/management/v1
curl http://localhost:9094/api/admin/v1/ready
```

The compose file also runs `sample-backend` (`sample-service`) on the gateway network at
`sample-backend:5000`. It echoes the request it received, including `path`, as JSON.

## 3. Write a Backend and an API that names it

`orders-backend.yaml`:

```yaml
apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: orders
  labels:
    team: orders
spec:
  basePath: /v1
  endpoints:
    - url: http://sample-backend:5000
  timeout:
    connect: 2s
```

`orders-api.yaml`:

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: orders-api-v1.0
spec:
  displayName: Orders API
  version: v1.0
  context: /orders/$version
  upstream:
    main:
      ref: orders          # no upstreamDefinitions entry of this name, so it names a Backend
  operations:
    - method: GET
      path: /items
```

## 4. The API is refused before the Backend exists (400)

```bash
curl -s -w '\n%{http_code}\n' -X POST "$MGMT/rest-apis" \
  -u "$ADMIN_USERNAME:$ADMIN_PASSWORD" -H 'Content-Type: application/yaml' \
  --data-binary @orders-api.yaml
```

Expected: `400`. The `errors` entry names `spec.upstream.main.ref`, with the message
`Referenced upstream definition 'orders' not found: no upstreamDefinitions provided, and no
Backend named 'orders' exists`. Nothing is deployed: `GET $MGMT/rest-apis/orders-api-v1.0` returns
`404`.

## 5. Create the Backend (201)

```bash
curl -s -i -X POST "$MGMT/backends" \
  -u "$ADMIN_USERNAME:$ADMIN_PASSWORD" -H 'Content-Type: application/yaml' \
  --data-binary @orders-backend.yaml
```

Expected: `201 Created`, with `Location: /api/management/v1/backends/orders` and the Backend in
the body.

```bash
curl -s -u "$ADMIN_USERNAME:$ADMIN_PASSWORD" "$MGMT/backends"          # {status, count, backends}
curl -s -u "$ADMIN_USERNAME:$ADMIN_PASSWORD" "$MGMT/backends/orders"
```

Creating it a second time returns `409`.

## 6. Deploy the API and call it

```bash
curl -s -w '\n%{http_code}\n' -X POST "$MGMT/rest-apis" \
  -u "$ADMIN_USERNAME:$ADMIN_PASSWORD" -H 'Content-Type: application/yaml' \
  --data-binary @orders-api.yaml

# The route may take a moment to become routable; retry until 200.
until [ "$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8080/orders/v1.0/items)" = 200 ]; do sleep 1; done
curl -s http://localhost:8080/orders/v1.0/items
```

Expected: the deploy succeeds, and the echo shows `"path": "/v1/items"`. The gateway removed the
API context and put the Backend's `basePath` in front of the rest.

## 7. Change the Backend; the API follows without a redeploy

```bash
sed 's#basePath: /v1#basePath: /v2#' orders-backend.yaml > orders-backend-v2.yaml
curl -s -w '\n%{http_code}\n' -X PUT "$MGMT/backends/orders" \
  -u "$ADMIN_USERNAME:$ADMIN_PASSWORD" -H 'Content-Type: application/yaml' \
  --data-binary @orders-backend-v2.yaml
curl -s http://localhost:8080/orders/v1.0/items
```

Expected: `200` from the update. Within a few seconds the echo shows `"path": "/v2/items"`. During
the switch a request can briefly get a `503`; send it again.

A `PUT` whose `metadata.name` differs from the path's `{id}` is refused with `400`: a Backend
cannot be renamed.

## 8. The Backend can't be deleted while the API names it (409)

```bash
curl -s -w '\n%{http_code}\n' -X DELETE "$MGMT/backends/orders" \
  -u "$ADMIN_USERNAME:$ADMIN_PASSWORD"
```

Expected: `409`. The `errors` list says `referenced by API 'orders-api-v1.0'`, with the field
`spec.upstream.main.ref`. The API keeps serving `200`.

## 9. Clean up

```bash
curl -s -X DELETE "$MGMT/rest-apis/orders-api-v1.0" -u "$ADMIN_USERNAME:$ADMIN_PASSWORD"
curl -s -w '\n%{http_code}\n' -X DELETE "$MGMT/backends/orders" -u "$ADMIN_USERNAME:$ADMIN_PASSWORD"
docker compose down
```

Expected: the Backend delete now returns `200` with
`{"status":"success","message":"Backend deleted successfully","id":"orders"}`.

## Optional checks

- **Roles.** A user with only the `developer` role can `GET /backends`, but gets `403` on
  `POST`, `PUT` and `DELETE`. `setup.sh` creates only the admin user, so add a developer user in
  the controller's auth configuration first.
- **CLI.** After `ap gateway add` and `ap gateway use`, `ap gateway apply -f orders-backend.yaml`
  creates the Backend, or updates it if one of that name exists.
- **Same name.** Add an `upstreamDefinitions` entry named `orders` to the API. Its requests then go
  to that definition, and the API no longer blocks the Backend's delete.
