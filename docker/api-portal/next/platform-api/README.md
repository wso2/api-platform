# Build the Platform API image

You need Docker running and the API Portal binary ZIP downloaded. The Platform
API binaries are in the same ZIP as the API Portal.

## Build command

Replace the placeholders before running:

```bash
docker build \
  --build-arg BINARY_PATH="<binary-zip-path>" \
  --build-arg PRODUCT_VERSION="<product-version>" \
  -f "<dockerfile-path>" \
  -t "<image-name>:<image-tag>" \
  "<build-context-directory>"
```

- `<binary-zip-path>`: ZIP path relative to the build context directory.
- `<product-version>`: version of the binary package.
- `<dockerfile-path>`: Dockerfile path relative to your current terminal directory.
- `<image-name>:<image-tag>`: name and tag for the image you create.
- `<build-context-directory>`: folder containing the ZIP.

The Dockerfile and ZIP do not need to be in the same folder.
Docker selects your machine's architecture automatically.

## Example

If your ZIP is `/tmp/binaries/api-portal-binary-X.Y.Z.zip`, run this from the
repository root:

```bash
docker build \
  --build-arg BINARY_PATH=api-portal-binary-X.Y.Z.zip \
  --build-arg PRODUCT_VERSION=X.Y.Z \
  -f docker/api-portal/next/platform-api/Dockerfile \
  -t local/platform-api:X.Y.Z \
  /tmp/binaries
```

This creates `local/platform-api:X.Y.Z` on your machine.
Check that it exists:

```bash
docker image inspect local/platform-api:X.Y.Z
```

If you have already extracted the ZIP, set `BINARY_PATH` to the extracted
folder path instead. That folder must be inside the build context directory.

To use a different base image, pass `--build-arg BASE_IMAGE=<image>`. The binary
uses cgo, so the base image must be glibc-based (not Alpine), with glibc 2.34 or
later: for example Debian 12, Ubuntu 22.04 or later, or Red Hat UBI 9. On an
older base, such as Debian 11, the image builds but the container stops at
startup with a `GLIBC_2.xx not found` error. To check the glibc version a
binary needs, run `strings bin/linux-amd64/platform-api | grep '^GLIBC_'` in
the extracted ZIP's `platform-api/` folder; the highest version listed is the
minimum. The Dockerfile's
setup steps use `apt-get`, `groupadd` and `useradd`, so as it is, the base must
be Debian or Ubuntu based. For another glibc-based image, such as Red Hat UBI,
replace those package and account commands with the base image's own.
