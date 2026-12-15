# Build the API Portal image

You need Docker running and the API Portal binary ZIP downloaded.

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
  -f docker/api-portal/next/api-portal/Dockerfile \
  -t local/api-portal:X.Y.Z \
  /tmp/binaries
```

This creates `local/api-portal:X.Y.Z` on your machine.
Check that it exists:

```bash
docker image inspect local/api-portal:X.Y.Z
```

If you have already extracted the ZIP, set `BINARY_PATH` to the extracted
folder path instead. That folder must be inside the build context directory.

To use a different base image, pass `--build-arg BASE_IMAGE=<image>`. It must
provide Node.js 24 and npm.

## Run the image

The image does not include a config file. Mount your `config.toml` at
`/app/configs/config.toml`, or set `APIP_AP_CONFIG_PATH` to the path where you
mount it. The container stops at startup if that file is missing. To layer more
config files on top of it, pass `--config <path>` arguments to the container;
the last file wins. A `--config` file is an overlay only and does not replace
the base file.
