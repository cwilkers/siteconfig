/*
Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package clusterinstance

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"text/template"

	sprig "github.com/go-task/slim-sprig"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hivev1 "github.com/openshift/hive/apis/hive/v1"
	"github.com/stolostron/siteconfig/api/v1alpha1"
	k8syaml "sigs.k8s.io/yaml"
)

const (
	cpuPartitioningKey = "cpuPartitioningMode"
	AnnotationsKey     = "annotations"
	LabelsKey          = "labels"

	roleMaster  = "master"
	roleWorker  = "worker"
	roleArbiter = "arbiter"
)

type SpecialVars struct {
	CurrentNode                                     v1alpha1.NodeSpec
	InstallConfigOverrides, ReleaseImage            string
	ControlPlaneAgents, WorkerAgents, ArbiterAgents int
	// GroupName is the name of the group being rendered (group scope) or the
	// group a node belongs to (node scope); empty otherwise.
	GroupName string
	// GroupCPUArchitecture is the architecture from the group's nodeSpec,
	// used by resources shared by all member nodes such as the group InfraEnv.
	// Populated only when rendering a group's templates.
	GroupCPUArchitecture string
	// GroupNamespace is the namespace shared by the group's member nodes when
	// they use hostRef, such as for the group InfraEnv. It is empty when no
	// member uses hostRef, in which case shared resources use the cluster
	// namespace. Populated only when rendering a group's templates.
	GroupNamespace string
	// NodeCount, GroupPaused, GroupNodeLabels, MachineConfigRefs and TuningConfigRefs are
	// populated only when rendering a group's templates.
	NodeCount                           int
	GroupPaused                         bool
	GroupNodeLabels                     map[string]string
	MachineConfigRefs, TuningConfigRefs []string
}

// ClusterData is a special object that provides an interface to the ClusterInstance spec fields for use in rendering
// templates
type ClusterData struct {
	Spec        v1alpha1.ClusterInstanceSpec
	SpecialVars SpecialVars
}

// getWorkloadPinningInstallConfigOverrides applies workload pinning to install config overrides if applicable
func getWorkloadPinningInstallConfigOverrides(clusterInstance *v1alpha1.ClusterInstance) (result string, err error) {

	scInstallConfigOverrides := clusterInstance.Spec.InstallConfigOverrides
	if clusterInstance.Spec.CPUPartitioning == v1alpha1.CPUPartitioningAllNodes {
		installOverrideValues := map[string]any{}
		if scInstallConfigOverrides != "" {
			if err = json.Unmarshal([]byte(scInstallConfigOverrides), &installOverrideValues); err != nil {
				return scInstallConfigOverrides, fmt.Errorf("failed to unmarshal install config overrides JSON: %w", err)
			}
		}

		// Because the explicit value clusterInstance.Spec.CPUPartitioning == CPUPartitioningAllNodes, we always
		// overwrite the installConfigOverrides value or add it if not present
		installOverrideValues[cpuPartitioningKey] = v1alpha1.CPUPartitioningAllNodes

		byteData, err := json.Marshal(installOverrideValues)
		if err != nil {
			return scInstallConfigOverrides, fmt.Errorf("failed to marshal install override values to JSON: %w", err)
		}
		return string(byteData), nil
	}

	return scInstallConfigOverrides, nil
}

// getInstallConfigOverrides builds the InstallConfigOverrides and returns it as a JSON string
func getInstallConfigOverrides(clusterInstance *v1alpha1.ClusterInstance) (string, error) {

	// Get workload-pinning install config overrides
	installConfigOverrides, err := getWorkloadPinningInstallConfigOverrides(clusterInstance)
	if err != nil {
		return installConfigOverrides, err
	}

	var commonKey = "networking"
	networkAnnotation := "{\"networking\":{\"networkType\":\"" + clusterInstance.Spec.NetworkType + "\"}}"
	if !json.Valid([]byte(networkAnnotation)) {
		return installConfigOverrides, fmt.Errorf("invalid json conversion of network type")
	}

	switch installConfigOverrides {
	case "":
		return networkAnnotation, nil

	default:
		if !json.Valid([]byte(installConfigOverrides)) {
			return "", fmt.Errorf("invalid json parameter set at installConfigOverride")
		}

		var installConfigOverridesMap map[string]any
		err := json.Unmarshal([]byte(installConfigOverrides), &installConfigOverridesMap)
		if err != nil {
			return "", fmt.Errorf("failed to unmarshal installConfigOverrides data: %v", installConfigOverrides)
		}

		if _, found := installConfigOverridesMap[commonKey]; found {
			networkMergedJson, err := mergeJSONCommonKey(networkAnnotation, installConfigOverrides, commonKey)
			if err != nil {
				return "", fmt.Errorf("failed to merge installConfigOverrides objects, error: %w", err)
			}
			return networkMergedJson, nil
		}

		trimmedConfigOverrides := strings.TrimPrefix(installConfigOverrides, "{")
		trimmedNetworkType := strings.TrimSuffix(networkAnnotation, "}")
		finalJson := trimmedNetworkType + "," + trimmedConfigOverrides
		if !json.Valid([]byte(finalJson)) {
			return "", fmt.Errorf("failed to marshal annotation for installConfigOverrides, error: %w", err)
		}
		return finalJson, nil

	}
}

// renderState holds values derived from a ClusterInstance that are identical
// for every template rendered during a single reconciliation pass.
type renderState struct {
	// groupIndex maps group names to their definitions.
	groupIndex map[string]*v1alpha1.NodeGroupSpec
	// effectiveNodes holds the merged and defaulted NodeSpec for each entry in
	// Spec.Nodes, aligned by index.
	effectiveNodes []v1alpha1.NodeSpec
	// groupNodeCounts holds the number of member nodes per group name.
	groupNodeCounts map[string]int
	// controlPlaneAgents, workerAgents and arbiterAgents hold the number of
	// nodes per effective role.
	controlPlaneAgents int
	workerAgents       int
	arbiterAgents      int
}

// newRenderState derives the render state for a ClusterInstance in one pass
// over its groups and nodes.
func newRenderState(clusterInstance *v1alpha1.ClusterInstance) *renderState {
	state := &renderState{
		groupIndex:      make(map[string]*v1alpha1.NodeGroupSpec, len(clusterInstance.Spec.Groups)),
		effectiveNodes:  make([]v1alpha1.NodeSpec, len(clusterInstance.Spec.Nodes)),
		groupNodeCounts: make(map[string]int, len(clusterInstance.Spec.Groups)),
	}

	for i := range clusterInstance.Spec.Groups {
		group := &clusterInstance.Spec.Groups[i]
		// GetGroup resolves duplicate names to the first entry; validation
		// rejects duplicates, so index them the same way.
		if _, exists := state.groupIndex[group.Name]; !exists {
			state.groupIndex[group.Name] = group
		}
	}

	for i, node := range clusterInstance.Spec.Nodes {
		var groupSpec *v1alpha1.GroupNodeSpec
		if group, ok := state.groupIndex[node.Group]; ok {
			groupSpec = &group.NodeSpec
		}

		effective := v1alpha1.EffectiveNodeSpec(groupSpec, node)
		state.effectiveNodes[i] = effective

		if node.Group != "" {
			state.groupNodeCounts[node.Group]++
		}

		switch effective.Role {
		case roleMaster:
			state.controlPlaneAgents++
		case roleWorker:
			state.workerAgents++
		case roleArbiter:
			state.arbiterAgents++
		}
	}

	return state
}

// buildClusterData returns a Cluster object that is consumed for rendering templates
func buildClusterData(
	ctx context.Context,
	c client.Client,
	scope renderScope,
) (data *ClusterData, err error) {
	clusterInstance := scope.cluster

	// Reuse the state computed once per reconciliation pass when available.
	state := scope.state
	if state == nil {
		state = newRenderState(clusterInstance)
	}

	// Prepare specialVars
	var currentNode v1alpha1.NodeSpec
	if scope.node != nil {
		currentNode = *scope.node
	}

	// Prepare group-scope specialVars
	var groupName, groupCPUArchitecture, groupNamespace string
	nodeCount := 0
	groupPaused := false
	var machineConfigRefs, tuningConfigRefs []string
	var groupNodeLabels map[string]string
	if scope.group != nil {
		groupName = scope.group.Name
		if count, ok := state.groupNodeCounts[groupName]; ok {
			nodeCount = count
		} else {
			nodeCount = scope.group.NodeCount(clusterInstance.Spec.Nodes)
		}
		groupPaused = scope.group.Paused
		machineConfigRefs = scope.group.MachineConfigRefs
		tuningConfigRefs = scope.group.TuningConfigRefs
		groupCPUArchitecture = string(scope.group.NodeSpec.CPUArchitecture)
		groupNamespace = groupNamespaceFor(groupName, clusterInstance.Spec.Nodes)
		groupNodeLabels = scope.group.NodeSpec.NodeLabels
	} else if scope.node != nil {
		groupName = scope.node.Group
	}

	installConfigOverrides, err := getInstallConfigOverrides(clusterInstance)
	if err != nil {
		installConfigOverrides = ""
	}

	// The number of control-plane, worker, and arbiter agents is counted per
	// effective (group-merged and defaulted) role in newRenderState.
	controlPlaneAgents := state.controlPlaneAgents
	workerAgents := state.workerAgents
	arbiterAgents := state.arbiterAgents

	if clusterInstance.Spec.ClusterType == v1alpha1.ClusterTypeSNO {
		// Set the number of workers to 0 for SNO (Single Node OpenShift) clusters.
		// This is required due to immutability constraints enforced by the Assisted Installer,
		// specifically by AgentClusterInstall when attempting to expand an SNO cluster.
		workerAgents = 0
	}

	// Look up the ClusterImageSet to get the release image
	clusterImageSet := &hivev1.ClusterImageSet{}
	key := types.NamespacedName{Name: clusterInstance.Spec.ClusterImageSetNameRef, Namespace: ""}
	if err := c.Get(ctx, key, clusterImageSet); err != nil {
		return nil, fmt.Errorf("failed to get ClusterImageSet %s: %w", clusterInstance.Spec.ClusterImageSetNameRef, err)
	}

	// Pull the release string from the ClusterImageSet
	releaseImage := clusterImageSet.Spec.ReleaseImage

	data = &ClusterData{
		Spec: clusterInstance.Spec,
		SpecialVars: SpecialVars{
			CurrentNode:            currentNode,
			InstallConfigOverrides: installConfigOverrides,
			ControlPlaneAgents:     controlPlaneAgents,
			WorkerAgents:           workerAgents,
			ArbiterAgents:          arbiterAgents,
			ReleaseImage:           releaseImage,
			GroupName:              groupName,
			GroupCPUArchitecture:   groupCPUArchitecture,
			GroupNamespace:         groupNamespace,
			NodeCount:              nodeCount,
			GroupPaused:            groupPaused,
			GroupNodeLabels:        groupNodeLabels,
			MachineConfigRefs:      machineConfigRefs,
			TuningConfigRefs:       tuningConfigRefs,
		},
	}

	return
}

// groupNamespaceFor returns the hostRef namespace shared by a group's member
// nodes, or an empty string when no member uses hostRef. Validation requires
// all members of a group to agree on hostRef usage and namespace.
func groupNamespaceFor(groupName string, nodes []v1alpha1.NodeSpec) string {
	for i := range nodes {
		node := &nodes[i]
		if node.Group != groupName || node.HostRef == nil {
			continue
		}
		return node.HostRef.Namespace
	}
	return ""
}

// pruneManifest function returns true if the manifest should be pruned (i.e. not rendered)
func pruneManifest(resource v1alpha1.ResourceRef, pruneList []v1alpha1.ResourceRef) bool {
	if resource.APIVersion == "" || resource.Kind == "" || len(pruneList) == 0 {
		return false
	}

	for _, p := range pruneList {
		if resource.APIVersion == p.APIVersion && resource.Kind == p.Kind {
			return true
		}
	}
	return false
}

// suppressManifest function returns true if the manifest should be suppressed (i.e. not rendered)
func suppressManifest(kind string, supressManifestsList []string) bool {
	if kind == "" || len(supressManifestsList) == 0 {
		return false
	}

	return slices.Contains(supressManifestsList, kind)
}

// mergeJSONCommonKey merge 2 json in common key and return string
func mergeJSONCommonKey(mergeWith, mergeTo, key string) (string, error) {
	var (
		mapMergeWith map[string]any
		mapMergeTo   map[string]any
	)

	// Unmarshal JSON strings into maps
	if err := json.Unmarshal([]byte(mergeWith), &mapMergeWith); err != nil {
		return "", fmt.Errorf("failed to unmarshal JSON mergeWith string into map: %w", err)
	}

	if err := json.Unmarshal([]byte(mergeTo), &mapMergeTo); err != nil {
		return "", fmt.Errorf("failed to unmarshal JSON mergeTo string into map: %w", err)
	}

	// Check if the key exists in both maps
	mergeWithValue, mergeToValue := mapMergeWith[key], mapMergeTo[key]
	if mergeWithValue == nil || mergeToValue == nil {
		return "", fmt.Errorf("key not found in one of the JSON strings")
	}

	// Convert values to map if not already
	mergeWithValueMap, ok := mergeWithValue.(map[string]any)
	if !ok {
		return "", fmt.Errorf("value associated with mergeWithValue is not a map")
	}

	mergeToValueMap, ok := mergeToValue.(map[string]any)
	if !ok {
		return "", fmt.Errorf("value associated with mergeToValue is not a map")
	}

	// Merge maps
	maps.Copy(mergeToValueMap, mergeWithValueMap)

	// Update the merged map in mergeTo
	mapMergeTo[key] = mergeToValueMap

	// Marshal merged map to JSON string
	mergedJSON, err := json.Marshal(mapMergeTo)
	if err != nil {
		return "", fmt.Errorf("failed to marshal merged map to JSON: %w", err)
	}

	return string(mergedJSON), nil
}

func appendToManifestMetadata(
	appendData map[string]string,
	field string,
	manifest map[string]any,
) map[string]any {
	if manifest["metadata"] == nil && len(appendData) > 0 {
		manifest["metadata"] = make(map[string]any)
	}
	metadata, _ := manifest["metadata"].(map[string]any)

	if metadata[field] == nil && len(appendData) > 0 {
		metadata[field] = make(map[string]any)
	}
	data, _ := metadata[field].(map[string]any)

	for key, value := range appendData {
		if _, found := data[key]; !found {
			// It's a new data-item, adding
			if data == nil {
				data = make(map[string]any)
			}
			data[key] = value
		}
	}
	return manifest
}

func appendManifestAnnotations(extraAnnotations map[string]string, manifest map[string]any,
) map[string]any {
	return appendToManifestMetadata(extraAnnotations, AnnotationsKey, manifest)
}

func appendManifestLabels(extraLabels map[string]string, manifest map[string]any) map[string]any {
	return appendToManifestMetadata(extraLabels, LabelsKey, manifest)
}

// toYaml marshals a given field to Yaml
func toYaml(v any) string {
	data, err := k8syaml.Marshal(v)
	if err != nil {
		// Swallow errors inside of a template.
		return ""
	}
	return strings.TrimSuffix(string(data), "\n")
}

// funcMap provides additional useful functions for template rendering
func funcMap() template.FuncMap {
	f := sprig.TxtFuncMap()
	f["toYaml"] = toYaml
	return f
}

func GetResourceId(name, namespace, kind string) string {
	if namespace != "" {
		return fmt.Sprintf("%s:%s/%s", kind, namespace, name)
	}
	return fmt.Sprintf("%s:%s", kind, name)
}
