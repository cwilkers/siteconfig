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

// Package render provides a fully offline implementation of the SiteConfig
// ClusterInstance rendering pipeline. It never contacts a Kubernetes API
// server: every resource lookup is served from parsed input or from templates
// compiled into the binary.
package render

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	yamlutil "k8s.io/apimachinery/pkg/util/yaml"

	hivev1 "github.com/openshift/hive/apis/hive/v1"
	"github.com/stolostron/siteconfig/api/v1alpha1"
)

const (
	clusterInstanceAPIVersion = "siteconfig.open-cluster-management.io/v1alpha1"
	clusterInstanceKind       = "ClusterInstance"
	clusterImageSetAPIVersion = "hive.openshift.io/v1"
	clusterImageSetKind       = "ClusterImageSet"
	configMapKind             = "ConfigMap"
	secretKind                = "Secret"
)

// Input is the set of Kubernetes objects parsed from pre-rendered YAML.
type Input struct {
	ClusterInstances []*v1alpha1.ClusterInstance
	ConfigMaps       map[string]*corev1.ConfigMap
	Secrets          map[string]*corev1.Secret
	ClusterImageSets map[string]*hivev1.ClusterImageSet
	Warnings         []string
}

// ParseInput decodes a stream of pre-rendered YAML documents. ClusterInstances,
// template and extra-manifest ConfigMaps, Secrets (needed only by --strict), and
// ClusterImageSets are indexed; every other object is ignored.
//
// A document that cannot be decoded is a hard error, mirroring the template
// engine's document-indexed diagnostics.
func ParseInput(r io.Reader) (*Input, error) {
	public := &Input{
		ConfigMaps:       make(map[string]*corev1.ConfigMap),
		Secrets:          make(map[string]*corev1.Secret),
		ClusterImageSets: make(map[string]*hivev1.ClusterImageSet),
	}

	decoder := yamlutil.NewYAMLOrJSONDecoder(r, 4096)
	for index := 1; ; index++ {
		var raw map[string]any
		if err := decoder.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("failed to decode YAML document %d: %w", index, err)
		}

		// Empty and comment-only documents decode to nil.
		if raw == nil {
			continue
		}

		object := &unstructured.Unstructured{Object: raw}
		apiVersion := object.GetAPIVersion()
		kind := object.GetKind()
		if apiVersion == "" || kind == "" {
			public.Warnings = append(public.Warnings,
				fmt.Sprintf("document %d has no apiVersion or kind; skipped", index))
			continue
		}

		switch {
		case apiVersion == clusterInstanceAPIVersion && kind == clusterInstanceKind:
			clusterInstance := &v1alpha1.ClusterInstance{}
			if err := decodeInto(raw, clusterInstance); err != nil {
				return nil, fmt.Errorf(
					"failed to decode ClusterInstance in document %d: %w", index, err)
			}
			public.ClusterInstances = append(public.ClusterInstances, clusterInstance)

		case apiVersion == "v1" && kind == configMapKind:
			configMap := &corev1.ConfigMap{}
			if err := decodeInto(raw, configMap); err != nil {
				return nil, fmt.Errorf(
					"failed to decode ConfigMap in document %d: %w", index, err)
			}
			key := namespacedKey(configMap.Namespace, configMap.Name)
			if _, exists := public.ConfigMaps[key]; exists {
				public.Warnings = append(public.Warnings,
					fmt.Sprintf("duplicate ConfigMap %s in input; the last one wins", key))
			}
			public.ConfigMaps[key] = configMap

		case apiVersion == "v1" && kind == secretKind:
			secret := &corev1.Secret{}
			if err := decodeInto(raw, secret); err != nil {
				return nil, fmt.Errorf(
					"failed to decode Secret in document %d: %w", index, err)
			}
			key := namespacedKey(secret.Namespace, secret.Name)
			if _, exists := public.Secrets[key]; exists {
				public.Warnings = append(public.Warnings,
					fmt.Sprintf("duplicate Secret %s in input; the last one wins", key))
			}
			public.Secrets[key] = secret

		case apiVersion == clusterImageSetAPIVersion && kind == clusterImageSetKind:
			clusterImageSet := &hivev1.ClusterImageSet{}
			if err := decodeInto(raw, clusterImageSet); err != nil {
				return nil, fmt.Errorf(
					"failed to decode ClusterImageSet in document %d: %w", index, err)
			}
			key := clusterImageSet.Name
			if _, exists := public.ClusterImageSets[key]; exists {
				public.Warnings = append(public.Warnings,
					fmt.Sprintf("duplicate ClusterImageSet %s in input; the last one wins", key))
			}
			public.ClusterImageSets[key] = clusterImageSet
		}
	}

	return public, nil
}

// namespacedKey returns "namespace/name", or just "name" for cluster-scoped
// objects. It is used for indexing and diagnostics.
func namespacedKey(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "/" + name
}

// decodeInto converts a decoded YAML document into a typed object with a JSON
// round-trip. The YAML decoder already produces JSON-compatible values, and
// this handles every CRD field without depending on the unstructured
// converter's stricter type matching.
func decodeInto(raw map[string]any, out any) error {
	data, err := json.Marshal(raw)
	if err != nil {
		return fmt.Errorf("failed to marshal decoded YAML document: %w", err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("failed to unmarshal decoded YAML document: %w", err)
	}
	return nil
}
