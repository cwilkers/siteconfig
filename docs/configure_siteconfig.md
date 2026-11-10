# Configuring SiteConfig Operator

This guide provides instructions for configuring the SiteConfig Operator.
The SiteConfig Operator relies on a ConfigMap to define key parameters that influence its behavior,
such as whether reinstallation operations are allowed and the the maximum number of ClusterInstance resources
that can be reconciled concurrently.

## Configuration overview

The SiteConfig Operator configuration is stored in a ConfigMap named **`siteconfig-operator-configuration`**.
This ConfigMap must reside in the same namespace where the SiteConfig Operator is running.

Key configuration options include:
- **`allowReinstalls`**: Specifies whether reinstallation operations are permitted.
- **`maxConcurrentReconciles`**: Determines the maximum number of concurrent reconcile operations.

**Note**: Changing `maxConcurrentReconciles` requires restarting the SiteConfig manager pod.

---

## Creating the configuration ConfigMap

If the configuration ConfigMap does not already exist, follow these steps to create it:

1. **Ensure you are targeting the correct namespace:**
   ```sh
   NAMESPACE=<siteconfig-operator-namespace>
   ```

2. **Create the ConfigMap with desired values:**
   ```sh
   cat <<EOF | oc apply -f -
   apiVersion: v1
   kind: ConfigMap
   metadata:
     name: siteconfig-operator-configuration
     namespace: $NAMESPACE
   data:
     allowReinstalls: "false"
     maxConcurrentReconciles: "1"
   EOF
   ```

This will create the ConfigMap with reinstall disabled.

---

## Updating the configuration

To modify the configuration, use the `oc patch` command to update the ConfigMap:

1. **Update the `allowReinstalls` setting:**
   ```sh
   oc patch configmap siteconfig-operator-configuration \
     -n $NAMESPACE \
     --type=json \
     -p '[{"op": "replace", "path": "/data/allowReinstalls", "value": "true"}]'
   ```

2. **Update the `maxConcurrentReconciles` setting:**
   ```sh
   oc patch configmap siteconfig-operator-configuration \
     -n $NAMESPACE \
     --type=json \
     -p '[{"op": "replace", "path": "/data/maxConcurrentReconciles", "value": "10"}]'
   ```

   **Important**: If you modify `maxConcurrentReconciles`, you must restart the SiteConfig manager pod for the
   changes to take effect.

---

## Restarting the SiteConfig manager pod

To apply a `maxConcurrentReconciles` change, restart the SiteConfig Operator pod:

```sh
oc rollout restart deployment -n $NAMESPACE siteconfig-controller-manager
```

   The Operator's deployment will automatically recreate the pod.

---

## Verifying the Configuration

After updating the ConfigMap or restarting the pod:
1. **Check the ConfigMap data:**
   ```sh
   oc get configmap siteconfig-operator-configuration -n $NAMESPACE -o yaml
   ```

2. **Ensure the Operator is using the new configuration:**
   Review the Operator logs to confirm the updated configuration:
   ```sh
   oc logs -n $NAMESPACE --selector app.kubernetes.io/name=siteconfig-controller --follow
   ```

---

## Node grouping

`ClusterInstance` resources can define groups of nodes that share configuration and
render their resources from group templates. This reduces duplication for clusters
where many nodes have the same role and hardware settings.

Grouping is additive: `spec.groups` is optional, and `ClusterInstance` resources
without groups render exactly as they did before grouping was introduced.

### Defining groups and members

Define the groups under `spec.groups[]` and reference a group from a node with
`spec.nodes[].group`:

