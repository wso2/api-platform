# API Portal Dockerfiles (next release)

Use these Dockerfiles to build your own API Portal images from the API Portal
binary, for example to use a different base image.

<!-- next:start -->
This folder holds the Dockerfiles for the API Portal version in development on
`main`. Each API Portal GA release copies it to its own folder under
[`docker/api-portal/`](../), named after the version, and its release notes link
to that folder. Milestone releases link to this folder as it was at their tag.
Use the folder of the version you build.
<!-- next:end -->

## What is here

| Directory | Builds |
|---|---|
| [`api-portal/`](api-portal/) | API Portal image |
| [`platform-api/`](platform-api/) | Platform API image |

API Portal needs both images. Each directory has its own README with the build
command.

## Get the binary

Both images are built from the same API Portal binary ZIP,
`api-portal-binary-X.Y.Z.zip`. It is attached to each
[API Portal release](https://github.com/wso2/api-platform/releases) on GitHub,
next to the distribution ZIP. With the [GitHub CLI](https://cli.github.com):

```bash
gh release download api-portal/vX.Y.Z --repo wso2/api-platform \
  --pattern 'api-portal-binary-X.Y.Z.zip'
```

<!-- next:start -->
Replace `X.Y.Z` with the API Portal version.
<!-- next:end -->
The ZIP contains an `api-portal/`
and a `platform-api/` directory, with Platform API binaries for `linux/amd64`
and `linux/arm64`.

## Versions

Use the Dockerfiles in this directory only with API Portal X.Y.Z binaries.
Other product versions have their own directory under
[`docker/api-portal/`](../).
