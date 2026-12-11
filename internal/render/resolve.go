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

package render

import (
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	hivev1 "github.com/openshift/hive/apis/hive/v1"
	"github.com/stolostron/siteconfig/api/v1alpha1"
	ai_templates "github.com/stolostron/siteconfig/internal/templates/assisted-installer"
	hcp_templates "github.com/stolostron/siteconfig/internal/templates/hosted-cluster"
	ibi_templates "github.com/stolostron/siteconfig/internal/templates/image-based-installer"
)

// defaultTemplateNamespace is where the operator installs its built-in
// template ConfigMaps. References using a different namespace still resolve to
// the compiled-in copy, but produce a warning.
const defaultTemplateNamespace = "siteconfig-operator"

// ResolveResult carries the in-memory client and the (possibly filtered)
// ClusterInstance that the renderer will use.
type ResolveResult struct {
	Client          client.Client
	ClusterInstance *v1alpha1.ClusterInstance
	Warnings        []string
}

// Resolve builds the offline client for the rendering pipeline.
//
// Template ConfigMap references are resolved for every render scope:
// cluster-level, group-level (spec.groups[].templateRefs), grouped-node
// (spec.groups[].nodeSpec.templateRefs), and node-level
// (spec.nodes[].templateRefs). Each reference resolves in this order: an input
// ConfigMap with the same namespace/name wins, then a built-in template
// compiled into this binary, then (lenient mode) the reference is skipped with
// a warning. In strict mode every unresolved reference is an error.
//
// The ClusterImageSet must be present in the input for HostedControlPlane
// clusters, whose templates consume its release image. Other cluster types can
// render without it (they only use its name) and get a warning.
func Resolve(in *Input, clusterInstance *v1alpha1.ClusterInstance, opts Options) (*ResolveResult, error) {
	clusterInstance = clusterInstance.DeepCopy()
	result := &ResolveResult{ClusterInstance: clusterInstance}

	builtins := builtinTemplates()
	resolvedConfigMaps := make(map[string]*corev1.ConfigMap, len(in.ConfigMaps)+len(builtins))
	maps.Copy(resolvedConfigMaps, in.ConfigMaps)

	var missing []string
	resolveRefs := func(refs []v1alpha1.TemplateRef, level string) []v1alpha1.TemplateRef {
		kept := make([]v1alpha1.TemplateRef, 0, len(refs))
		for _, ref := range refs {
			key := namespacedKey(ref.Namespace, ref.Name)
			if _, exists := resolvedConfigMaps[key]; exists {
				kept = append(kept, ref)
				continue
			}

			data, isBuiltin := builtins[ref.Name]
			if !isBuiltin {
				missing = append(missing, fmt.Sprintf("%s templateRef %s", level, key))
				if opts.Strict {
					// Keep the reference so rendering fails loudly if it reaches
					// the engine; the aggregated error below is returned first.
					kept = append(kept, ref)
				} else {
					result.Warnings = append(result.Warnings,
						fmt.Sprintf("%s templateRef %s not found in input and is not a built-in template; skipped",
							level, key))
				}
				continue
			}

			if ref.Namespace != defaultTemplateNamespace {
				result.Warnings = append(result.Warnings, fmt.Sprintf(
					"%s templateRef %s uses built-in template %q outside the %q namespace; using the compiled-in copy",
					level, key, ref.Name, defaultTemplateNamespace))
			}

			resolvedConfigMaps[key] = &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      ref.Name,
					Namespace: ref.Namespace,
				},
				Data: copyStringMap(data),
			}
			kept = append(kept, ref)
		}
		return kept
	}

	clusterInstance.Spec.TemplateRefs = resolveRefs(clusterInstance.Spec.TemplateRefs, "cluster-level")
	for index := range clusterInstance.Spec.Groups {
		group := &clusterInstance.Spec.Groups[index]
		group.TemplateRefs = resolveRefs(
			group.TemplateRefs,
			fmt.Sprintf("group-level (group %q)", group.Name))
		// Group nodeSpec templateRefs are grouped-node templates: they render
		// once per member node, unioned with the node's own templateRefs.
		group.NodeSpec.TemplateRefs = resolveRefs(
			group.NodeSpec.TemplateRefs,
			fmt.Sprintf("node-level (group %q)", group.Name))
	}
	for index := range clusterInstance.Spec.Nodes {
		clusterInstance.Spec.Nodes[index].TemplateRefs = resolveRefs(
			clusterInstance.Spec.Nodes[index].TemplateRefs,
			fmt.Sprintf("node-level (host %q)", clusterInstance.Spec.Nodes[index].HostName))
	}

	resolvedClusterImageSets := make(map[string]*hivev1.ClusterImageSet, len(in.ClusterImageSets)+1)
	maps.Copy(resolvedClusterImageSets, in.ClusterImageSets)

	imageSetName := clusterInstance.Spec.ClusterImageSetNameRef
	_, supplied := in.ClusterImageSets[imageSetName]
	requiresReleaseImage := clusterInstance.Spec.ClusterType == v1alpha1.ClusterTypeHostedControlPlane
	switch {
	case supplied:
		// Use the input value.
	case requiresReleaseImage || opts.Strict:
		missing = append(missing, fmt.Sprintf("ClusterImageSet %q", imageSetName))
	default:
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"ClusterImageSet %q not found in input; rendering with an empty release image",
			imageSetName))
		resolvedClusterImageSets[imageSetName] = syntheticClusterImageSet(imageSetName, "")
	}

	if opts.Strict {
		missing = append(missing, strictResourceMissing(in, clusterInstance)...)
		if len(missing) > 0 {
			return nil, fmt.Errorf("strict mode: unresolved resource(s): %v", missing)
		}
	}

	if requiresReleaseImage && !supplied {
		return nil, fmt.Errorf(
			"clusterImageSet %q not found in input; HostedControlPlane rendering requires its release image",
			imageSetName)
	}

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("failed to register core Kubernetes types: %w", err)
	}
	if err := hivev1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("failed to register Hive types: %w", err)
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("failed to register SiteConfig types: %w", err)
	}

	objects := make([]client.Object, 0, len(resolvedConfigMaps)+len(resolvedClusterImageSets))
	for _, configMap := range resolvedConfigMaps {
		objects = append(objects, configMap)
	}
	for _, clusterImageSet := range resolvedClusterImageSets {
		objects = append(objects, clusterImageSet)
	}

	result.Client = fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	return result, nil
}

