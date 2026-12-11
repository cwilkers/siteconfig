# Rendering ClusterInstances offline

`clusterinstance-render` previews the manifests the SiteConfig operator would
render for every `ClusterInstance` in a YAML stream, without talking to a
Kubernetes cluster. It is intended for SiteConfig developers and users who want
to inspect a deployment before it is applied.

The tool is deliberately offline:

- It never reads a kubeconfig, builds a REST config, constructs a cluster
  client, or contacts an API server.
- Every template lookup is served from the YAML you pass in, or from the
  `ai`/`ibi`/`hcp` templates compiled into the binary.
- A CLI test runs with a bogus `KUBECONFIG` and `HOME` to prove kubeconfig
  discovery is never attempted.

## Build

```console
make build-render-cli
# produces bin/clusterinstance-render
```

## Input

The input is **pre-rendered YAML**, not a kustomize source tree. Use a separate
tool such as `kustomize` to assemble the input:

```console
kustomize build path/to/site-config > rendered.yaml
```

`rendered.yaml` should contain every `ClusterInstance` you want to preview, plus:

- any **custom** template `ConfigMap`s referenced by `spec.templateRefs`,
  `spec.groups[].templateRefs`, `spec.groups[].nodeSpec.templateRefs`, or
  `spec.nodes[].templateRefs`
- the `ClusterImageSet` named by `spec.clusterImageSetNameRef` when the cluster
  type is `HostedControlPlane` (HCP templates consume its release image; a
  missing value is an error)

The operator's built-in template ConfigMaps (`ai-cluster-templates-v1`,
`ai-node-templates-v1`, `ai-group-templates-v1`,
`ai-grouped-node-templates-v1`, `ibi-*-templates-v1`, `hcp-*-templates-v1`,
`hcp-group-templates-v1`, `hcp-grouped-node-templates-v1`) do **not** need to
be present; the binary supplies them.

A site-only kustomization usually does not include its pre-req templates or the
`ClusterImageSet`. Build a directory that contains them, or concatenate the
rendered documents, so the tool can resolve every reference.

Secrets (`pullSecretRef`, `bmcCredentialsName`) and extra-manifest ConfigMaps do
not need to exist by default. The tool performs structural validation only; it
does not check live-resource existence. `--strict` additionally requires every
referenced Secret and extra-manifest ConfigMap to be present in the input.

## Usage

```console
# Read from a file and write a multi-document stream to stdout.
clusterinstance-render rendered.yaml

# Read from stdin.
kustomize build site-config | clusterinstance-render

# Write one file per object plus kustomization.yaml.
clusterinstance-render -o preview/ rendered.yaml
```

Every `ClusterInstance` in the input is rendered. There is nothing to select.

## Flags

| Flag | Description |
|---|---|
| `-o`, `--output-dir` | Write one file per rendered object plus `kustomization.yaml`. |
| `--strict` | Fail unless every referenced custom template, the `ClusterImageSet`, the pull secret, every BMC credentials secret, and every extra-manifest ConfigMap is present in the input. |
| `--force` | Allow writing into a non-empty output directory. |
| `-v`, `--verbose` | Enable debug logging. |
| `-h`, `--help` | Show usage. |

Logs and warnings go to stderr, so stdout is always valid YAML.

Exit codes: `0` success (warnings allowed), `1` parse/validation/render/write
error, `2` usage error.

## Resource resolution

Template ConfigMap references resolve in this order:

1. A `ConfigMap` with the same `namespace/name` in the input.
2. The compiled-in built-in template with that name. References outside the
   `siteconfig-operator` namespace resolve but produce a warning.
3. If nothing matches, the reference is skipped with a warning. `--strict` makes
   this an error instead.

The `ClusterImageSet` comes from the input:

- `HostedControlPlane`: required. Rendering fails if the named
  `ClusterImageSet` is absent, because HCP templates use its release image.
- Other cluster types: optional. If absent, the tool warns and renders with an
  empty release image (they only use the `ClusterImageSet` name).

`--strict` also requires the input to contain the pull secret, every node's BMC
credentials secret, and every extra-manifest ConfigMap. All strict failures are
reported together in one error.

## Output

### stdout (default)

A single multi-document YAML stream containing every `ClusterInstance`'s
rendered objects. Clusters keep their input order; objects within a cluster are
ordered by ascending sync wave, then kind, namespace, and name. That ordering is
stable across runs, so the output can be diffed. Pruned and suppressed objects
are not written; their counts are reported on stderr.

### `--output-dir`

One file per rendered object, named:

```text
NN-Kind-Namespace-Name.yaml
```

The namespace segment is omitted for cluster-scoped objects. Duplicate
identities get a `-2`, `-3`, … suffix and a warning. A non-empty directory is
refused unless `--force` is passed, so a stale preview is never mixed with a
new one.

A `kustomization.yaml` lists every written file, so the preview can be consumed
directly:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - 01-AgentClusterInstall-example-ai-sno-example-ai-sno.yaml
  - 01-ClusterDeployment-example-ai-sno-example-ai-sno.yaml
  ...
```

## What this previews

The tool runs the operator's own `ProcessTemplates` pipeline, so it matches the
operator for:

- `SpecialVars` (agent counts, install-config overrides, current node, group
  name and settings, release image)
- multi-document templates and template validation
- group-level templates (rendered once per `spec.groups[]` entry) and
  grouped-node templates (rendered once per member node), including node
  configuration inherited from `spec.groups[].nodeSpec`
- sync-wave annotations and ordering
- `pruneManifests` / `suppressedManifests`
- extra labels and annotations, including per-Kind group overrides
- the `owned-by` label

It does **not** simulate operator behavior outside rendering: shared manifests,
namespace creation, secret management, server-side dry-run, applying, status
tracking, deletion, or reinstallation.

## Limits

- The input must already be rendered YAML. Kustomize is not invoked.
- The tool does not require pull secrets, BMC secrets, or extra-manifest
  ConfigMaps to exist unless `--strict` is used.
- HCP previews require the `ClusterImageSet` in the input.
