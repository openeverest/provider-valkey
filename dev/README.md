# Provider development with Tilt

This directory contains a [Tilt](https://tilt.dev/) setup for developing
`provider-valkey`. It installs the OpenEverest v2 core release `go.mod`
requires and then builds and deploys this provider, with live-reload on every
code change.

You do **not** need a local checkout of the OpenEverest core.

## Prerequisites

- [Docker](https://docs.docker.com/get-docker/)
- [kubectl](https://kubernetes.io/docs/tasks/tools/)
- [Helm](https://helm.sh/docs/intro/install/)
- [k3d](https://k3d.io/)
- [Tilt](https://docs.tilt.dev/install.html)

## Quick start

```bash
# 1. (Optional) configure the environment
cp dev/.env.example dev/.env

# 2. Create the local cluster and start Tilt
make dev-up
```

Tilt opens its dashboard at <http://localhost:10350>. Once everything is green:

- The Everest UI/API is available at <http://localhost:8080>
  (default credentials: `admin` / `admin`).
- Apply an example Instance to exercise the provider:

  ```bash
  kubectl apply -f examples/instance-example.yaml
  kubectl get instances -w
  ```

Edit any provider Go code and Tilt rebuilds the binary and live-updates the
running pod without recreating it.

To tear things down:

```bash
make dev-down      # stop Tilt (keeps the cluster)
make dev-destroy   # stop Tilt and delete the cluster
```

## Configuration

All settings live in `dev/.env` (see `dev/.env.example`). Common options:

| Variable | Default | Description |
|----------|---------|-------------|
| `INSTALL_OPENEVEREST` | `true` | Install the released OpenEverest core. |
| `OPENEVEREST_VERSION` | `2.0.0-rc.1` | Core chart version to install. |
| `OPENEVEREST_NAMESPACE` | `openeverest-system` | Namespace the OpenEverest core is installed into. |
| `OPENEVEREST_CHART_DIR` | _(unset)_ | Install a local core chart (e.g. `../openeverest/charts/openeverest`, relative to the repository root) instead of the released one. |
| `OPENEVEREST_IMAGE` | _(unset)_ | Core image (`repository:tag`) to run instead of the chart's. |
| `PROVIDER_NAMESPACE` | `default` | Namespace for the provider + DB operator. |
| `ENABLE_SEAWEEDFS` | `false` | Deploy SeaweedFS + a `BackupStorage` CR for backups. |

> **Note:** `OPENEVEREST_VERSION` is the core release `go.mod` requires. Keep it
> an exact version: left empty, Helm installs the latest stable release, which
> is v1, whose CRDs a v2 provider cannot use. A range such as
> `>=2.0.0-0 <3.0.0` does not help either: SemVer sorts pre-release labels
> alphabetically, so `2.0.0-dev.4` ranks above `2.0.0-alpha.2`. Move it
> together with the core version in `go.mod`.

> **Note:** While `go.mod` requires a commit of core `main` whose contract has
> changed since the last release, the chart's stamp is a development value, such
> as `2.0.0-alpha.2.next`, and no released core serves this provider: the chart
> refuses to install on one, and the provider would stay unready there. Run core
> `main` instead, as described in
> [Developing against an unreleased core](#developing-against-an-unreleased-core).

## Developing against an unreleased core

To test against core `main` without building it, install the core chart
(`charts/openeverest`) from an
[openeverest/openeverest](https://github.com/openeverest/openeverest) checkout,
at the commit `go.mod` pins (`make openeverest-ref`), and run the image core's
CI publishes from `main` (amd64 only). From the repository root:

```bash
git clone https://github.com/openeverest/openeverest ../openeverest
git -C ../openeverest checkout "$(make -s openeverest-ref)"
helm dependency build ../openeverest/charts/openeverest
OPENEVEREST_CHART_DIR=../openeverest/charts/openeverest \
OPENEVEREST_IMAGE=ghcr.io/openeverest/openeverest-dev:0.0.0 \
  tilt up -f dev/Tiltfile
```

The e2e workflow builds the OpenEverest controller from the
openeverest/openeverest commit `go.mod` pins (`make openeverest-ref`) instead;
see [Testing](../README.md#testing).

## Developing the core and the provider together

When you need to test against a locally built core (not a release), run two
Tilt instances against the same cluster:

1. In the **openeverest** core repo, start the core dev environment
   (`make dev-up`). It manages `openeverest-system` and the core CRDs.
2. In this repo, start the provider Tilt instance on a different port with the
   core installation disabled:

   ```bash
   INSTALL_OPENEVEREST=false tilt up -f dev/Tiltfile --port 10351
   ```

The two instances manage disjoint Kubernetes objects, so they run side by side
without conflicting. With `INSTALL_OPENEVEREST=false`, the OpenEverest core
CRDs are expected to already exist in the cluster (installed by the core Tilt
instance).