// strictResourceMissing lists referenced Secrets and extra-manifest ConfigMaps
// that --strict requires to be present in the input. The renderer itself never
// reads them; this is an opt-in completeness check for users who want the
// preview input to be self-contained.
func strictResourceMissing(in *Input, clusterInstance *v1alpha1.ClusterInstance) []string {
	var missing []string

	pullSecretKey := namespacedKey(clusterInstance.Namespace, clusterInstance.Spec.PullSecretRef.Name)
	if _, exists := in.Secrets[pullSecretKey]; !exists {
		missing = append(missing, fmt.Sprintf("pull secret %s", pullSecretKey))
	}

	for _, node := range clusterInstance.Spec.Nodes {
		namespace := clusterInstance.Namespace
		if node.HostRef != nil && node.HostRef.Namespace != "" {
			namespace = node.HostRef.Namespace
		}
		bmcSecretKey := namespacedKey(namespace, node.BmcCredentialsName.Name)
		if _, exists := in.Secrets[bmcSecretKey]; !exists {
			missing = append(missing, fmt.Sprintf(
				"BMC credentials secret %s (host %q)", bmcSecretKey, node.HostName))
		}
	}

	for _, ref := range clusterInstance.Spec.ExtraManifestsRefs {
		namespace := ref.Namespace
		if namespace == "" {
			namespace = clusterInstance.Namespace
		}
		key := namespacedKey(namespace, ref.Name)
		if _, exists := in.ConfigMaps[key]; !exists {
			missing = append(missing, fmt.Sprintf("extra-manifest ConfigMap %s", key))
		}
	}

	return missing
}

// builtinTemplates maps the operator's default template ConfigMap names to the
// template data compiled into this binary.
func builtinTemplates() map[string]map[string]string {
	return map[string]map[string]string{
		ai_templates.ClusterLevelInstallTemplates:      ai_templates.GetClusterTemplates(),
		ai_templates.NodeLevelInstallTemplates:         ai_templates.GetNodeTemplates(),
		ai_templates.GroupLevelInstallTemplates:        ai_templates.GetGroupTemplates(),
		ai_templates.GroupedNodeLevelInstallTemplates:  ai_templates.GetGroupedNodeTemplates(),
		ibi_templates.ClusterLevelInstallTemplates:     ibi_templates.GetClusterTemplates(),
		ibi_templates.NodeLevelInstallTemplates:        ibi_templates.GetNodeTemplates(),
		hcp_templates.ClusterLevelInstallTemplates:     hcp_templates.GetClusterTemplates(),
		hcp_templates.NodeLevelInstallTemplates:        hcp_templates.GetNodeTemplates(),
		hcp_templates.GroupLevelInstallTemplates:       hcp_templates.GetGroupTemplates(),
		hcp_templates.GroupedNodeLevelInstallTemplates: hcp_templates.GetGroupedNodeTemplates(),
	}
}

func syntheticClusterImageSet(name, releaseImage string) *hivev1.ClusterImageSet {
	return &hivev1.ClusterImageSet{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       hivev1.ClusterImageSetSpec{ReleaseImage: releaseImage},
	}
}

func copyStringMap(source map[string]string) map[string]string {
	if source == nil {
		return nil
	}
	copied := make(map[string]string, len(source))
	maps.Copy(copied, source)
	return copied
}