```yaml
spec:
  groups:
    - name: "workers"
      paused: false
      machineConfigRefs:
        - worker-machine-config
      tuningConfigRefs:
        - worker-tuning-config
      templateRefs:
        - name: hcp-group-templates-v1
          namespace: siteconfig-operator
      extraLabels:
        NodePool:
          tier: "compute"
      nodeSpec:
        role: "worker"
        bootMode: "UEFI"
        nodeLabels:
          node-role.kubernetes.io/worker: ""
        templateRefs:
          - name: hcp-grouped-node-templates-v1
            namespace: siteconfig-operator
  nodes:
    - hostName: "worker-1.example.com"
      group: "workers"
      bmcAddress: "idrac-virtualmedia+https://192.0.2.1/redfish/v1/Systems/System.Embedded.1"
      bmcCredentialsName:
        name: "worker-1-bmh-secret"
      bootMACAddress: "AA:BB:CC:DD:EE:01"
```

The following rules apply:

- A group `name` must be unique within the `ClusterInstance`, contain at most 63
  characters, and match `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`.
- When defined, every `nodes[].group` value must reference a defined group.
- Every group must have at least one member node. `groups[].templateRefs` render once
  for every `groups[]` entry regardless of membership, so a group with no members
  would still render its group-scoped resources — for example an HCP `NodePool`
  with `spec.replicas: 0`, or an `InfraEnv` with no hosts. Admission rejects the
  resource instead of letting reconciliation create those dormant objects. To
  fix it, assign a node to the group, or delete the group in the same update.
- Identity fields (`hostName`, `bmcAddress`, `bmcCredentialsName`,
  `bootMACAddress`, `hostRef`, and `nodeNetwork`) belong on each node and cannot
  be set on `groups[].nodeSpec`. The CRD schema omits them, and the API server
  prunes keys the schema does not define, so a field set here is silently
  dropped.
- Group members share one `InfraEnv`. If a group's nodes use `hostRef`, every
  member of the group must use it and all must use the same `hostRef.namespace`;
  admission rejects a group that mixes nodes with and without `hostRef` or uses
  different namespaces. The group's `InfraEnv` is rendered in that namespace,
  alongside the members' `BareMetalHost` resources. Groups whose nodes do not
  use `hostRef` render the `InfraEnv` in the cluster namespace.

### Merge precedence

For a grouped node, effective configuration is merged from three scopes:

```text
nodes[] > groups[].nodeSpec > .spec
```

Scalars resolve to the most specific value, lists are combined as a set union,
and maps are combined by key with the most specific value winning on a collision.

