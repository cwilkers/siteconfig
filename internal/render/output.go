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
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
	k8syaml "sigs.k8s.io/yaml"

	clusterinstance "github.com/stolostron/siteconfig/internal/controller/clusterinstance"
)

const kustomizationFileName = "kustomization.yaml"

// Result reports what a run produced. It is logged to stderr; the tool does not
// write a summary file.
type Result struct {
	Rendered   int
	Pruned     int
	Suppressed int

	// Warnings are collected while writing output, e.g. duplicate rendered
	// object identities in directory mode. The caller prints them to stderr.
	Warnings []string
}

// WriteStdout writes every ClusterInstance's rendered objects as one
// multi-document YAML stream. Clusters keep their input order; objects within a
// cluster are ordered by sync wave, kind, namespace, and name.
func WriteStdout(
	w io.Writer,
	collections []clusterinstance.RenderedObjectCollection,
) (Result, error) {
	result := Result{}
	first := true

	for _, collection := range collections {
		result.add(collection)
		for _, object := range orderedObjects(collection.GetRenderObjects()) {
			content, err := k8syaml.Marshal(object.GetObject().Object)
			if err != nil {
				return result, fmt.Errorf("failed to marshal rendered %s: %w", object.GetResourceId(), err)
			}

			if !first {
				if _, err := io.WriteString(w, "---\n"); err != nil {
					return result, fmt.Errorf("failed to write YAML separator: %w", err)
				}
			}
			if _, err := w.Write(content); err != nil {
				return result, fmt.Errorf("failed to write rendered %s: %w", object.GetResourceId(), err)
			}
			first = false
		}
	}

	return result, nil
}

// WriteDirectory writes one file per rendered object plus a kustomization.yaml
// that lists them. The directory must be empty unless force is true, so a stale
// preview is never silently mixed with a new one.
func WriteDirectory(
	dir string,
	collections []clusterinstance.RenderedObjectCollection,
	force bool,
) (Result, error) {
	result := Result{}
	if err := prepareDirectory(dir, force); err != nil {
		return result, err
	}

	used := make(map[string]struct{})
	resources := make([]string, 0)
	for _, collection := range collections {
		result.add(collection)
		for _, object := range orderedObjects(collection.GetRenderObjects()) {
			base := objectFileBase(object)
			name := uniqueFileName(used, base)
			if name != base+".yaml" {
				result.Warnings = append(result.Warnings, fmt.Sprintf(
					"duplicate rendered object identity %s; written as %s",
					object.GetResourceId(), name))
			}
			used[name] = struct{}{}
			resources = append(resources, name)

			content, err := k8syaml.Marshal(object.GetObject().Object)
			if err != nil {
				return result, fmt.Errorf("failed to marshal rendered %s: %w", object.GetResourceId(), err)
			}
			//nolint:gosec // name is a sanitized Kubernetes identity written under the chosen directory
			if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
				return result, fmt.Errorf("failed to write %s: %w", name, err)
			}
		}
	}

	kustomizationContent, err := marshalKustomization(resources)
	if err != nil {
		return result, err
	}
	//nolint:gosec // fixed file name written under the chosen directory
	if err := os.WriteFile(filepath.Join(dir, kustomizationFileName), kustomizationContent, 0o600); err != nil {
		return result, fmt.Errorf("failed to write %s: %w", kustomizationFileName, err)
	}

	return result, nil
}

func (r *Result) add(collection clusterinstance.RenderedObjectCollection) {
	r.Rendered += len(collection.GetRenderObjects())
	r.Pruned += len(collection.GetPruneObjects())
	r.Suppressed += len(collection.GetSuppressObjects())
}

func marshalKustomization(resources []string) ([]byte, error) {
	document := struct {
		APIVersion string   `yaml:"apiVersion"`
		Kind       string   `yaml:"kind"`
		Resources  []string `yaml:"resources"`
	}{
		APIVersion: "kustomize.config.k8s.io/v1beta1",
		Kind:       "Kustomization",
		Resources:  resources,
	}

	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(document); err != nil {
		return nil, fmt.Errorf("failed to encode %s: %w", kustomizationFileName, err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("failed to finish encoding %s: %w", kustomizationFileName, err)
	}
	return buffer.Bytes(), nil
}

func prepareDirectory(dir string, force bool) error {
	info, err := os.Stat(dir)
	switch {
	case err == nil:
		if !info.IsDir() {
			return fmt.Errorf("output path %s exists and is not a directory", dir)
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return fmt.Errorf("failed to read output directory %s: %w", dir, readErr)
		}
		if len(entries) > 0 && !force {
			return fmt.Errorf(
				"output directory %s is not empty; pass --force to write into it", dir)
		}
	case errors.Is(err, os.ErrNotExist):
		// Created below.
	default:
		return fmt.Errorf("failed to inspect output path %s: %w", dir, err)
	}

	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("failed to create output directory %s: %w", dir, err)
	}
	return nil
}

// orderedObjects returns a deterministic ordering: ascending sync wave, then
// kind, namespace, and name. The engine's ordering within a wave depends on
// ConfigMap map iteration, which would otherwise make previews and diffs
// unstable.
func orderedObjects(
	objects []clusterinstance.RenderedObject,
) []clusterinstance.RenderedObject {
	ordered := make([]clusterinstance.RenderedObject, len(objects))
	copy(ordered, objects)
	sort.SliceStable(ordered, func(i, j int) bool {
		waveI, _ := ordered[i].GetSyncWave()
		waveJ, _ := ordered[j].GetSyncWave()
		if waveI != waveJ {
			return waveI < waveJ
		}
		if ordered[i].GetKind() != ordered[j].GetKind() {
			return ordered[i].GetKind() < ordered[j].GetKind()
		}
		if ordered[i].GetNamespace() != ordered[j].GetNamespace() {
			return ordered[i].GetNamespace() < ordered[j].GetNamespace()
		}
		return ordered[i].GetName() < ordered[j].GetName()
	})
	return ordered
}

// objectFileBase builds "NN-Kind-Namespace-Name", omitting the namespace
// segment when the object is cluster-scoped.
func objectFileBase(object clusterinstance.RenderedObject) string {
	syncWave, _ := object.GetSyncWave()
	parts := []string{wavePrefix(syncWave), sanitizeFileNamePart(object.GetKind())}
	if namespace := object.GetNamespace(); namespace != "" {
		parts = append(parts, sanitizeFileNamePart(namespace))
	}
	parts = append(parts, sanitizeFileNamePart(object.GetName()))
	return strings.Join(parts, "-")
}

// uniqueFileName appends a numeric suffix when two clusters render the same
// object identity.
func uniqueFileName(used map[string]struct{}, base string) string {
	name := base + ".yaml"
	for suffix := 2; ; suffix++ {
		if _, exists := used[name]; !exists {
			return name
		}
		name = fmt.Sprintf("%s-%d.yaml", base, suffix)
	}
}

func wavePrefix(wave int) string {
	if wave < 0 {
		return fmt.Sprintf("-%02d", -wave)
	}
	return fmt.Sprintf("%02d", wave)
}

func sanitizeFileNamePart(value string) string {
	replacer := strings.NewReplacer(
		"/", "_",
		"\\", "_",
		" ", "_",
		string(os.PathSeparator), "_",
	)
	return replacer.Replace(value)
}