`extraLabels` and `extraAnnotations` are keyed by Kind and resolve per kind
rather than per key: when a scope defines a Kind, its map for that Kind replaces
the cluster-level map for the same Kind. The cluster-level map is only a fallback
for kinds the scope does not define. See [Extra labels and
annotations](#extra-labels-and-annotations) for the full precedence.

**Group-only fields** (`groups[]`):

| Field | Notes |
|---|---|
| `name` | Unique; matched by `nodes[].group` |
| `paused` | Exposed to group templates as `.SpecialVars.GroupPaused` |
| `machineConfigRefs` | Exposed to group templates as `.SpecialVars.MachineConfigRefs` |
| `tuningConfigRefs` | Exposed to group templates as `.SpecialVars.TuningConfigRefs` |
| `templateRefs` | Rendered once per group |
| `extraAnnotations` | Group-rendered objects only; replaces `spec.extraAnnotations` for a Kind the group defines |
| `extraLabels` | Group-rendered objects only; replaces `spec.extraLabels` for a Kind the group defines |

**Shared fields** (`groups[].nodeSpec` and `nodes[]`):

| Field | Merge strategy | Notes |
|---|---|---|
| `rootDeviceHints` | Scalar | |
| `role` | Scalar | |
| `cpuArchitecture` | Scalar | Set at the group level for grouped nodes; see [Architecture](#architecture) |
| `bootMode` | Scalar | |
| `ironicInspect` | Scalar | |
| `automatedCleaningMode` | Scalar | |
| `installerArgs` | Scalar | |
| `ignitionConfigOverride` | Scalar | Node-level BareMetalHost override, distinct from `spec.ignitionConfigOverride` |
| `suppressedManifests` | List union | Applied in the node render loop |
| `pruneManifests` | List union | Same scope rule as `suppressedManifests` |
| `templateRefs` | List union | Union of group and node references |
| `nodeLabels` | Map union | |
| `extraAnnotations` | Per-Kind replacement | Member-node rendered objects only |
| `extraLabels` | Per-Kind replacement | Member-node rendered objects only |

#### Architecture

Select the architecture of a group with `groups[].nodeSpec.cpuArchitecture`.
A group's `InfraEnv` is rendered once for all of its member nodes, so every
node in a group must use the same architecture.

Admission rejects `nodes[].cpuArchitecture` on a grouped node when the group
also defines an architecture. In general, do not set `nodes[].cpuArchitecture`
on a grouped node: the node value applies to that node's `BareMetalHost`, while
the group `InfraEnv` remains on the group value (or the cluster value when the
group does not set one), leaving the host unable to match its `InfraEnv`.
`nodes[].cpuArchitecture` is retained for `ClusterInstance` resources that do
not use groups.

If neither the group nor the cluster sets an architecture, the `InfraEnv`
omits `cpuArchitecture` and the Assisted Installer defaults to `x86_64`. Set
`groups[].nodeSpec.cpuArchitecture: aarch64` explicitly for an aarch64 group.

#### Overriding and clearing inherited values

A member node can override a value its group defines but cannot remove it. An
empty scalar counts as unset during the merge, so leaving a scalar empty at the
node scope inherits the group's value rather than clearing it. The affected
scalars are:

| Field | What an empty node value does |
|---|---|
| `role` | Inherits the group value; write `master` to request the rendering default |
| `bootMode` | Inherits the group value; write `UEFI` to request the rendering default |
| `automatedCleaningMode` | Inherits the group value; write `disabled` to request the rendering default |
| `cpuArchitecture` | Inherits the group value; when the group does not set it, rendering falls back to `spec.cpuArchitecture`. Do not set a per-node value on a grouped node — see [Architecture](#architecture) |
| `ironicInspect` | Inherits the group value; a group that sets `disabled` cannot be re-enabled per node — use a group that does not set it |
| `installerArgs` | Inherits the group value; use a group that does not set it to leave the field unset |
| `ignitionConfigOverride` | Inherits the group value; use a group that does not set it to get no node-level override |

`rootDeviceHints` behaves the same way: an omitted node value inherits the
group's hints.

`nodeLabels` is unioned by key, so a node can override a key the group sets but
cannot remove it. `extraAnnotations` and `extraLabels` resolve per Kind: a Kind
defined at the node scope replaces the group's map for that Kind, so a node can
drop the group's entries for that Kind, but a Kind the node does not define is
still inherited from the group. List fields (`suppressedManifests`,
`pruneManifests`, `templateRefs`) are unioned, so a node cannot remove entries
the group contributes. For `nodeLabels` and the list fields, the remedy is to
set a non-empty value at the node or to move the node into a group that does
not set the field.

#### Extra labels and annotations

`spec.extraLabels`, `groups[].extraLabels`, `groups[].nodeSpec.extraLabels`, and
`nodes[].extraLabels` are all keyed by the Kind of the object being rendered.
Application is scoped by which template rendered the object, and a Kind defined
at the more specific scope replaces the cluster-level map for that Kind:

| Rendered from | Source for a Kind | Otherwise |
|---|---|---|
| cluster-level templates (`.spec.templateRefs`) | `spec.extraLabels` / `spec.extraAnnotations` | — |
| node templates, ungrouped or grouped | the node's effective map for that Kind | `spec.extraLabels` / `spec.extraAnnotations` |
| `groups[].templateRefs` | `groups[].extraLabels` / `groups[].extraAnnotations` for that Kind | `spec.extraLabels` / `spec.extraAnnotations` |

For a member node, a Kind defined in `nodes[]` replaces the group's map for
that Kind; Kinds the node does not define come from
`groups[].nodeSpec`. The resulting map then replaces the cluster-level map for
that Kind. Group-scoped templates never receive node or `groups[].nodeSpec`
values.

The extra maps only fill in keys the template did not set. A label or annotation
written literally in the template always wins, so remove it from the template if
you want the value to come from `spec`, a group, or a node.

**Node-only fields** (`nodes[]`):

| Field | Notes |
|---|---|
| `name` | |
| `hostName` | |
| `bmcAddress` | |
| `bmcCredentialsName` | Not shareable because some BMC mechanisms delete the Secret with the BareMetalHost |
| `bootMACAddress` | |
| `hostRef` | All members of a group must use it and share the same namespace |
| `nodeNetwork` | |

### Template families

Cluster-level and node-level template references keep their existing meaning.

| Family | Rendered | Examples |
|---|---|---|
| Cluster | Once per `ClusterInstance` | `hcp-cluster-templates-v1`, `ai-cluster-templates-v1`, `ibi-cluster-templates-v1` |
| Node (ungrouped) | Once per ungrouped node | `hcp-node-templates-v1`, `ai-node-templates-v1`, `ibi-node-templates-v1` |

Grouping adds two template families:

| Family | Rendered | Examples |
|---|---|---|
| Group | Once per group | `hcp-group-templates-v1`, `ai-group-templates-v1` |
| Grouped node | Once per grouped node | `hcp-grouped-node-templates-v1`, `ai-grouped-node-templates-v1` |

References to the built-in group and grouped-node template ConfigMaps are
validated against their scope. A node's effective templates (its own
`templateRefs` plus `groups[].nodeSpec.templateRefs`) must not include a group
template, and a node without `group` must not include a grouped-node template.
Admission rejects both because they would render without a group or node
context. Custom template names are not classified.

The operator ships the group and grouped-node families for HyperShift and
Assisted Installer clusters. Image-based installation (IBI) clusters have no
built-in group templates because IBI is currently SNO-only. This is a shipping
convention, not an API restriction: grouping is not gated on `clusterType`, so
an IBI ClusterInstance can use `groups[]` with custom templates referenced from
`groups[].templateRefs` and `groups[].nodeSpec.templateRefs` to try
grouping before built-in IBI group templates exist. Today the `SNO` cluster type
still requires exactly one control-plane agent, so an IBI attempt at grouping is
limited to a single grouped node.

The built-in HCP group templates render one `NodePool` per group with
`spec.replicas` equal to the number of member nodes, plus one `InfraEnv` per
group. The AI group templates render one shared `InfraEnv` per group.

### Migrating an existing ClusterInstance to groups

1. Add `spec.groups[]` entries and set `group` on the nodes that belong to each
   group. Start with groups whose nodes have identical configuration.
2. Move shared values from the nodes into `groups[].nodeSpec`. Leave
   identity fields (`hostName`, `bmcAddress`, `bmcCredentialsName`,
   `bootMACAddress`, `hostRef`, and `nodeNetwork`) on the nodes. Node-level
   values still override group values where both are set.
3. Add `groups[].templateRefs` referencing the cluster type's group templates
   (`hcp-group-templates-v1` or `ai-group-templates-v1`).
4. Add `groups[].nodeSpec.templateRefs` referencing the grouped-node templates
   (`hcp-grouped-node-templates-v1` or `ai-grouped-node-templates-v1`), then
   remove the per-node `*-node-templates-v1` references from grouped nodes.
   If the v1 node templates remain, they are unioned with the grouped-node
   templates and the webhook emits a warning.
5. Apply the updated resource and verify the rendered objects. For HCP clusters,
   each group's `NodePool` should report `spec.replicas` equal to its member
   count.

Groups can be adopted incrementally: grouped and ungrouped nodes may coexist in
the same `ClusterInstance`.

### Node defaults and grouping

The rendering defaults (`role: master`, `bootMode: UEFI`,
`automatedCleaningMode: disabled`) are applied after the group merge rather than
by the CRD, so a node or group value always wins over the default. They are the
same values the CRD previously persisted, so an ungrouped `ClusterInstance`
renders identically before and after the upgrade that removed the CRD defaults.

If moving a node into a group changes its effective `role`, `bootMode`, or
`automatedCleaningMode`, the webhook emits an admission warning naming the
node and the old and new values.

Groups can be added, removed, and reassigned after provisioning completes, as
long as every existing node keeps the effective values that already applied to
its manifests: `role`, `cpuArchitecture`, `bootMode`, `automatedCleaningMode`,
`rootDeviceHints`, `installerArgs`, and `ignitionConfigOverride`. A change that
alters one of these values for an existing node is rejected as an unauthorized
node modification. A group's `machineConfigRefs` and `tuningConfigRefs` remain
immutable after provisioning, and changing a group's `templateRefs` is
accepted with a warning because admission cannot determine which group-scoped
resources the change creates or removes. Because every group must keep at least
one member, removing a group's last member requires deleting the group in the
same update.

### Group pause

Set `groups[].paused: true` to pause the workloads that the group's templates
manage:

```yaml
groups:
  - name: "workers"
    paused: true
```

SiteConfig passes the value through as `.SpecialVars.GroupPaused` and does not
interpret it for specific resource kinds. The built-in HCP group template maps
it to `spec.pausedUntil: "Fri, 31 Dec 9999 23:59:59 GMT"` on the group's
`NodePool`. Toggling `paused` changes the `ClusterInstance` generation and
re-renders the group; removing `paused` removes `pausedUntil` again. Other
groups and ungrouped nodes are not affected. Because the mapping lives in the
template, custom group templates can use a different pause mechanism.

### Group configuration references

`groups[].machineConfigRefs` and `groups[].tuningConfigRefs` are lists of
ConfigMap names exposed to group templates as `.SpecialVars.MachineConfigRefs`
and `.SpecialVars.TuningConfigRefs`. The built-in HCP group template populates
the `NodePool` `spec.config` and `spec.tuningConfig` fields from these lists.
SiteConfig treats the names as opaque references; the referenced ConfigMaps must
exist in the cluster.

### Defaulting after merge

`role`, `bootMode`, and `automatedCleaningMode` deliberately have no CRD
defaults, because a persisted default on a node would shadow the value from
`groups[].nodeSpec`. Instead, defaults are applied after the merge only when the
field is unset at both the node and group scopes:

| Field | Default |
|---|---|
| `role` | `master` |
| `bootMode` | `UEFI` |
| `automatedCleaningMode` | `disabled` |

---

## Troubleshooting

- If the ConfigMap is missing, the SiteConfig Operator will recreate it with default values.
Check the Operator logs for relevant messages.
- Ensure the ConfigMap name is **`siteconfig-operator-configuration`** and is located in the correct namespace.

## Shared extra-manifest ConfigMaps (proposal implementation)

The operator creates `siteconfig-shared-resources` for extra-manifest ConfigMaps
shared by multiple ClusterInstances. The namespace is created even when no
ClusterInstance uses it; users create the shared ConfigMaps themselves. See the
[two-cluster sample](../config/samples/shared-extra-manifests/README.md) for YAML,
verification commands, and the distinction between hub copies and spoke resources.
Create the source ConfigMaps there and refer to them explicitly:

```yaml
spec:
  extraManifestsRefs:
    - name: common-manifests-v1
      namespace: siteconfig-shared-resources
    - name: cluster-specific-manifests
```

A reference without a namespace remains local to the ClusterInstance namespace.
Shared references require `spec.clusterName` to equal the ClusterInstance namespace.
Shared references support ConfigMaps only. Sharing Secret objects, including hub
pull secrets or Secrets destined for spokes, is outside this feature's scope.
The operator creates an owned copy of each shared ConfigMap in that namespace;
installer templates consume the local copy. Existing user-owned ConfigMaps with
the same name are rejected rather than overwritten.

The `SharedManifestSync` controller propagates source `data` and `binaryData`
changes to existing managed copies, including after provisioning. It does not
change ClusterInstance generation or render/apply installer resources. A write
happens when that content differs. `resourceVersion` is not compared to decide
whether a copy is current, and a conflicting update retries after reading the
source again. Metadata-only source edits do not rewrite identical copies. The
`source-resource-version` annotation records the source resourceVersion observed
at the last content copy or synchronization; metadata-only source edits do not
advance it. `initial-resource-version` records copy creation and is preserved by
sync. A copy first created after installation does not describe what was
installed originally.

Sync updates a copy that has the managed-copy label and this ClusterInstance as
its controller owner. The `source-namespace` annotation is not required for that
update. Deleting an obsolete copy still requires the managed-copy label, that
controller owner reference, and `source-namespace: siteconfig-shared-resources`.

Only the source name, data, and binaryData are copied. Source labels and annotations,
including GitOps tracking metadata, are never propagated during creation, sync, or
reinstall. The operator adds its own ownership and provenance metadata to each copy.

Content propagation continues during provisioning and while installation is held.
If the source changes after the copy is created, the installer may consume newer
content than `initial-resource-version` records. This is expected behavior; that
annotation is not proof of the content installed on the spoke.

After successful installation, users can add, replace, remove, or reorder
`extraManifestsRefs` without reinstalling. The operator creates and synchronizes the
selected shared copies, then deletes obsolete managed copies only after successful
reconciliation. Ownership and deletion preconditions protect unrelated ConfigMaps.
A managed shared copy cannot be reused as a local reference; create a distinct
user-owned local ConfigMap for that transition. Spec changes remain blocked during
active provisioning.

Reference changes flow through normal template rendering and dry-run validation.
SiteConfig does not special-case installer fields. If an installer webhook rejects
a change, the ClusterInstance update persists, but reconciliation reports
`RenderedTemplatesValidated=False`. Selected shared copies are created before
this validation; obsolete copies are only removed after successful reconciliation.
Users can choose to:

- Revert the reference changes.
- Keep the changes and accept the dry-run error, while day-N policy consumes the
  current ClusterInstance references and synchronized copies.
- Suppress the rejecting manifest using `spec.suppressedManifests`, for example:

  ```yaml
  spec:
    suppressedManifests:
      - AgentClusterInstall
  ```

Use `ImageClusterInstall` for the image-based installer if that resource rejects
the change. Preserve any existing suppression entries. Suppression skips validation
and apply of the entire selected manifest, leaving the existing resource in place.
**Remove the installer suppression before reinstalling** so the installer resource
can be reconciled using the current references.
Also ensure `ManagedCluster` is not suppressed: reimport requires a successfully
rendered ManagedCluster entry in ClusterInstance status, and can stall without it.

Both Assisted Installer and IBI reject rendered reference changes after installation.
Suppressing the rejecting installer manifest allows ClusterInstance reconciliation
and shared-copy synchronization to continue; it does not change the installer's
own update rules.

Sync stops at the hub copy: ACM policy/TALM must drive changes to an already-installed
spoke. Policies must follow the current ClusterInstance references, rather than the
installer references. In the intended workflow, policy runs in inform mode
and TALM controls progressive enforcement. Configure the extra-manifests policy
and TALM on the hub before relying on day-2 propagation.

A missing shared source leaves existing copies intact and emits warning events.
Manual edits, updates, or deletions of copied ConfigMaps are unsupported. Edit the
shared source instead. Managed content is overwritten on a subsequent source
reconciliation, and obsolete managed copies can be removed during normal cleanup.
There is no watch on the copies, so manual edits do not trigger prompt repair.

Automatic recovery of missing copies, including on operator startup or hub restore,
is outside this enhancement's scope. Source synchronization only updates existing
managed copies; it does not recreate missing ones. The controller-runtime cache
resync (10 hours by default) is not a recovery pass: `SharedManifestSync` skips
missing copies, and the `ClusterInstance` controller pre-empts when
`observedGeneration` matches `generation`. Normal `ClusterInstance` reconciliation
can create copies when it proceeds past the generation/restore guards. Use the
manual procedure below to restore a copy without changing the `ClusterInstance`
spec.

An existing copy that carries the `managed-copy` label but no owner references is
adopted automatically on the next `ClusterInstance` reconciliation that proceeds
past the generation/restore guards. Adoption sets the controller owner reference
and rewrites content and all three provenance annotations from the current shared
source; `initial-resource-version` is reset to the target source version, treating
adoption like creation. `SharedManifestSync` never adopts an ownerless copy; it
skips it until reconciliation adopts it. Use the manual procedure below when
reconciliation cannot proceed or the copy is missing; that procedure preserves
the historical `initial-resource-version`.

Referenced shared sources receive `cluster.open-cluster-management.io/backup`.
Copies do not inherit that label. Backup selection must be verified with the
deployed ACM configuration; automatic reconstruction of missing copies after
restore is not provided by this feature.

### Restore a missing or deleted managed copy

Automatic recovery of missing copies remains out of scope. For an installed
`ClusterInstance`, an administrator can restore a managed copy without changing
the `ClusterInstance` spec or triggering a Day-1 re-render.

1. Confirm the shared source exists and is current:

   ```bash
   oc get configmap <source-name> -n siteconfig-shared-resources
   ```

2. Capture the source content and resourceVersion, and the target
   `ClusterInstance` UID:

   ```bash
   oc get configmap <source-name> -n siteconfig-shared-resources -o yaml
   oc get configmap <source-name> -n siteconfig-shared-resources \
     -o jsonpath='{.metadata.resourceVersion}'
   oc get clusterinstance <cluster-instance> -n <namespace> \
     -o jsonpath='{.metadata.uid}'
   ```

3. For an existing migrated copy that was not adopted automatically (for example,
   reconciliation is pre-empted by `observedGeneration`), first verify that the
   target ClusterInstance references this shared source, the copy has the
   managed-copy label and correct source namespace, and it has **no owner
   references**. Stop if another object owns it or its provenance is uncertain.
   Do not adopt a user-owned ConfigMap.

   Restore content and provenance from one target-source snapshot together with
   ownership. Synchronization compares content, so an old-hub
   `source-resource-version` does not block a later content update. Setting the
   target content and `source-resource-version` together makes the copy current
   immediately and preserves `initial-resource-version`.
   With `jq` installed, substitute the names below:

   ```bash
   recovery_dir=$(mktemp -d)
   oc get configmap <source-name> -n siteconfig-shared-resources -o json > "$recovery_dir/source.json"
   oc get clusterinstance <cluster-instance> -n <namespace> -o json > "$recovery_dir/ci.json"
   oc get configmap <source-name> -n <namespace> -o json > "$recovery_dir/copy.json"
   jq --slurpfile source "$recovery_dir/source.json" --slurpfile ci "$recovery_dir/ci.json" '
     if .metadata.labels["siteconfig.open-cluster-management.io/managed-copy"] != "true"
       or .metadata.annotations["siteconfig.open-cluster-management.io/source-namespace"] != "siteconfig-shared-resources"
       or ((.metadata.ownerReferences // []) | length) != 0
       or .metadata.name != $source[0].metadata.name
       or .metadata.namespace != $ci[0].metadata.namespace
       or ([ $ci[0].spec.extraManifestsRefs[]? |
             select(.name == $source[0].metadata.name and .namespace == "siteconfig-shared-resources") ] | length) == 0
     then error("copy is not eligible for manual adoption") else . end |
     .data = ($source[0].data // {}) |
     .binaryData = ($source[0].binaryData // {}) |
     .metadata.annotations["siteconfig.open-cluster-management.io/source-resource-version"] = $source[0].metadata.resourceVersion |
     .metadata.ownerReferences = [{apiVersion: $ci[0].apiVersion, kind: "ClusterInstance",
       name: $ci[0].metadata.name, uid: $ci[0].metadata.uid,
       controller: true, blockOwnerDeletion: true}]
   ' "$recovery_dir/copy.json" > "$recovery_dir/restored.json" &&
     oc replace -f "$recovery_dir/restored.json"
   ```

   The replacement retains the copy's resourceVersion, so a concurrent copy update
   produces a conflict; inspect and repeat from fresh snapshots instead of forcing
   the update. It preserves `initial-resource-version` as historical provenance,
   not as a target-hub version. Verify a subsequent target source update propagates.

4. If the copy is missing, create it from one source snapshot's `data`, `binaryData`,
   and resourceVersion:

   ```yaml
   apiVersion: v1
   kind: ConfigMap
   metadata:
     name: <source-name>
     namespace: <namespace>
     labels:
       siteconfig.open-cluster-management.io/managed-copy: "true"
     annotations:
       siteconfig.open-cluster-management.io/source-namespace: siteconfig-shared-resources
       siteconfig.open-cluster-management.io/source-resource-version: "<source-resourceVersion>"
       siteconfig.open-cluster-management.io/initial-resource-version: "<source-resourceVersion>"
     ownerReferences:
       - apiVersion: siteconfig.open-cluster-management.io/v1alpha1
         kind: ClusterInstance
         name: <cluster-instance>
         uid: <cluster-instance-uid>
         controller: true
         blockOwnerDeletion: true
   data:
     # copy the source data verbatim
   binaryData:
     # copy the source binaryData verbatim
   ```

   Create it (an existing object causes a conflict instead of being overwritten):

   ```bash
   oc create -f <copy>.yaml
   ```

5. Verify the copy and its ownership:

   ```bash
   oc get configmap <source-name> -n <namespace> -o yaml
   oc get clusterinstance <cluster-instance> -n <namespace> -o yaml
   ```

   Confirm the `managed-copy` label, source namespace/version annotations, target
   `ClusterInstance` UID in the controller owner reference, and matching
   `data`/`binaryData`. Do not change the `ClusterInstance` spec.

6. Source changes continue through normal synchronization; manual edits to the
   copy remain unsupported and may be overwritten.

Do not use a user-owned ConfigMap for this procedure. If the copy has a different
controller owner or is not a SiteConfig-managed copy, stop and investigate rather
than overwriting it.

The shared namespace receives `pod-security.kubernetes.io/enforce: restricted`
and the operator managed-by label on creation and startup. An existing namespace
with this name is managed only when it already carries
`app.kubernetes.io/managed-by: siteconfig-operator`; otherwise the operator refuses
to adopt it and reports an error. A shared reference also fails validation, and
synchronization stops with a warning event, while the namespace exists without
that label, so a self-provisioned namespace with this name cannot supply manifests
to spokes. Runtime label edits are not watched; startup restores these labels.
Namespace recreation waits for a terminating namespace to disappear.

Sync uses a fixed concurrency of `4` source reconciliations.

The operator recognizes only `siteconfig-shared-resources`;
`openshift-siteconfig-resources` is not an alias. Objects in that namespace are
not migrated, moved, or deleted by the operator.

### Upgrade, downgrade, and uninstall

Install the matching operator and CRD before using namespaced references. Existing
local references with non-empty names continue to work; empty or omitted names
must be corrected before upgrading to the stricter schema.

Downgrading stops shared-content synchronization. Before removing
namespace support, preserve source inputs and migrate references to explicitly
user-owned local ConfigMaps compatible with the older operator. Do not just remove
`namespace` from a reference to an operator-managed copy: the current validator
rejects that ambiguous transition. Post-install reference changes can also be
rejected by the downstream installer. Validate the migration on the target installer
or use its supported reinstall workflow before downgrading; this feature does not
provide an automatic in-place downgrade for installed shared-reference users.

`make undeploy` removes the operator but keeps the CRDs, ClusterInstances, the
shared namespace, and its user-created ConfigMaps. Administrators may remove the
namespace and sources manually after confirming no remaining consumers need them.
Copies remain owned by their ClusterInstances and are garbage-collected only when
those owners are removed.

`make uninstall` also deletes the SiteConfig CRDs, which deletes every
ClusterInstance of that kind; their owned copies are then garbage-collected. The
shared namespace and its ConfigMaps are not owned by a CRD and remain until
removed manually.
